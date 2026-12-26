// Package stats pkg/visor/stats/tracker.go c3-vis-core
// The Tracker samples on a ticker, holding day-start bandwidth baselines. It pulls from
// probes, so there is no event machinery.
package stats

import (
	"bytes"
	"context"
	"crypto/sha256"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/telemetrywire"
)

// Tracker periodically samples transport bandwidth/latency and tier
// and service uptime, persisting rollups into a Store.
type Tracker struct {
	store    *Store
	log      *logging.Logger
	probes   Probes
	interval time.Duration
	keep     time.Duration
	// publishKeep is how much trailing history is mirrored to the Sink. 0 matches retention.
	publishKeep time.Duration

	mu        sync.Mutex
	sink      Sink
	baselines map[uuid.UUID]bandwidthBaseline
	// publishedShards holds each shard's last published signature, without sampled_at, so idle
	// shards are not re-Put. Guarded by mu.
	publishedShards map[uint8][32]byte
	// publishedCheckpoints is the same for the checkpoint shards.
	publishedCheckpoints map[uint8][32]byte
	lastDay              string // YYYY-MM-DD UTC of the most recent sample
	lastPruned           time.Time

	cancel context.CancelFunc
	done   chan struct{}
}

// Probes are the pull functions of each tick. They must be non-blocking and goroutine safe.
type Probes struct {
	// Transports returns the currently live transports.
	Transports func() []TransportProbe

	// TierStates returns process, dmsg and skynet states, absent meaning offline. Nil disables
	// tier sampling for the tick.
	TierStates func() map[string]bool

	// ServiceStates returns each service slug's state. Nil disables service sampling.
	ServiceStates func() map[string]bool
}

// TransportProbe is the per-transport view of each tick, local to keep the package apart
// from the transport API.
type TransportProbe struct {
	ID            uuid.UUID
	Edges         []cipher.PubKey
	Type          string
	Label         string
	SentBytes     uint64
	RecvBytes     uint64
	ThroughputBps float64
	LatencyMS     LatencyTriple
	// SameNetwork marks a transport to a visor on this one's own network
	// (transport.ManagedTransport.SameNetwork).
	SameNetwork bool
	// Sent and Recv are the stream digest checkpoints of the current conn.
	Sent, Recv telemetrywire.DirCheckpoints
}

// LatencyTriple carries the live min/max/avg snapshot. Tracker
// merges these into today's daily row and overwrites Current.
type LatencyTriple struct {
	Min, Max, Avg float64
}

type bandwidthBaseline struct {
	day  string
	sent uint64
	recv uint64
}

// Config bundles tracker tunables. Zero values mean "use defaults".
type Config struct {
	SampleInterval time.Duration // default 1m
	RetentionDays  int           // default 30
	// PublishWindowDays caps days mirrored to the Sink. 0 matches RetentionDays.
	PublishWindowDays int
	Logger            *logging.Logger
}

// NewTracker constructs a Tracker without starting it. It owns the store during Run, and
// Close releases it.
func NewTracker(store *Store, probes Probes, conf Config) *Tracker {
	if conf.SampleInterval <= 0 {
		conf.SampleInterval = time.Minute
	}
	if conf.RetentionDays <= 0 {
		conf.RetentionDays = 30
	}
	if conf.Logger == nil {
		conf.Logger = logging.MustGetLogger("visor-stats")
	}
	publishKeep := time.Duration(conf.PublishWindowDays) * 24 * time.Hour
	if conf.PublishWindowDays <= 0 {
		publishKeep = time.Duration(conf.RetentionDays) * 24 * time.Hour
	}
	return &Tracker{
		store:                store,
		log:                  conf.Logger,
		probes:               probes,
		interval:             conf.SampleInterval,
		keep:                 time.Duration(conf.RetentionDays) * 24 * time.Hour,
		publishKeep:          publishKeep,
		sink:                 noopSink{},
		baselines:            make(map[uuid.UUID]bandwidthBaseline),
		publishedShards:      make(map[uint8][32]byte),
		publishedCheckpoints: make(map[uint8][32]byte),
	}
}

// SeedPublishedShards records what HydrateSink already published, so the first tick does not
// re-Put it. Call before Run. The map is adopted.
func (t *Tracker) SeedPublishedShards(sigs map[uint8][32]byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if sigs == nil {
		sigs = make(map[uint8][32]byte)
	}
	t.publishedShards = sigs
}

