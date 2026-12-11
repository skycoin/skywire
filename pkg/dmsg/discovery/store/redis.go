// Package store pkg/dmsg/discovery/store/redis.go c1-net-dmsg
package store

import (
	"cmp"
	"context"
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

// Entry cache bounds. 2048 entries easily covers the hot-key working
// set (dmsg servers + active visors) at ~200KB. 5s TTL is short enough
// that changes to a visor's DelegatedServers list propagate promptly
// yet long enough to absorb the repeated lookups that dominate read
// traffic. Writes invalidate proactively so TTL is a ceiling on
// staleness, not the normal case.
const (
	entryCacheSize = 2048
	entryCacheTTL  = 5 * time.Second
)

// serverEntryStaleAfter bounds how long a dmsg-server entry may go without
// a server-side re-registration before the discovery stops offering it.
//
// A server re-registers at least every dmsg.DefaultUpdateInterval, so three
// intervals is a comfortable margin over normal jitter. The bound exists
// because key existence alone stopped being proof of liveness once one key
// could hold both a Client and a Server section (#4787): a visor's client
// half keeps the shared Redis key (and its TTL) alive — over HTTP, and over
// the equal-sequence registration-over-CXO heartbeat, which rewrites the
// STORED entry — long after the in-process dmsg server behind the Server
// section has stopped listening. The entry then sits in discovery
// advertising a reachable address and ~1200 free sessions, clients keep
// picking it as a delegated server, and every dial to anything homed on it
// fails with "cannot connect to delegated server" (dmsg error 202).
// Observed in production: four folded visors whose dmsg listeners were down
// stayed in the server set for 13-22 minutes with a frozen sequence,
// which took the deployment services homed on them off the network.
//
// Staleness is judged on Entry.Timestamp, the registration instant. Only
// the SERVER role is withdrawn: the key is left in place, so the visor
// stays dialable as a client.
const serverEntryStaleAfter = 3 * dmsg.DefaultUpdateInterval

// serverEntryIsStale reports whether entry's registration is too old for it
// to still be offered as a dmsg server. A zero timestamp (entries written
// before timestamps were recorded) is never treated as stale.
func serverEntryIsStale(entry *disc.Entry, now time.Time) bool {
	if entry == nil || entry.Server == nil || entry.Timestamp == 0 {
		return false
	}
	return now.Sub(entryRegisteredAt(entry.Timestamp)) > serverEntryStaleAfter
}

// secondsTimestampCeiling separates the two units Entry.Timestamp is written
// in. Anything below it cannot be a nanosecond timestamp of a real date (1e12
// ns is 16 minutes past the epoch) and is therefore seconds; anything above it
// cannot be seconds (1e12 s is the year 33658).
const secondsTimestampCeiling = 1e12

// entryRegisteredAt interprets Entry.Timestamp, which is written in two
// different units in this codebase: disc.PutEntry stamps UnixNano (what every
// production entry carries), while several entry constructors and tests use
// Unix seconds. Guessing wrong by a factor of a billion is not a rounding
// error — reading a seconds value as nanoseconds dates the entry to 1970, so
// a live server would be judged stale and silently withdrawn from discovery
// forever. Accept both rather than trusting one.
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
	if err := json.Unmarshal(payload, &entry); err != nil {
		log.WithError(err).Warnf("Failed to unmarshal payload %q", payload)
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

	// A server-ONLY entry expires fast: a dmsg server re-registers every
	// update interval, so two of them is generous, and letting a dead one
	// linger is how clients end up dialing a delegated server that is gone.
	//
	// A DUAL entry — one key carrying both halves, which is what folding a
	// dmsg server into its visor produces (#4787) — must NOT take that TTL.
	// It is the same Redis key, so the two-minute expiry applied to the
	// visor's CLIENT registration too, dropping it from sixty minutes to
	// two: a thirtyfold cut in how long that visor tolerates a gap in its
	// own re-registration. Any hiccup longer than two minutes and it
	// vanishes from discovery outright — not merely unavailable as a
	// server, but unresolvable as a client, which is the harder failure and
	// the one its peers feel.
	//
	// The short TTL is no longer what retires a dead server anyway. #4797
	// judges server liveness from the registration timestamp and withdraws a
	// stale one from the servers set whether or not its key still exists. So
	// a dual entry keeping the client TTL loses nothing: its server half is
	// still withdrawn promptly, and its client half survives a hiccup.
	if entry.Server != nil && entry.Client == nil {
		timeout = dmsg.DefaultUpdateInterval * 2
	}
	err = r.client.Set(ctx, entry.Static.Hex(), payload, timeout).Err()
	if err != nil {
		log.WithError(err).Errorf("Failed to set entry in redis")
		return disc.ErrUnexpected
	}
	// Store the just-written entry in the cache. Previously this was
	// cache.invalidate, which forced the next reader to round-trip
	// Redis to refill the slot — pathological for hot PKs (dmsg-servers
	// repost on every session count change at 5-15 Hz; their entry is
	// also among the most-queried keys, so each post dropped the next
	// hundred-or-so reads through to Redis). Since SetEntry has the
	// canonical post-write value in hand and has just confirmed Redis
	// accepted it, populating the cache directly is both correct and
	// drastically more efficient. The cache TTL still bounds staleness
	// for the case where a Redis-side TTL silently expires the key.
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

// RemoveOldServerEntries implements Storer RemoveOldServerEntries for redisdb.
//
// Two things retire a server: its key is gone (expired via TTL), or its
// registration has gone stale while the key lives on because the same key
// also carries a Client section that keeps being refreshed (see
// serverEntryStaleAfter). In both cases the PK leaves the "servers" set so
// it is no longer selected as a delegated server. The key itself is left
// alone — the visor behind it stays reachable as a client.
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
		if entry == nil || entry.Server == nil || serverEntryIsStale(entry, now) {
			log.WithField("server_pk", server).
				WithField("registered_at", entry.Timestamp).
				Info("Withdrawing stale dmsg-server entry from the servers set")
			r.client.SRem(ctx, "servers", server)
		}
	}
	return nil
}

