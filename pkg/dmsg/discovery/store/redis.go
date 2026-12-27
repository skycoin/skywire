// Package store pkg/dmsg/discovery/store/redis.go c1-net-dmsg
package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/go-redis/redis/v8"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/fastjson"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
)

var json = fastjson.JSON

// Entry cache bounds. 2048 entries cover the hot keys, and writes invalidate, so the 5s TTL
// is only a ceiling on staleness.
const (
	entryCacheSize = 2048
	entryCacheTTL  = 5 * time.Second
)

// serverEntryStaleAfter withdraws the server role when unrefreshed, since a dual entry's
// client half keeps the key alive (#4787). The key stays for client dials.
const serverEntryStaleAfter = 3 * dmsg.DefaultUpdateInterval

// serverEntryIsStale reports whether entry is too old to offer as a server. A zero
// timestamp is never stale.
func serverEntryIsStale(entry *disc.Entry, now time.Time) bool {
	if entry == nil || entry.Server == nil || entry.Timestamp == 0 {
		return false
	}
	return now.Sub(entryRegisteredAt(entry.Timestamp)) > serverEntryStaleAfter
}

// secondsTimestampCeiling splits the two Timestamp units. Below it a value is seconds and
// above it nanoseconds.
const secondsTimestampCeiling = 1e12

// entryRegisteredAt reads Timestamp as UnixNano or Unix seconds, since a wrong guess dates
// it to 1970 and withdraws a live server.
func entryRegisteredAt(ts int64) time.Time {
	if ts > 0 && ts < secondsTimestampCeiling {
		return time.Unix(ts, 0)
	}
	return time.Unix(0, ts)
}

type redisStore struct {
	client  *redis.Client
	timeout time.Duration
	cache   *entryCache
}

func newRedis(ctx context.Context, url, password string, timeout time.Duration, poolSize int, log *logging.Logger) (Storer, error) {
	opt, err := redis.ParseURL(url)
	if err != nil {
		return nil, err
	}
	opt.Password = password
	if poolSize > 0 {
		opt.PoolSize = poolSize
	}

	client := redis.NewClient(opt)
	context.AfterFunc(ctx, func() { client.Close() }) //nolint:errcheck,gosec

	err = netutil.NewRetrier(log, netutil.DefaultInitBackoff, netutil.DefaultMaxBackoff, 10, netutil.DefaultFactor).Do(ctx, func() error {
		_, err = client.Ping(ctx).Result()
		return err
	})
	if err != nil {
		return nil, err
	}
	return &redisStore{
		client:  client,
		timeout: timeout,
		cache:   newEntryCache(entryCacheSize, entryCacheTTL),
	}, nil
}

// Entry implements Storer Entry method for redisdb database
func (r *redisStore) Entry(ctx context.Context, staticPubKey cipher.PubKey) (*disc.Entry, error) {
	if entry, ok := r.cache.get(staticPubKey); ok {
		return entry, nil
	}

	payload, err := r.client.Get(ctx, staticPubKey.Hex()).Bytes()
	if err != nil {
		if err == redis.Nil {
			return nil, disc.ErrKeyNotFound
		}

		log.WithError(err).WithField("pk", staticPubKey).Errorf("Failed to get entry from redis")
		return nil, disc.ErrUnexpected
	}

	var entry *disc.Entry
	if err := json.Unmarshal(payload, &entry); err != nil || entry == nil {
		log.WithError(err).Warnf("Failed to unmarshal payload %q", payload)
		return nil, disc.ErrKeyNotFound // so that its owner can register again
	}

	r.cache.set(staticPubKey, entry)
	return entry, nil
}