// Store returns the bbolt store so HTTP and CXO readers can bypass the tracker.
func (t *Tracker) Store() *Store {
	return t.store
}

// Run starts the sampler and returns at once. It stops on ctx or Close, and a second Run
// does nothing.
func (t *Tracker) Run(ctx context.Context) {
	t.mu.Lock()
	if t.cancel != nil {
		t.mu.Unlock()
		return
	}
	loopCtx, cancel := context.WithCancel(ctx)
	t.cancel = cancel
	t.done = make(chan struct{})
	t.mu.Unlock()

	go t.loop(loopCtx)
}

// Close stops the sampler and closes the store. Safe to call multiple
// times.
func (t *Tracker) Close() error {
	t.mu.Lock()
	cancel := t.cancel
	done := t.done
	t.cancel = nil
	t.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
	return t.store.Close()
}

func (t *Tracker) loop(ctx context.Context) {
	defer close(t.done)

	// Take an immediate sample so the first observations don't have
	// to wait an interval — keeps `current` populated at startup.
	t.safeSample(time.Now())

	// Later samples fall on wall-clock interval boundaries, so the two edges
	// of a transport snapshot its stream checkpoints at nearly the same moment.
	for {
		wait := time.NewTimer(time.Until(time.Now().Truncate(t.interval).Add(t.interval)))
		select {
		case <-ctx.Done():
			wait.Stop()
			return
		case now := <-wait.C:
			t.safeSample(now)
		}
	}
}

// safeSample recovers panics, which would else silently kill the sampler and freeze uptime
// and bandwidth records.
func (t *Tracker) safeSample(now time.Time) {
	defer func() {
		if r := recover(); r != nil {
			t.log.WithField("panic", r).
				WithField("stack", string(debug.Stack())).
				Error("Stats sampler panicked; recovered. Continuing.")
		}
	}()
	t.sample(now)
}

// sample is one tick at time now. All bbolt writes share one transaction, and sink mirroring
// runs after commit so a slow sink holds no lock.
func (t *Tracker) sample(now time.Time) {
	utc := now.UTC()
	today := utc.Format(dateFmt)
	slot := SlotForTime(utc)

	t.mu.Lock()
	dayChanged := t.lastDay != "" && t.lastDay != today
	t.lastDay = today
	t.mu.Unlock()

	if dayChanged {
		t.runRetention(utc)
	}

	// ranProbe lets publishShards tell "no probe" from "no live transports".
	var entries []telemetrywire.Entry
	var checkpoints []telemetrywire.CheckpointEntry
	var ranProbe bool

	txErr := t.store.UpdateSample(func(stx *SampleTx) error {
		if probe := t.probes.Transports; probe != nil {
			ranProbe = true
			tps := probe()
			entries = make([]telemetrywire.Entry, 0, len(tps))
			for _, tp := range tps {
				if e, err := t.recordTransportTx(stx, tp, utc, today); err != nil {
					t.log.WithError(err).WithField("tp_id", tp.ID).
						Debug("Failed to record transport sample")
				} else {
					entries = append(entries, e)
				}
				if ck := (telemetrywire.CheckpointEntry{ID: tp.ID, Sent: tp.Sent, Recv: tp.Recv}); ck.Populated() {
					checkpoints = append(checkpoints, ck)
				}
			}
		}

		// Tier and service bitmaps stay in bbolt and are not mirrored, since the TPD feed is current
		// only.
		if probe := t.probes.TierStates; probe != nil {
			for tier, online := range probe() {
				if !online {
					continue
				}
				if err := stx.MarkTierSlot(tier, utc, slot); err != nil {
					t.log.WithError(err).WithField("tier", tier).
						Debug("Failed to mark tier slot")
				}
			}
		}

		if probe := t.probes.ServiceStates; probe != nil {
			for svc, online := range probe() {
				if !online {
					continue
				}
				if err := stx.MarkServiceSlot(svc, utc, slot); err != nil {
					t.log.WithError(err).WithField("service", svc).
						Debug("Failed to mark service slot")
				}
			}
		}
		return nil
	})
	if txErr != nil {
		t.log.WithError(txErr).Debug("Stats: sample tx failed")
		return
	}

	t.publishShards(entries, ranProbe)
	t.publishCheckpoints(checkpoints, ranProbe)
}

