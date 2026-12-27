// Package store pkg/deployment/tpd/store/redis_uptime.go c3-net-discovery
package store

import (
	"context"
	"errors"
	"fmt"
	"math/bits"
	"strconv"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

// uptimeKey returns the Redis key for a visor's heartbeat data on a given date.
func uptimeKey(pk string, date string) string {
	return fmt.Sprintf("%s:uptime:%s:%s", serviceName, pk, date)
}

// uptimeOnlineKey returns the Redis key for the set of visors seen on date.
func uptimeOnlineKey(date string) string {
	return fmt.Sprintf("%s:uptime:online:%s", serviceName, date)
}

// uptimeTimelineKey returns the Redis key for a visor's timeline bitmap on a given date.
// The bitmap has 288 bits — one per 5-minute slot in the day.
func uptimeTimelineKey(pk string, date string) string {
	return fmt.Sprintf("%s:uptime:%s:%s:timeline", serviceName, pk, date)
}

// currentTimelineSlot returns the 0-based slot index for the given time (0–287).
func currentTimelineSlot(t time.Time) int64 {
	return int64(t.Hour()*12 + t.Minute()/5)
}

// GetAllVisorSummaries returns a summary for every visor seen in the history
// window or with transports now. Online means two or more non-dmsg transports.
func (s *redisStore) GetAllVisorSummaries(ctx context.Context, v2 bool, timeline bool) ([]VisorSummary, error) {
	now := time.Now().UTC()

	// Every visor seen in the history window, so one that is offline now still
	// shows the days it was up. The reward run reads yesterday after midnight.
	heartbeatVisors, err := s.client.SUnion(ctx, uptimeOnlineKeysHistory(now)...).Result()
	if err != nil {
		return nil, fmt.Errorf("visors seen: %w", err)
	}

	// Count p2p transports per visor for online determination.
	//
	// An incomplete count here marks live visors offline: online is
	// `p2pCounts[pk] >= minP2PTransportsOnline`, so transports missing from a
	// short read push visors under the bar. Uptime feeds the reward
	// threshold, so a wrong answer is worse than none — fail rather than
	// publish a summary built on a partial count.
	p2pCounts, err := s.getP2PTransportCounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("visor summaries: %w", err)
	}

	// Merge heartbeat visors and visors with p2p transports.
	allVisors := make(map[string]struct{})
	for _, pk := range heartbeatVisors {
		allVisors[pk] = struct{}{}
	}
	for pk := range p2pCounts {
		allVisors[pk] = struct{}{}
	}

	if len(allVisors) == 0 {
		return []VisorSummary{}, nil
	}

	result := make([]VisorSummary, 0, len(allVisors))

	for pkHex := range allVisors {
		var pk cipher.PubKey
		if err := pk.UnmarshalText([]byte(pkHex)); err != nil {
			continue
		}

		// Online = has 2+ transports of any type but dmsg.
		// This indicates genuine peer-to-peer network participation,
		// not just dmsg infrastructure connectivity.
		online := p2pCounts[pkHex] >= minP2PTransportsOnline

		version := s.versionLatest(ctx, pkHex, now)

		summary := VisorSummary{
			PK:      pk,
			Online:  online,
			Version: version,
		}

		// Add daily history for v2+
		if v2 || timeline {
			if summary.Daily, err = s.getDailyUptime(ctx, pkHex, now); err != nil {
				return nil, fmt.Errorf("uptime of %s: %w", pkHex, err)
			}
		}

		// Add timeline bitmaps for v3
		if timeline {
			summary.Timeline = s.GetDailyTimeline(ctx, pkHex, now)
		}

		result = append(result, summary)
	}

	return result, nil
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
func (s *redisStore) versionLatest(ctx context.Context, pkHex string, now time.Time) string {
	for i := range uptimeHistoryDays {
		v, err := s.client.HGet(ctx, uptimeKey(pkHex, now.AddDate(0, 0, -i).Format("2006-01-02")), "version").Result()
		if err == nil && v != "" {
			return v
		}
	}
	return ""
}

// getDailyUptime computes the last 7 days of uptime percentages for a visor.
func (s *redisStore) getDailyUptime(ctx context.Context, pkHex string, now time.Time) (map[string]string, error) {
	daily := make(map[string]string)
	cmds := make([]*redis.StringCmd, uptimeHistoryDays)
	pipe := s.client.Pipeline()
	for i := range cmds {
		cmds[i] = pipe.HGet(ctx, uptimeKey(pkHex, now.AddDate(0, 0, -i).Format("2006-01-02")), "count")
	}
	_, _ = pipe.Exec(ctx) //nolint:errcheck // per-command results below

	for i, cmd := range cmds {
		date := now.AddDate(0, 0, -i).Format("2006-01-02")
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

		pct := (count / expectedVisorHeartbeatsPerDay) * 100
		if pct > 100 {
			pct = 100
		}
		daily[date] = fmt.Sprintf("%.2f", pct)
	}

	return daily, nil
}

// getDailyTimeline reads the timeline bitmap for each of the last 7 days and
// converts it to a 288-char string per day. '.' = heartbeat received in that
// 5-minute slot, ' ' = missed.
func (s *redisStore) GetDailyTimeline(ctx context.Context, pkHex string, now time.Time) map[string]string {
	timelines := make(map[string]string)
	cmds := make([]*redis.StringCmd, uptimeHistoryDays)
	pipe := s.client.Pipeline()
	for i := range cmds {
		cmds[i] = pipe.Get(ctx, uptimeTimelineKey(pkHex, now.AddDate(0, 0, -i).Format("2006-01-02")))
	}
	_, _ = pipe.Exec(ctx) //nolint:errcheck // per-command results below
	for i, cmd := range cmds {
		if raw, err := cmd.Bytes(); err == nil && len(raw) > 0 {
			if line, ok := renderTimeline(raw); ok {
				timelines[now.AddDate(0, 0, -i).Format("2006-01-02")] = line
			}
		}
	}
	return timelines
}

// A transport's day hash (type, last_seen) and the day's online set are only
// ever read for today, so they outlive the day by half a day. The timeline
// is read back a week. With the archive (tp_timeline_archive.go) days older
// than yesterday are read from disk, so it leaves redis as soon; without it
// it keeps eight days.
const (
	tpUptimeTodayTTL            = 36 * time.Hour
	tpUptimeTimelineTTL         = 8 * 24 * time.Hour
	tpUptimeTimelineArchivedTTL = 36 * time.Hour
)

// expireTimeline sets the life of the timeline key for date. With the archive it
// counts from the day's end, so the archive pass finds the key however early it was written.
func (s *redisStore) expireTimeline(ctx context.Context, pipe redis.Pipeliner, key, date string) {
	day, err := time.Parse("2006-01-02", date)
	if s.uptimeArchive == "" || err != nil {
		pipe.Expire(ctx, key, tpUptimeTimelineTTL)
		return
	}
	at := day.Add(24*time.Hour + tpUptimeTimelineArchivedTTL)
	if late := time.Now().Add(tpUptimeTimelineArchivedTTL); late.After(at) {
		at = late // a day still waiting for its archive keeps 36 h from this write
	}
	pipe.ExpireAt(ctx, key, at)
}

func tpUptimeKey(tpID string, date string) string {
	return fmt.Sprintf("%s:tp-uptime:%s:%s", serviceName, tpID, date)
}

func tpUptimeOnlineKey(date string) string {
	return fmt.Sprintf("%s:tp-uptime:online:%s", serviceName, date)
}

// tpUptimeOnlineWanted reports whether a heartbeat for date belongs in that
// day's online set. Only today's set is read, and a visor replaying an old
// sample kept a week of past sets alive at 13 MB each (prod01, 2026-11-25).
func tpUptimeOnlineWanted(date string, now time.Time) bool {
	return date >= now.UTC().Format("2006-01-02")
}

// tracksUptime reports whether a transport type gets an uptime timeline:
// every type but dmsg, as for a visor's online count.
func tracksUptime(tpType string) bool {
	return tpType != "" && tpType != "dmsg" && tpType != string(tptypes.LOCAL)
}

func tpUptimeTimelineKey(tpID string, date string) string {
	return fmt.Sprintf("%s:tp-uptime:%s:%s:timeline", serviceName, tpID, date)
}

func (s *redisStore) RecordTransportHeartbeat(ctx context.Context, tpID uuid.UUID, tpType string, at time.Time) error {
	if !tracksUptime(tpType) {
		return nil
	}

	if at.IsZero() {
		at = time.Now()
	}
	at = at.UTC()
	if s.beats.recorded(tpID, at) {
		return nil // this slot is already written (transport_beat_memo.go)
	}
	date := at.Format("2006-01-02")
	idStr := tpID.String()
	key := tpUptimeKey(idStr, date)

	pipe := s.client.Pipeline()

	pipe.HSet(ctx, key, "type", tpType)
	pipe.HSet(ctx, key, "last_seen", at.Unix())
	pipe.Expire(ctx, key, tpUptimeTodayTTL)

	if tpUptimeOnlineWanted(date, time.Now()) {
		pipe.SAdd(ctx, tpUptimeOnlineKey(date), idStr)
		pipe.Expire(ctx, tpUptimeOnlineKey(date), tpUptimeTodayTTL)
	}

	tlKey := tpUptimeTimelineKey(idStr, date)
	pipe.SetBit(ctx, tlKey, currentTimelineSlot(at), 1)
	s.expireTimeline(ctx, pipe, tlKey, date)

	if _, err := pipe.Exec(ctx); err != nil {
		// Reward-critical (see RecordHeartbeat): surface store failures at Warn
		// rather than letting best-effort callers discard them silently.
		s.log.WithError(err).Warn("RecordTransportHeartbeat: failed to persist transport heartbeat (uptime data lost for this tick)")
		return err
	}
	s.beats.note(tpID, at)
	return nil
}

// transportTimelineBitmapBytes is the expected wire size of a single
// day's bitmap (288 5-min slots, MSB-first, matches the visor side).
const transportTimelineBitmapBytes = 36

// IngestTransportTimeline OR-merges a visor-supplied per-transport
// uptime bitmap into TPD's stored bitmap for that day. Both edges of
// a transport publish their own bitmap independently, and the existing
// per-tick heartbeat path also sets bits in the same key, so UNION
// semantics (rather than overwrite) keeps every observation.
//
// Implementation: write the incoming blob into a short-lived key,
// BITOP OR into the persistent key, then clean up. Server-side OR is
// O(36 bytes) and avoids any client-side read-modify-write race.
func (s *redisStore) IngestTransportTimeline(ctx context.Context, tpID uuid.UUID, date string, bitmap []byte) error {
	if len(bitmap) != transportTimelineBitmapBytes {
		return fmt.Errorf("transport timeline: expected %d bytes, got %d", transportTimelineBitmapBytes, len(bitmap))
	}
	if !validDateKey(date) {
		return fmt.Errorf("transport timeline: invalid date %q", date)
	}
	day, err := time.Parse("2006-01-02", date)
	if age := time.Since(day); err != nil || age < -24*time.Hour || age > tpUptimeTimelineTTL {
		return fmt.Errorf("transport timeline: date %q is outside the days kept", date)
	}
	if s.timelineDayArchived(date, time.Now()) {
		return nil // read from the archive; a write would only bring the key back
	}
	idStr := tpID.String()
	tlKey := tpUptimeTimelineKey(idStr, date)
	stagingKey := tlKey + ":ingest"

	pipe := s.client.Pipeline()
	pipe.Set(ctx, stagingKey, string(bitmap), time.Minute)
	pipe.BitOpOr(ctx, tlKey, tlKey, stagingKey)
	s.expireTimeline(ctx, pipe, tlKey, date)
	pipe.Del(ctx, stagingKey)
	_, err = pipe.Exec(ctx)
	return err
}

// validDateKey rejects anything that isn't a YYYY-MM-DD string. Defends
// the redis keyspace against malformed leaf paths.
func validDateKey(date string) bool {
	if len(date) != len("2006-01-02") {
		return false
	}
	if date[4] != '-' || date[7] != '-' {
		return false
	}
	for i, c := range date {
		if i == 4 || i == 7 {
			continue
		}
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func (s *redisStore) GetTransportUptimeSummaries(ctx context.Context, tpIDs []uuid.UUID, v2 bool, timeline bool) ([]TransportUptimeSummary, error) {
	now := time.Now().UTC()
	today := now.Format("2006-01-02")

	// If no specific IDs requested, get all seen today.
	if len(tpIDs) == 0 {
		members, err := s.client.SMembers(ctx, tpUptimeOnlineKey(today)).Result()
		if err != nil {
			return nil, err
		}
		for _, m := range members {
			if id, perr := uuid.Parse(m); perr == nil {
				tpIDs = append(tpIDs, id)
			}
		}
	}

	// Days older than yesterday come from the archive, read once for all ids.
	var arch map[string]map[uuid.UUID][]byte
	if v2 || timeline {
		arch = s.archivedTimelines(tpIDs, now)
	}
	result := make([]TransportUptimeSummary, 0, len(tpIDs))
	var seen []*redis.SliceCmd // of the current batch
	for n, id := range tpIDs {
		idStr := id.String()
		if n%scanBatch == 0 {
			batch := tpIDs[n:min(n+scanBatch, len(tpIDs))]
			pipe := s.client.Pipeline()
			seen = make([]*redis.SliceCmd, len(batch))
			for i, b := range batch {
				seen[i] = pipe.HMGet(ctx, tpUptimeKey(b.String(), today), "last_seen", "type")
			}
			if _, err := pipe.Exec(ctx); err != nil {
				return nil, err
			}
		}

		// Check online: has a heartbeat today and the transport entry still exists.
		online := false
		tpType := ""
		vals, err := seen[n%scanBatch].Result()
		if err == nil && len(vals) >= 2 {
			if lastStr, ok := vals[0].(string); ok {
				if lastSeen, perr := strconv.ParseInt(lastStr, 10, 64); perr == nil {
					if now.Sub(time.Unix(lastSeen, 0)) < onlineThresholdTP {
						online = true
					}
				}
			}
			if t, ok := vals[1].(string); ok {
				tpType = t
			}
		}

		summary := TransportUptimeSummary{
			ID:     id,
			Online: online,
			Type:   tpType,
		}

		if v2 || timeline {
			summary.Daily, summary.Timeline = s.transportDays(ctx, idStr, now, arch, true, timeline)
			if !timeline {
				summary.Timeline = nil
			}
		}

		result = append(result, summary)
	}

	return result, nil
}

func (s *redisStore) GetTransportUptimeByVisor(ctx context.Context, pk cipher.PubKey, v2 bool, timeline bool) ([]TransportUptimeSummary, error) {
	// Get all transport IDs for this visor from the edge index.
	entries, err := s.GetTransportsByEdge(ctx, pk)
	if err != nil {
		return nil, err
	}

	ids := make([]uuid.UUID, 0, len(entries))
	for _, e := range entries {
		if tracksUptime(string(e.Type)) {
			ids = append(ids, e.ID)
		}
	}

	return s.GetTransportUptimeSummaries(ctx, ids, v2, timeline)
}

// transportDays returns a transport's daily uptime percentages and rendered
// timelines over the read window. Each day's bitmap is redis's, OR'd with the
// archived one where the day is archived (arch, from archivedTimelines).
func (s *redisStore) transportDays(ctx context.Context, tpID string, now time.Time,
	arch map[string]map[uuid.UUID][]byte, wantDaily, wantTimeline bool) (daily, timelines map[string]string) {
	id, _ := uuid.Parse(tpID) //nolint:errcheck // a bad ID only misses the archive
	pipe := s.client.Pipeline()
	cmds := make([]*redis.StringCmd, uptimeHistoryDays)
	dates := make([]string, uptimeHistoryDays)
	for i := range uptimeHistoryDays {
		dates[i] = now.AddDate(0, 0, -i).Format("2006-01-02")
		cmds[i] = pipe.Get(ctx, tpUptimeTimelineKey(tpID, dates[i]))
	}
	_, _ = pipe.Exec(ctx) //nolint:errcheck // per-command results below
	daily, timelines = make(map[string]string), make(map[string]string)
	for i, c := range cmds {
		raw, _ := c.Bytes() //nolint:errcheck // a missing day is empty
		if old := arch[dates[i]][id]; len(old) > 0 {
			raw = orBitmaps(raw, old)
		}
		set := 0
		for _, b := range raw {
			set += bits.OnesCount8(b)
		}
		if set == 0 {
			continue
		}
		if wantDaily {
			daily[dates[i]] = fmt.Sprintf("%.2f", float64(set)/timelineSlots*100)
		}
		if wantTimeline {
			timelines[dates[i]], _ = renderTimeline(raw)
		}
	}
	return daily, timelines
}

// orBitmaps returns the union of two bitmaps of possibly different lengths.
func orBitmaps(a, b []byte) []byte {
	if len(a) < len(b) {
		a, b = b, a
	}
	out := append([]byte(nil), a...)
	for i := range b {
		out[i] |= b[i]
	}
	return out
}

func (s *redisStore) GetTransportDailyTimeline(ctx context.Context, tpID string, now time.Time) map[string]string {
	var arch map[string]map[uuid.UUID][]byte
	if id, err := uuid.Parse(tpID); err == nil {
		arch = s.archivedTimelines([]uuid.UUID{id}, now)
	}
	_, timelines := s.transportDays(ctx, tpID, now, arch, false, true)
	return timelines
}

// renderTimeline renders a day's bitmap as "." for up and " " for down,
// false when no bit is set.
func renderTimeline(raw []byte) (string, bool) {
	var buf [timelineSlots]byte
	anyFound := false
	for slot := range timelineSlots {
		byteIdx := slot / 8
		if byteIdx >= len(raw) {
			buf[slot] = ' '
			continue
		}
		// Redis SETBIT stores bits MSB-first within each byte —
		// matching pkg/visor/stats/bitmap.go and pkg/serviceuptime.
		if raw[byteIdx]&(1<<uint(7-slot%8)) != 0 {
			buf[slot] = '.'
			anyFound = true
		} else {
			buf[slot] = ' '
		}
	}
	if !anyFound {
		return "", false
	}
	return string(buf[:]), true
}