// Entry implements Storer Entry method for redisdb database
func (r *redisStore) SetEntry(ctx context.Context, entry *disc.Entry, timeout time.Duration) error {
	payload, err := json.Marshal(entry)
	if err != nil {
		return disc.ErrUnexpected
	}

	// Only server-only entries expire fast. A dual entry (#4787) keeps the client TTL, and
	// #4797 withdraws its stale server half by timestamp.
	if entry.Server != nil && entry.Client == nil {
		timeout = dmsg.DefaultUpdateInterval * 2
	}
	err = r.client.Set(ctx, entry.Static.Hex(), payload, timeout).Err()
	if err != nil {
		log.WithError(err).Errorf("Failed to set entry in redis")
		return disc.ErrUnexpected
	}
	// Cache the written entry instead of invalidating, or hot keys like dmsg servers send many
	// reads to Redis after every post.
	r.cache.set(entry.Static, entry)

	if entry.Server != nil {
		err = r.client.SAdd(ctx, "servers", entry.Static.Hex()).Err()
		if err != nil {
			log.WithError(err).Errorf("Failed to add to servers (SAdd) from redis")
			return disc.ErrUnexpected
		}
	} else {
		// A visor that dropped its folded server keeps its key, so withdraw it
		// or the servers set hands out an entry with no server half.
		r.client.SRem(ctx, "servers", entry.Static.Hex())
	}
	if entry.Client != nil {
		err = r.client.SAdd(ctx, "clients", entry.Static.Hex()).Err()
		if err != nil {
			log.WithError(err).Errorf("Failed to add to clients (SAdd) from redis")
			return disc.ErrUnexpected
		}
	}
	if entry.ClientType == "visor" {
		err = r.client.SAdd(ctx, "visorClients", entry.Static.Hex()).Err()
		if err != nil {
			log.WithError(err).Errorf("Failed to add to visorClients (SAdd) from redis")
			return disc.ErrUnexpected
		}
	}

	return nil
}

// DelEntry implements Storer DelEntry method for redisdb database
func (r *redisStore) DelEntry(ctx context.Context, staticPubKey cipher.PubKey) error {
	err := r.client.Del(ctx, staticPubKey.Hex()).Err()
	if err != nil {
		log.WithError(err).WithField("pk", staticPubKey).Errorf("Failed to delete entry from redis")
		return err
	}
	r.cache.invalidate(staticPubKey)
	// Delete pubkey from servers or clients set stored
	r.client.SRem(ctx, "servers", staticPubKey.Hex())
	r.client.SRem(ctx, "clients", staticPubKey.Hex())
	r.client.SRem(ctx, "visorClients", staticPubKey.Hex())
	return nil
}

// AvailableServers implements Storer AvailableServers method for redisdb database
func (r *redisStore) AvailableServers(ctx context.Context, maxCount int) ([]*disc.Entry, error) {
	now := time.Now()
	var entries []*disc.Entry

	pks, err := r.client.SRandMemberN(ctx, "servers", int64(maxCount)).Result()
	if err != nil {
		log.WithError(err).Errorf("Failed to get servers (SRandMemberN) from redis")
		return nil, disc.ErrUnexpected
	}

	if len(pks) == 0 {
		return entries, nil
	}

	payloads, err := r.client.MGet(ctx, pks...).Result()
	if err != nil {
		log.WithError(err).Errorf("Failed to set servers (MGet) from redis")
		return nil, disc.ErrUnexpected
	}

	for _, payload := range payloads {
		// if there's no record for this PK, nil is returned. The below
		// type assertion will panic in this case, so we skip
		if payload == nil {
			continue
		}

		var entry *disc.Entry
		if err := json.Unmarshal([]byte(payload.(string)), &entry); err != nil {
			log.WithError(err).Warnf("Failed to unmarshal payload %s", payload.(string))
			continue
		}

		if entry == nil || entry.Server == nil {
			continue
		}
		// A server that stopped re-registering is no longer offered, even
		// though its key is still present — see serverEntryStaleAfter.
		if serverEntryIsStale(entry, now) {
			log.WithField("server_pk", entry.Static).
				WithField("registered_at", entry.Timestamp).
				Warn("Server entry is stale (no re-registration). Skipping...")
			continue
		}
		if entry.Server.AvailableSessions <= 0 {
			log.WithField("server_pk", entry.Static).
				Warn("Server is at max capacity. Skipping...")
			continue
		}

		entries = append(entries, entry)
	}

	slices.SortFunc(entries, func(a, b *disc.Entry) int {
		return cmp.Compare(b.Server.AvailableSessions, a.Server.AvailableSessions)
	})

	return entries, nil
}