// publishShards mirrors only changed shards to at most 16 leaves and deletes emptied ones,
// so absence means dead. With ranProbe false it does nothing.
func (t *Tracker) publishShards(entries []telemetrywire.Entry, ranProbe bool) {
	if !ranProbe {
		return
	}

	// Group by shard, then sort each shard's entries by ID so both the
	// signature and the encoded blob are byte-stable across ticks.
	byShard := make(map[uint8][]telemetrywire.Entry, telemetrywire.ShardCount)
	for _, e := range entries {
		sh := telemetrywire.ShardOf(e.ID)
		byShard[sh] = append(byShard[sh], e)
	}
	for sh := range byShard {
		es := byShard[sh]
		slices.SortFunc(es, func(a, b telemetrywire.Entry) int {
			return bytes.Compare(a.ID[:], b.ID[:])
		})
		byShard[sh] = es
	}

	t.mu.Lock()
	sink := t.sink
	var ops []SinkOp
	var deletes []string
	// Re-Put shards whose meaningful content changed; record the new sig.
	for sh, es := range byShard {
		sig := shardSig(es)
		if prev, ok := t.publishedShards[sh]; ok && prev == sig {
			continue // unchanged — leave the existing leaf in place
		}
		t.publishedShards[sh] = sig
		ops = append(ops, SinkOp{Path: telemetrywire.LeafPath(sh), Value: telemetrywire.EncodeShard(sh, es)})
	}
	// Delete shards that were published before but have no live transports now.
	for sh := range t.publishedShards {
		if _, still := byShard[sh]; !still {
			deletes = append(deletes, telemetrywire.LeafPath(sh))
			delete(t.publishedShards, sh)
		}
	}
	t.mu.Unlock()

	if len(ops) > 0 {
		sink.PutBatch(ops)
	}
	for _, path := range deletes {
		sink.Delete(path)
	}
}

// shardSig is a signature without sampled_at, so idle shards are not re-Put. Entries must be
// sorted by ID.
func shardSig(entries []telemetrywire.Entry) [32]byte {
	stable := make([]telemetrywire.Entry, len(entries))
	copy(stable, entries)
	for i := range stable {
		stable[i].SampledAtUnix = 0
	}
	// Any shard byte works here — the signature only compares content;
	// ShardOf is identical for every entry in the slice anyway.
	var sh uint8
	if len(stable) > 0 {
		sh = telemetrywire.ShardOf(stable[0].ID)
	}
	return sha256.Sum256(telemetrywire.EncodeShard(sh, stable))
}

// sinkDelete reads the sink under the lock and deletes outside it, so a slow sink does not
// hold the mutex.
func (t *Tracker) sinkDelete(path string) {
	t.mu.Lock()
	sink := t.sink
	t.mu.Unlock()
	sink.Delete(path)
}

// recordTransportTx is recordTransport inside a SampleTx. It returns the wire entry for
// publishShards after commit.
func (t *Tracker) recordTransportTx(stx *SampleTx, tp TransportProbe, now time.Time, today string) (telemetrywire.Entry, error) {
	rec, err := stx.GetTransportRecord(tp.ID)
	if err != nil {
		return telemetrywire.Entry{}, err
	}
	if rec == nil {
		rec = &TransportRecord{
			ID:        tp.ID,
			Edges:     tp.Edges,
			Type:      tp.Type,
			Label:     tp.Label,
			FirstSeen: now,
		}
	}
	rec.LastSeen = now
	rec.Current = &LiveSnapshot{
		SentBytes:     tp.SentBytes,
		RecvBytes:     tp.RecvBytes,
		ThroughputBps: tp.ThroughputBps,
		LatencyMinMS:  tp.LatencyMS.Min,
		LatencyMaxMS:  tp.LatencyMS.Max,
		LatencyAvgMS:  tp.LatencyMS.Avg,
		SampledAt:     now,
		Type:          rec.Type,
		SameNetwork:   tp.SameNetwork,
	}

	t.mu.Lock()
	base, ok := t.baselines[tp.ID]
	if !ok || base.day != today {
		base = bandwidthBaseline{day: today, sent: tp.SentBytes, recv: tp.RecvBytes}
		t.baselines[tp.ID] = base
	}
	t.mu.Unlock()

	deltaSent := uint64(0)
	deltaRecv := uint64(0)
	if tp.SentBytes >= base.sent {
		deltaSent = tp.SentBytes - base.sent
	}
	if tp.RecvBytes >= base.recv {
		deltaRecv = tp.RecvBytes - base.recv
	}

	row := findOrAppendDaily(rec, today)
	row.SentBytes = deltaSent
	row.RecvBytes = deltaRecv
	mergeLatency(row, tp.LatencyMS)
	row.Samples++

	if err := stx.PutTransportRecord(rec); err != nil {
		return telemetrywire.Entry{}, err
	}

	idStr := tp.ID.String()
	// The daily rollup is not mirrored, since nothing reads it and it would take fill budget
	// from the discovery leaf.

	// Timeline bitmaps stay in bbolt only. Publishing them grew the Root so TPD could not fill
	// it and under-reported transports.
	slot := SlotForTime(now)
	if err := stx.MarkTransportSlot(idStr, now, slot); err != nil {
		t.log.WithError(err).WithField("tp_id", idStr).
			Debug("Stats: MarkTransportSlot failed")
	}
	return snapshotToEntry(tp.ID, rec.Current), nil
}