// RemoveStaleClientEntries scans the "clients" set and:
// - removes members whose Redis key no longer exists (expired via TTL)
// - applies defaultTTL to keys that have no expiration (pre-TTL legacy data)
// This is called periodically from RunBackgroundTasks to clean up entries
// that were written before the TTL feature was deployed.
func (r *redisStore) RemoveStaleClientEntries(ctx context.Context, defaultTTL time.Duration) (removed, ttlSet int, err error) {
	clients, err := r.client.SMembers(ctx, "clients").Result()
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
			r.client.SRem(ctx, "clients", pk) //nolint:errcheck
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

		if entry.Client != nil {
			entries = append(entries, entry)
		}
	}

	return entries, nil
}

/*
	<<< Integrated uptime tracking >>>
*/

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

func (r *redisStore) GetAllVisorSummaries(ctx context.Context, v2 bool, timeline bool) ([]VisorSummary, error) {
	now := time.Now().UTC()
	today := now.Format("2006-01-02")

	heartbeatVisors, err := r.client.SMembers(ctx, uptimeOnlineKey(today)).Result()
	if err != nil {
		heartbeatVisors = nil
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

		version := ""
		key := uptimeKey(pkHex, today)
		vals, err := r.client.HMGet(ctx, key, "version").Result()
		if err == nil && len(vals) >= 1 {
			if v, ok := vals[0].(string); ok {
				version = v
			}
		}

		summary := VisorSummary{
			PK:      pk,
			Online:  online,
			Version: version,
		}

		if v2 || timeline {
			summary.Daily = r.getDailyUptime(ctx, pkHex, now)
		}
		if timeline {
			summary.Timeline = r.GetDailyTimeline(ctx, pkHex, now)
		}

		result = append(result, summary)
	}

	return result, nil
}

func (r *redisStore) getDailyUptime(ctx context.Context, pkHex string, now time.Time) map[string]string {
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
		if err != nil {
			continue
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
	return daily
}

func (r *redisStore) GetDailyTimeline(ctx context.Context, pkHex string, now time.Time) map[string]string {
	timelines := make(map[string]string)

	// Fetch every history day's timeline bitmap in ONE MGET, then read the bits
	// locally, instead of uptimeHistoryDays × timelineSlots (288) individual
	// GETBIT commands. Each timeline is a Redis string bitmap (written with
	// SETBIT); GET/MGET returns the raw bytes and we extract the 288 bits in Go.
	// For the full network (~1375 visors × 7 days) the old path issued ~2.7M
	// GETBIT ops across ~9.6k pipeline round-trips and made GET /uptimes?v=v3
	// hang past 60s; this collapses it to one MGET per visor.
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

// pqBindingKey holds pk's binding. The prefix names the v3 format
// (docs/design/pq-identity.md §5). Records of the retired v2 format sit under
// "pqbinding:" and "pqbinding-history:", and nothing reads them.
func pqBindingKey(pk cipher.PubKey) string { return "pqbinding3:" + pk.Hex() }

// PQBinding implements Storer.
func (r *redisStore) PQBinding(ctx context.Context, pk cipher.PubKey) ([]byte, error) {
	b, err := r.client.Get(ctx, pqBindingKey(pk)).Bytes()
	if err == redis.Nil {
		return nil, disc.ErrKeyNotFound
	}
	if err != nil {
		return nil, disc.ErrUnexpected
	}
	return b, nil
}

// PQBindingSetFirst implements Storer. SETNX makes the first writer win
// across replicas sharing one redis.
func (r *redisStore) PQBindingSetFirst(ctx context.Context, pk cipher.PubKey, record []byte) ([]byte, error) {
	set, err := r.client.SetNX(ctx, pqBindingKey(pk), record, 0).Result()
	if err != nil {
		log.WithError(err).Error("Failed to set pq binding in redis")
		return nil, disc.ErrUnexpected
	}
	if set {
		return record, nil
	}
	return r.PQBinding(ctx, pk)
}

func pqBindingHistoryKey(pk cipher.PubKey) string { return "pqbinding3-history:" + pk.Hex() }

// pqBindingReplaceScript swaps the stored binding only while it still holds
// the one the rebind was checked against, and logs the rebind in the same step,
// so of two concurrent rebinds exactly one wins.
var pqBindingReplaceScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return 0 end
redis.call('SET', KEYS[1], ARGV[2])
redis.call('RPUSH', KEYS[2], ARGV[3])
return 1
`)

// PQBindingReplace implements Storer.
func (r *redisStore) PQBindingReplace(ctx context.Context, pk cipher.PubKey, current, next, record []byte) (bool, error) {
	n, err := pqBindingReplaceScript.Run(ctx, r.client,
		[]string{pqBindingKey(pk), pqBindingHistoryKey(pk)}, current, next, record).Int()
	if err != nil {
		log.WithError(err).Error("Failed to replace pq binding in redis")
		return false, disc.ErrUnexpected
	}
	return n == 1, nil
}

// PQBindingHistory implements Storer.
func (r *redisStore) PQBindingHistory(ctx context.Context, pk cipher.PubKey) ([][]byte, error) {
	items, err := r.client.LRange(ctx, pqBindingHistoryKey(pk), 0, -1).Result()
	if err != nil {
		return nil, disc.ErrUnexpected
	}
	out := make([][]byte, len(items))
	for i, s := range items {
		out[i] = []byte(s)
	}
	return out, nil
}