// AllServers implements Storer AllServers method for redisdb database
func (r *redisStore) AllServers(ctx context.Context) ([]*disc.Entry, error) {
	var entries []*disc.Entry

	pks, err := r.client.SRandMemberN(ctx, "servers", r.client.SCard(ctx, "servers").Val()).Result()
	if err != nil {
		log.WithError(err).Errorf("Failed to get servers (SRandMemberN) from redis")
		return nil, disc.ErrUnexpected
	}

	if len(pks) == 0 {
		return entries, nil
	}

	payloads, err := r.client.MGet(ctx, pks...).Result()
	if err != nil {
		log.WithError(err).Errorf("Failed to set servers (MGet) from redis")
		return nil, disc.ErrUnexpected
	}

	for _, payload := range payloads {
		// if there's no record for this PK, nil is returned. The below
		// type assertion will panic in this case, so we skip
		if payload == nil {
			continue
		}

		var entry *disc.Entry
		if err := json.Unmarshal([]byte(payload.(string)), &entry); err != nil {
			log.WithError(err).Warnf("Failed to unmarshal payload %s", payload.(string))
			continue
		}
		if entry == nil || entry.Server == nil {
			continue
		}

		entries = append(entries, entry)
	}

	return entries, nil
}

func (r *redisStore) CountEntries(ctx context.Context) (int64, int64, error) {
	numberOfServers, err := r.client.SCard(ctx, "servers").Result()
	if err != nil {
		log.WithError(err).Errorf("Failed to get servers count (SCard) from redis")
		return numberOfServers, int64(0), err
	}
	numberOfClients, err := r.client.SCard(ctx, "clients").Result()
	if err != nil {
		log.WithError(err).Errorf("Failed to get clients count (SCard) from redis")
		return numberOfServers, numberOfClients, err
	}

	return numberOfServers, numberOfClients, nil
}

// RemoveOldServerEntries drops servers from the "servers" set if the key expired or
// registration is stale. The key is kept so the visor stays a client.
func (r *redisStore) RemoveOldServerEntries(ctx context.Context) error {
	servers, err := r.client.SMembers(ctx, "servers").Result()
	if err != nil {
		return err
	}
	now := time.Now()
	for _, server := range servers {
		if r.client.Exists(ctx, server).Val() == 0 {
			r.client.SRem(ctx, "servers", server)
			continue
		}
		payload, err := r.client.Get(ctx, server).Bytes()
		if err != nil {
			continue
		}
		var entry *disc.Entry
		if err := json.Unmarshal(payload, &entry); err != nil {
			continue
		}
		if entry == nil {
			continue
		}
		if entry.Server == nil || serverEntryIsStale(entry, now) {
			log.WithField("server_pk", server).
				WithField("registered_at", entry.Timestamp).
				Info("Withdrawing stale dmsg-server entry from the servers set")
			r.client.SRem(ctx, "servers", server)
		}
	}
	return nil
}

// RemoveStaleClientEntries drops "clients" members with no key and sets defaultTTL on keys
// without expiry. RunBackgroundTasks calls it periodically.
func (r *redisStore) RemoveStaleClientEntries(ctx context.Context, defaultTTL time.Duration) (removed, ttlSet int, err error) {
	clients, err := r.client.SUnion(ctx, "clients", "visorClients").Result()
	if err != nil {
		return 0, 0, err
	}
	for _, pk := range clients {
		ttl, err := r.client.TTL(ctx, pk).Result()
		if err != nil {
			continue
		}
		switch {
		case ttl == -2:
			// Key does not exist — remove from set.
			r.client.SRem(ctx, "clients", pk)      //nolint:errcheck
			r.client.SRem(ctx, "visorClients", pk) //nolint:errcheck
			removed++
		case ttl == -1 && defaultTTL > 0:
			// Key exists but has no expiration — set one.
			r.client.Expire(ctx, pk, defaultTTL) //nolint:errcheck
			ttlSet++
		}
	}
	return removed, ttlSet, nil
}

func (r *redisStore) AllEntries(ctx context.Context) ([]string, error) {
	clients, err := r.client.SMembers(ctx, "clients").Result()
	if err != nil {
		return nil, err
	}
	return clients, err
}

func (r *redisStore) AllVisorEntries(ctx context.Context) ([]string, error) {
	clients, err := r.client.SMembers(ctx, "visorClients").Result()
	if err != nil {
		return nil, err
	}
	return clients, err
}