// findOrAppendDaily returns today's row, appending if needed. The list stays sorted by date.
func findOrAppendDaily(rec *TransportRecord, today string) *DailyRollup {
	if n := len(rec.Daily); n > 0 && rec.Daily[n-1].Date == today {
		return &rec.Daily[n-1]
	}
	rec.Daily = append(rec.Daily, DailyRollup{Date: today})
	return &rec.Daily[len(rec.Daily)-1]
}

// mergeLatency folds a sample into the day. Avg is Welford's mean, and the caller increments
// Samples afterwards.
func mergeLatency(row *DailyRollup, s LatencyTriple) {
	if s.Avg <= 0 {
		// No measurement this tick (transport may not have completed
		// a ping cycle yet). Don't pollute the day's running stats.
		return
	}
	if row.LatencyMinMS == 0 || s.Min < row.LatencyMinMS {
		row.LatencyMinMS = s.Min
	}
	if s.Max > row.LatencyMaxMS {
		row.LatencyMaxMS = s.Max
	}
	// Welford-style mean update; row.Samples is the count *before*
	// this sample, so n+1 in the denominator.
	n := float64(row.Samples)
	row.LatencyAvgMS = (row.LatencyAvgMS*n + s.Avg) / (n + 1)
}

// runRetention prunes old data at UTC-day rollover and startup, and deletes from the sink
// what left the store or the publish window.
func (t *Tracker) runRetention(now time.Time) {
	cutoff := now.Add(-t.keep)
	if removed, err := t.store.PruneBitmaps(cutoff); err != nil {
		t.log.WithError(err).Warn("Bitmap pruning failed")
	} else if removed > 0 {
		t.log.WithField("removed", removed).Debug("Pruned old bitmap keys")
	}

	cutoffDate := cutoff.UTC().Format(dateFmt)
	records, err := t.store.AllTransportRecords()
	if err != nil {
		t.log.WithError(err).Warn("Retention: enumerate transports failed")
		return
	}
	for _, rec := range records {
		// Sink-delete rows about to leave bbolt, to be defensive.
		droppedFromBolt := map[string]struct{}{}
		trimmed := rec.Daily[:0]
		for _, d := range rec.Daily {
			if d.Date < cutoffDate {
				droppedFromBolt[d.Date] = struct{}{}
				continue
			}
			trimmed = append(trimmed, d)
		}
		for date := range droppedFromBolt {
			t.sinkDelete(dailyTransportPath(rec.ID.String(), date))
			t.sinkDelete(transportTimelinePath(rec.ID.String(), date))
		}
		if len(trimmed) != len(rec.Daily) {
			rec.Daily = trimmed
			if err := t.store.PutTransportRecord(rec); err != nil {
				t.log.WithError(err).WithField("tp_id", rec.ID).
					Warn("Retention: rewrite transport record failed")
			}
		}
	}

	// Sink-prune dates still in bbolt but outside the publish window.
	t.sinkPruneOutsidePublishWindow(now)

	// Drop baselines of transports not sampled today, or the map grows with churn. Live ones
	// recreate theirs.
	today := now.UTC().Format(dateFmt)
	t.mu.Lock()
	for id, base := range t.baselines {
		if base.day != today {
			delete(t.baselines, id)
		}
	}
	t.lastPruned = now
	t.mu.Unlock()
}