func (r *redisStore) AllClientEntries(ctx context.Context) ([]*disc.Entry, error) {
	pks, err := r.client.SMembers(ctx, "clients").Result()
	if err != nil {
		log.WithError(err).Errorf("Failed to get clients (SMembers) from redis")
		return nil, disc.ErrUnexpected
	}

	if len(pks) == 0 {
		return nil, nil
	}

	payloads, err := r.client.MGet(ctx, pks...).Result()
	if err != nil {
		log.WithError(err).Errorf("Failed to get client entries (MGet) from redis")
		return nil, disc.ErrUnexpected
	}

	var entries []*disc.Entry
	for _, payload := range payloads {
		if payload == nil {
			continue
		}

		var entry *disc.Entry
		if err := json.Unmarshal([]byte(payload.(string)), &entry); err != nil {
			log.WithError(err).Warnf("Failed to unmarshal payload %s", payload.(string))
			continue
		}

		if entry != nil && entry.Client != nil {
			entries = append(entries, entry)
		}
	}

	return entries, nil
}

// Integrated uptime tracking.

const (
	uptimeHistoryDays        = 7
	expectedHeartbeatsPerDay = float64(24*60) / float64(5) // 288 (5-min client update interval)
	timelineSlots            = 24 * 60 / 5                 // 288
)

func uptimeKey(pk string, date string) string {
	return "dmsgd:uptime:" + pk + ":" + date
}

func uptimeOnlineKey(date string) string {
	return "dmsgd:uptime:online:" + date
}

func uptimeTimelineKey(pk string, date string) string {
	return "dmsgd:uptime:" + pk + ":" + date + ":timeline"
}

func currentTimelineSlot(t time.Time) int64 {
	return int64(t.Hour()*12 + t.Minute()/5)
}

func (r *redisStore) RecordHeartbeat(ctx context.Context, pk cipher.PubKey, version string) error {
	now := time.Now().UTC()
	date := now.Format("2006-01-02")
	pkHex := pk.Hex()
	key := uptimeKey(pkHex, date)

	pipe := r.client.Pipeline()

	pipe.HIncrBy(ctx, key, "count", 1)
	pipe.HSet(ctx, key, "version", version)
	pipe.HSet(ctx, key, "last_seen", now.Unix())
	pipe.Expire(ctx, key, 8*24*time.Hour)

	pipe.SAdd(ctx, uptimeOnlineKey(date), pkHex)
	pipe.Expire(ctx, uptimeOnlineKey(date), 8*24*time.Hour)

	tlKey := uptimeTimelineKey(pkHex, date)
	pipe.SetBit(ctx, tlKey, currentTimelineSlot(now), 1)
	pipe.Expire(ctx, tlKey, 8*24*time.Hour)

	_, err := pipe.Exec(ctx)
	return err
}

// uptimeOnlineKeysHistory returns the online set keys for each day of the
// history window, today first.
func uptimeOnlineKeysHistory(now time.Time) []string {
	keys := make([]string, 0, uptimeHistoryDays)
	for i := range uptimeHistoryDays {
		keys = append(keys, uptimeOnlineKey(now.AddDate(0, 0, -i).Format("2006-01-02")))
	}
	return keys
}

// versionLatest returns the version from the visor's most recent heartbeat
// in the history window, or "" when it sent none.
func (r *redisStore) versionLatest(ctx context.Context, pkHex string, now time.Time) string {
	for i := range uptimeHistoryDays {
		v, err := r.client.HGet(ctx, uptimeKey(pkHex, now.AddDate(0, 0, -i).Format("2006-01-02")), "version").Result()
		if err == nil && v != "" {
			return v
		}
	}
	return ""
}

func (r *redisStore) GetAllVisorSummaries(ctx context.Context, v2 bool, timeline bool) ([]VisorSummary, error) {
	now := time.Now().UTC()

	// Every visor seen in the history window, so one that is offline now still
	// shows the days it was up. The reward run reads yesterday after midnight.
	heartbeatVisors, err := r.client.SUnion(ctx, uptimeOnlineKeysHistory(now)...).Result()
	if err != nil {
		return nil, fmt.Errorf("visors seen: %w", err)
	}

	if len(heartbeatVisors) == 0 {
		return []VisorSummary{}, nil
	}

	result := make([]VisorSummary, 0, len(heartbeatVisors))

	for _, pkHex := range heartbeatVisors {
		var pk cipher.PubKey
		if err := pk.UnmarshalText([]byte(pkHex)); err != nil {
			continue
		}

		// Online = has 1+ delegated servers in current dmsg discovery entry.
		online := false
		entry, err := r.Entry(ctx, pk)
		if err == nil && entry.Client != nil && len(entry.Client.DelegatedServers) > 0 {
			online = true
		}

		version := r.versionLatest(ctx, pkHex, now)

		summary := VisorSummary{
			PK:      pk,
			Online:  online,
			Version: version,
		}

		if v2 || timeline {
			if summary.Daily, err = r.getDailyUptime(ctx, pkHex, now); err != nil {
				return nil, fmt.Errorf("uptime of %s: %w", pkHex, err)
			}
		}
		if timeline {
			summary.Timeline = r.GetDailyTimeline(ctx, pkHex, now)
		}

		result = append(result, summary)
	}

	return result, nil
}