// sinkPruneOutsidePublishWindow sink-deletes paths older than now-publishKeep.
func (t *Tracker) sinkPruneOutsidePublishWindow(now time.Time) {
	if t.publishKeep == 0 || t.publishKeep >= t.keep {
		// No narrower window than retention — nothing to prune.
		return
	}
	publishCutoff := now.Add(-t.publishKeep).UTC().Format(dateFmt)

	records, err := t.store.AllTransportRecords()
	if err != nil {
		return
	}
	for _, rec := range records {
		for _, d := range rec.Daily {
			if d.Date < publishCutoff {
				t.sinkDelete(dailyTransportPath(rec.ID.String(), d.Date))
				t.sinkDelete(transportTimelinePath(rec.ID.String(), d.Date))
			}
		}
	}

	tiers, err := t.store.TierNames()
	if err != nil {
		t.log.WithError(err).Warn("Stats: enumerate tiers for publish-window prune failed")
	}
	for _, tier := range tiers {
		dates, dErr := t.store.TierDates(tier)
		if dErr != nil {
			t.log.WithError(dErr).WithField("tier", tier).Debug("Stats: TierDates failed during prune")
			continue
		}
		for _, d := range dates {
			if d < publishCutoff {
				t.sinkDelete(tierBitmapPath(tier, d))
			}
		}
	}

	services, err := t.store.ServiceNames()
	if err != nil {
		t.log.WithError(err).Warn("Stats: enumerate services for publish-window prune failed")
	}
	for _, svc := range services {
		dates, dErr := t.store.ServiceDates(svc)
		if dErr != nil {
			t.log.WithError(dErr).WithField("service", svc).Debug("Stats: ServiceDates failed during prune")
			continue
		}
		for _, d := range dates {
			if d < publishCutoff {
				t.sinkDelete(serviceBitmapPath(svc, d))
			}
		}
	}

	// Walk the bucket, not rec.Daily, since bitmaps can outlive their transport record.
	tpIDs, err := t.store.TransportBitmapIDs()
	if err != nil {
		t.log.WithError(err).Warn("Stats: enumerate transport bitmaps for publish-window prune failed")
	}
	for _, id := range tpIDs {
		dates, dErr := t.store.TransportBitmapDates(id)
		if dErr != nil {
			t.log.WithError(dErr).WithField("tp_id", id).Debug("Stats: TransportBitmapDates failed during prune")
			continue
		}
		for _, d := range dates {
			if d < publishCutoff {
				t.sinkDelete(transportTimelinePath(id, d))
			}
		}
	}
}

// publishCheckpoints mirrors stream checkpoints as one leaf per shard, re-Putting changed
// shards and deleting empty ones.
func (t *Tracker) publishCheckpoints(entries []telemetrywire.CheckpointEntry, ranProbe bool) {
	if !ranProbe {
		return
	}
	byShard := make(map[uint8][]telemetrywire.CheckpointEntry)
	for _, e := range entries {
		sh := telemetrywire.ShardOf(e.ID)
		byShard[sh] = append(byShard[sh], e)
	}
	t.mu.Lock()
	sink := t.sink
	var ops []SinkOp
	var deletes []string
	for sh, es := range byShard {
		slices.SortFunc(es, func(a, b telemetrywire.CheckpointEntry) int {
			return bytes.Compare(a.ID[:], b.ID[:])
		})
		blob := telemetrywire.EncodeCheckpointShard(sh, es)
		sig := sha256.Sum256(blob)
		if prev, ok := t.publishedCheckpoints[sh]; ok && prev == sig {
			continue
		}
		t.publishedCheckpoints[sh] = sig
		ops = append(ops, SinkOp{Path: telemetrywire.CheckpointLeafPath(sh), Value: blob})
	}
	for sh := range t.publishedCheckpoints {
		if _, still := byShard[sh]; !still {
			deletes = append(deletes, telemetrywire.CheckpointLeafPath(sh))
			delete(t.publishedCheckpoints, sh)
		}
	}
	t.mu.Unlock()
	if sink == nil {
		return
	}
	if len(ops) > 0 {
		sink.PutBatch(ops)
	}
	for _, path := range deletes {
		sink.Delete(path)
	}
}