func (r *redisStore) getDailyUptime(ctx context.Context, pkHex string, now time.Time) (map[string]string, error) {
	daily := make(map[string]string)

	// Pipeline all history days' HGet into ONE round-trip instead of
	// uptimeHistoryDays sequential calls (per-visor cost across ~1375 visors).
	dates := make([]string, uptimeHistoryDays)
	cmds := make([]*redis.StringCmd, uptimeHistoryDays)
	pipe := r.client.Pipeline()
	for i := range uptimeHistoryDays {
		dates[i] = now.AddDate(0, 0, -i).Format("2006-01-02")
		cmds[i] = pipe.HGet(ctx, uptimeKey(pkHex, dates[i]), "count")
	}
	// Missing keys surface as redis.Nil on the individual command; handled per
	// command below, so a non-nil Exec error (e.g. redis.Nil) is not fatal here.
	_, _ = pipe.Exec(ctx) //nolint:errcheck

	for i, cmd := range cmds {
		countStr, err := cmd.Result()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil {
			return nil, err
		}
		count, err := strconv.ParseFloat(countStr, 64)
		if err != nil {
			continue
		}
		pct := (count / expectedHeartbeatsPerDay) * 100
		if pct > 100 {
			pct = 100
		}
		daily[dates[i]] = fmt.Sprintf("%.2f", pct)
	}
	return daily, nil
}

func (r *redisStore) GetDailyTimeline(ctx context.Context, pkHex string, now time.Time) map[string]string {
	timelines := make(map[string]string)

	// Read each day's bitmap in one MGET and extract bits in Go, since per-slot GETBIT made
	// /uptimes?v=v3 hang past 60s.
	keys := make([]string, uptimeHistoryDays)
	dates := make([]string, uptimeHistoryDays)
	for i := range uptimeHistoryDays {
		dates[i] = now.AddDate(0, 0, -i).Format("2006-01-02")
		keys[i] = uptimeTimelineKey(pkHex, dates[i])
	}

	vals, err := r.client.MGet(ctx, keys...).Result()
	if err != nil {
		return timelines
	}

	for i, v := range vals {
		s, ok := v.(string)
		if !ok || s == "" {
			continue
		}
		raw := []byte(s)
		var buf [timelineSlots]byte
		anyFound := false
		for slot := range timelineSlots {
			// Redis bit ordering: offset 0 is the MSB of byte 0 (matches GETBIT).
			byteIdx := slot / 8
			var bit byte
			if byteIdx < len(raw) {
				bit = (raw[byteIdx] >> (7 - uint(slot%8))) & 1
			}
			if bit == 1 {
				buf[slot] = '.'
				anyFound = true
			} else {
				buf[slot] = ' '
			}
		}
		if anyFound {
			timelines[dates[i]] = string(buf[:])
		}
	}
	return timelines
}

func inboxKey(pk cipher.PubKey) string { return "inbox:" + pk.Hex() }

// SetInbox implements InboxStore.
func (r *redisStore) SetInbox(ctx context.Context, pk cipher.PubKey, record []byte, ttl time.Duration) error {
	if err := r.client.Set(ctx, inboxKey(pk), record, ttl).Err(); err != nil {
		log.WithError(err).Error("Failed to set inbox record in redis")
		return disc.ErrUnexpected
	}
	return nil
}

// Inbox implements InboxStore.
func (r *redisStore) Inbox(ctx context.Context, pk cipher.PubKey) ([]byte, error) {
	b, err := r.client.Get(ctx, inboxKey(pk)).Bytes()
	if err == redis.Nil {
		return nil, disc.ErrKeyNotFound
	}
	if err != nil {
		return nil, disc.ErrUnexpected
	}
	return b, nil
}
