// Package visor pkg/visor/init_stats.go c3-vis-core
// initStats opens the bbolt store, builds the probes and Tracker, and registers Close on
// the close stack.
package visor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcurl"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/telemetrywire"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/visor/stats"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

const (
	defaultStatsSampleInterval = time.Minute
	defaultStatsRetentionDays  = 30
	defaultCXOPublishWindow    = 7
	skynetMinTransports        = 2 // matches "skynet online" semantics in §07
)

func initStats(_ context.Context, v *Visor, log *logging.Logger) error {
	conf := v.conf.Stats
	if conf != nil && conf.Disabled {
		log.Info("Stats: disabled by config; skipping bbolt store and CXO publisher")
		v.setTPDLeafPubReason("stats disabled by config")
		startVisorCharts(v, nil, log)
		return nil
	}

	path := statsPath(v, conf)
	// OpenStore silently moves a corrupt file aside, so log the rename.
	prevBakSet := corruptBakSet(path)
	store, err := stats.OpenStore(path)
	if err != nil {
		return fmt.Errorf("stats: open store at %s: %w", path, err)
	}
	if newBak := newCorruptBak(path, prevBakSet); newBak != "" {
		log.WithField("path", path).WithField("moved_to", newBak).
			Warn("Stats: bbolt store was corrupt; moved aside and recreated empty")
	}

	publishWindow := publishWindowDays(conf)
	tracker := stats.NewTracker(store, stats.Probes{
		Transports:    transportsProbe(v),
		TierStates:    tierStatesProbe(v),
		ServiceStates: serviceStatesProbe(v),
	}, stats.Config{
		SampleInterval:    sampleInterval(conf),
		RetentionDays:     retentionDays(conf),
		PublishWindowDays: publishWindow,
		Logger:            log,
	})

	// A CXO publisher failure is not fatal, subscribers just get no push updates.
	pub, sink := buildStatsPublisher(v, log)
	var tplistPub *treestore.Publisher
	if pub != nil {
		// Publish only live transports, or stale records bloat the Root TPD fills. The returned
		// signatures stop the first tick re-putting them.
		liveIDs := liveTransportIDs(v)
		shardSigs, err := seedSinkFromStore(store, sink, publishWindow, liveIDs, log)
		if err != nil {
			log.WithError(err).Warn("Stats: hydrating CXO publisher from bbolt failed")
		}
		tracker.SeedPublishedShards(shardSigs)
		// The hydrated Root may hold legacy current leaves or dead shards, so prune them.
		if pruned := pruneStaleTelemetryLeaves(pub, sink, liveIDs); pruned > 0 {
			log.WithField("pruned", pruned).
				Info("Stats: pruned stale/legacy telemetry leaves persisted on the feed")
		}
		tracker.SetSink(sink)

		// The tp-list rides this feed, so a visor keeps one CXO conn to TPD.
		// Stats.DedicatedTPListFeed=true restores the port-69 feed if TPD under-fills.
		if conf != nil && conf.DedicatedTPListFeed {
			tplistPub = buildTPListPublisher(v, log)
		}
		leafPub := pub
		if tplistPub != nil {
			leafPub = tplistPub
		}
		// The transport manager mirrors the tp-list leaf to TPD through this publisher.
		if v.tpM != nil {
			v.tpM.SetTPDLeafPublisher(leafPub)
		}
		// Keep the publishers so `visor state --jq '.cxo'` can show their health.
		v.setSystemCXOPub(pub)
		v.setTPListCXOPub(tplistPub)

		// Register both feeds so allowlists are re-applied when the peer whitelist changes.
		tpdPK, tpdOK := tpdCXOPeer(v)
		v.registerGatedCXOFeed(pub, tpdPK, tpdOK)
		v.registerGatedCXOFeed(tplistPub, tpdPK, tpdOK)
	}

	tracker.Run(v.ctx)
	v.statsTracker = tracker
	startVisorCharts(v, store, log)
	v.pushCloseStack("stats", func() error {
		err := tracker.Close()
		if pub != nil {
			if perr := pub.Close(); perr != nil && err == nil {
				err = perr
			}
		}
		if tplistPub != nil {
			if perr := tplistPub.Close(); perr != nil && err == nil {
				err = perr
			}
		}
		return err
	})

	// Give the log server the store for /stats/*. It is built earlier in initDmsg, and the
	// nil check guards against init order changes.
	v.initLock.RLock()
	lsAPI := v.logServer.api
	v.initLock.RUnlock()
	if lsAPI != nil {
		lsAPI.SetStatsReader(tracker.Store())
	}

	// Redial TPD periodically so it subscribes back. ConnectPK is idempotent, so this covers
	// first announce and reconnect.
	if pub != nil {
		if tpdPK, ok := tpdCXOPeer(v); ok {
			// Record the announces of whichever feed carries the transport
			// list: the combined feed, unless a dedicated one is configured.
			var pubStats, tplistStats *tpdAnnounceStats
			if tplistPub != nil {
				tplistStats = &v.tpdAnnounce
			} else {
				pubStats = &v.tpdAnnounce
			}
			go runAnnounceLoop(v.ctx, pub, tpdPK, log, pubStats, &v.sysFeedAnnounceOK)
			listPub := pub
			if tplistPub != nil {
				listPub = tplistPub
			}
			v.tpdFeed.Store(&tpdFeedRef{pub: listPub, tpd: tpdPK})
			// Announce the dedicated tp-list feed to TPD on its own port.
			if tplistPub != nil {
				go runAnnounceLoop(v.ctx, tplistPub, tpdPK, log, tplistStats, nil)
			}
		} else {
			log.Debug("Stats: no Transport.DiscoveryDmsg PK; skipping CXO announce loop")
		}
	}

	log.WithField("path", path).WithField("cxo", pub != nil).Info("Stats: telemetry store running")
	return nil
}

// announceInterval is how often the visor dials the TPD aggregator, short enough to
// recover within a minute.
const announceInterval = 30 * time.Second

// lastOK, when set, takes the time of each successful announce in Unix ns.
func runAnnounceLoop(ctx context.Context, pub *treestore.Publisher, tpdPK cipher.PubKey, log *logging.Logger, stats *tpdAnnounceStats, lastOK *atomic.Int64) {
	t := time.NewTicker(announceInterval)
	defer t.Stop()
	announceOnce(ctx, pub, tpdPK, log, stats, lastOK)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			announceOnce(ctx, pub, tpdPK, log, stats, lastOK)
		}
	}
}

func announceOnce(ctx context.Context, pub *treestore.Publisher, tpdPK cipher.PubKey, log *logging.Logger, stats *tpdAnnounceStats, lastOK *atomic.Int64) {
	// ConnectPK can block on a half-dead transport, so cap each attempt at half the interval.
	dctx, cancel := context.WithTimeout(ctx, announceInterval/2)
	defer cancel()
	err := pub.AnnounceTo(dctx, tpdPK)
	stats.record(tpdPK, err)
	if err == nil && lastOK != nil {
		lastOK.Store(time.Now().UnixNano())
	}
	if err != nil {
		// Trace-level: this races with TPD start-up and DMSG
		// readiness; transient failures are normal.
		log.WithError(err).WithField("tpd_pk", tpdPK).Trace("Stats: CXO announce to TPD failed")
	}
}

// tpdCXOPeer returns TPD's PK from discovery_dmsg, else discovery. Reading only
// discovery_dmsg silently starves TPD of bandwidth metrics (#3348).
func tpdCXOPeer(v *Visor) (cipher.PubKey, bool) {
	for _, raw := range []string{v.conf.Transport.DiscoveryDmsg, v.conf.Transport.Discovery} {
		if raw == "" {
			continue
		}
		var u dmsgcurl.URL
		if err := u.Fill(raw); err != nil {
			continue
		}
		if u.Scheme != "dmsg" {
			continue
		}
		return u.Addr.PK, true
	}
	return cipher.PubKey{}, false
}

// cxoPubStorage picks the CXO datastore. wasm must run in memory, or publisher creation
// fails and every CXO feed is silently lost.
func cxoPubStorage(dataDir string) (dir string, inMemory bool) {
	if runtime.GOOS == "js" {
		return "", true
	}
	return dataDir, false
}

// buildStatsPublisher builds the telemetry CXO feed. It returns nils without dmsg, and
// stats then run without push.
func buildStatsPublisher(v *Visor, log *logging.Logger) (*treestore.Publisher, stats.Sink) {
	if v.dmsgC == nil {
		log.Debug("Stats: dmsg client absent; CXO publisher not started")
		v.setTPDLeafPubReason("dmsg client absent")
		return nil, nil
	}
	dataDir, inMemDB := v.hostCXOPubStorage(filepath.Join(v.conf.LocalPath, "cxo-stats"), skyenv.DmsgCXOPort)
	// Only the peer whitelist and TPD may subscribe, and TPD must be allowed. nil means open
	// when nothing is known.
	tpdPK, tpdOK := tpdCXOPeer(v)
	allow := composeFeedAllowlist(v, tpdPK, tpdOK)
	// A 10s BatchWindow cuts fsyncs on write-sensitive media. Stats are sampled per minute,
	// so freshness is unaffected.
	pub, err := treestore.NewWithDMSG(dmsgcxo.Network{Client: v.dmsgC, Dialer: v.cxoDial}, v.conf.SK, treestore.PubConfig{
		Redial:              v.cxoRedial,
		BatchWindow:         10 * time.Second,
		Logger:              log,
		DataDir:             dataDir,
		InMemoryDB:          inMemDB,
		SubscriberAllowlist: allow,
		// The CXDS is a cache regenerated from stats.db, so skipping fdatasync cuts writes
		// safely.
		NoSyncCXDS: true,
	})
	if err != nil {
		log.WithError(err).Warn("Stats: CXO publisher init failed; continuing without push")
		v.setTPDLeafPubReason("cxo publisher init failed: " + err.Error())
		return nil, nil
	}
	v.trackCXOPublisher(skyenv.DmsgCXOPort, pub)
	log.WithField("feed_pk", pub.Feed()).WithField("data_dir", dataDir).
		Info("Stats: CXO publisher running")
	return pub, &cxoSink{pub: pub, log: log}
}

// buildTPListPublisher builds a second CXO node, same keys, for only the tp-list leaf so
// busy hubs fill fully. Nil means use the telemetry feed.
func buildTPListPublisher(v *Visor, log *logging.Logger) *treestore.Publisher {
	if v.dmsgC == nil {
		return nil
	}
	dataDir, inMemDB := v.hostCXOPubStorage(filepath.Join(v.conf.LocalPath, "cxo-tplist"), skyenv.DmsgVisorTPListCXOPort)
	// Same gate as the telemetry feed: peer whitelist ∪ consuming TPD.
	tpdPK, tpdOK := tpdCXOPeer(v)
	allow := composeFeedAllowlist(v, tpdPK, tpdOK)
	pub, err := treestore.NewWithDMSG(dmsgcxo.Network{Client: v.dmsgC, Dialer: v.cxoDial}, v.conf.SK, treestore.PubConfig{
		Redial: v.cxoRedial,
		// A short window keeps discovery prompt, and one small leaf causes no churn.
		BatchWindow:         2 * time.Second,
		Logger:              log,
		DataDir:             dataDir,
		InMemoryDB:          inMemDB,
		DmsgPort:            skyenv.DmsgVisorTPListCXOPort,
		SubscriberAllowlist: allow,
		// Content-addressed, rebuilt from the transport manager's live set
		// on every publishTPDList — safe to skip per-tx fdatasync.
		NoSyncCXDS: true,
	})
	if err != nil {
		log.WithError(err).Warn("Stats: dedicated tp-list CXO publisher init failed; " +
			"falling back to the combined telemetry feed for discovery")
		return nil
	}
	v.trackCXOPublisher(skyenv.DmsgVisorTPListCXOPort, pub)
	log.WithField("feed_pk", pub.Feed()).WithField("dmsg_port", skyenv.DmsgVisorTPListCXOPort).
		WithField("data_dir", dataDir).Info("Stats: dedicated tp-list CXO publisher running")
	return pub
}

// seedSinkFromStore publishes stored telemetry of liveIDs, so subscribers see data at
// once. It returns the shard signatures for the change gate.
func seedSinkFromStore(store *stats.Store, sink stats.Sink, publishWindowDays int, liveIDs map[uuid.UUID]struct{}, log *logging.Logger) (map[uint8][32]byte, error) {
	isLive := func(id uuid.UUID) bool {
		_, ok := liveIDs[id]
		return ok
	}
	sigs, err := stats.HydrateSink(store, sink, publishWindowDays, time.Now(), isLive)
	if err != nil {
		return nil, err
	}
	log.WithField("shard_leaves", len(sigs)).Debug("Stats: hydrated CXO publisher from bbolt")
	return sigs, nil
}

// liveTransportIDs returns the IDs of non-closed transports, which are eligible for the
// telemetry feed.
func liveTransportIDs(v *Visor) map[uuid.UUID]struct{} {
	out := make(map[uuid.UUID]struct{})
	if v.tpM == nil {
		return out
	}
	v.tpM.WalkTransports(func(tp *transport.ManagedTransport) bool {
		if !tp.Closed() {
			out[tp.Entry.ID] = struct{}{}
		}
		return true
	})
	return out
}

// currentLeafUUID parses "transports/<uuid>/current". ok is false for other paths.
func currentLeafUUID(path string) (uuid.UUID, bool) {
	segs := strings.Split(path, "/")
	if len(segs) != 3 || segs[0] != "transports" || segs[2] != "current" {
		return uuid.UUID{}, false
	}
	id, err := uuid.Parse(segs[1])
	if err != nil {
		return uuid.UUID{}, false
	}
	return id, true
}

// telemetryShardOfPath parses "transports/telemetry/<sh>", matching
// telemetrywire.LeafPath's lowercase 2-hex form.
func telemetryShardOfPath(path string) (uint8, bool) {
	const prefix = "transports/telemetry/"
	if !strings.HasPrefix(path, prefix) {
		return 0, false
	}
	rest := path[len(prefix):]
	if len(rest) != 2 {
		return 0, false
	}
	var sh uint8
	for _, c := range []byte(rest) {
		var d uint8
		switch {
		case c >= '0' && c <= '9':
			d = c - '0'
		case c >= 'a' && c <= 'f':
			d = c - 'a' + 10
		default:
			return 0, false
		}
		sh = sh<<4 | d
	}
	if sh >= telemetrywire.ShardCount {
		return 0, false
	}
	return sh, true
}

// pruneStaleTelemetryLeaves deletes legacy and dead-shard leaves. It deletes after the
// walk, since deleting inside it deadlocks on the publisher mutex.
func pruneStaleTelemetryLeaves(pub *treestore.Publisher, sink stats.Sink, liveIDs map[uuid.UUID]struct{}) int {
	if pub == nil || sink == nil {
		return 0
	}
	liveShards := make(map[uint8]struct{})
	for id := range liveIDs {
		liveShards[telemetrywire.ShardOf(id)] = struct{}{}
	}
	var stale []string
	pub.Walk("transports", func(path string, _ []byte) bool {
		if _, ok := currentLeafUUID(path); ok {
			stale = append(stale, path) // legacy per-transport current leaf
			return true
		}
		if sh, ok := telemetryShardOfPath(path); ok {
			if _, live := liveShards[sh]; !live {
				stale = append(stale, path)
			}
		}
		return true
	})
	for _, path := range stale {
		sink.Delete(path)
	}
	return len(stale)
}

// cxoSink adapts a treestore.Publisher to the stats.Sink contract.
// Errors are logged at debug level — sink mirroring is best-effort.
type cxoSink struct {
	pub *treestore.Publisher
	log *logging.Logger
}

func (s *cxoSink) Put(path string, value []byte) {
	if err := s.pub.Put(path, value); err != nil {
		s.log.WithError(err).WithField("path", path).Debug("Stats: CXO Put failed")
	}
}

func (s *cxoSink) Delete(path string) {
	if err := s.pub.Delete(path); err != nil {
		s.log.WithError(err).WithField("path", path).Debug("Stats: CXO Delete failed")
	}
}

// PutBatch writes a whole sample under one publisher mutex hop. Separate puts contended
// and cost much CPU under transport churn.
func (s *cxoSink) PutBatch(ops []stats.SinkOp) {
	if len(ops) == 0 {
		return
	}
	tsOps := make([]treestore.PutOp, 0, len(ops))
	for _, op := range ops {
		tsOps = append(tsOps, treestore.PutOp{Path: op.Path, Value: op.Value})
	}
	if err := s.pub.PutBatch(tsOps); err != nil {
		s.log.WithError(err).WithField("count", len(tsOps)).Debug("Stats: CXO PutBatch failed")
	}
}

func statsPath(v *Visor, conf *visorconfig.Stats) string {
	if conf != nil && conf.Path != "" {
		return conf.Path
	}
	return filepath.Join(v.conf.LocalPath, "stats.db")
}

// corruptBakSet snapshots existing "<path>.corrupt.<ts>" files, so newCorruptBak can find
// new ones.
func corruptBakSet(path string) map[string]struct{} {
	dir := filepath.Dir(path)
	base := filepath.Base(path) + ".corrupt."
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make(map[string]struct{})
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), base) {
			out[e.Name()] = struct{}{}
		}
	}
	return out
}

// newCorruptBak returns the name of a .corrupt.* file created since prev, or "".
func newCorruptBak(path string, prev map[string]struct{}) string {
	dir := filepath.Dir(path)
	base := filepath.Base(path) + ".corrupt."
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), base) {
			continue
		}
		if _, existed := prev[e.Name()]; !existed {
			return e.Name()
		}
	}
	return ""
}

func sampleInterval(conf *visorconfig.Stats) time.Duration {
	if conf == nil || conf.SampleInterval == 0 {
		return defaultStatsSampleInterval
	}
	return time.Duration(conf.SampleInterval)
}

func retentionDays(conf *visorconfig.Stats) int {
	if conf == nil || conf.RetentionDays == 0 {
		return defaultStatsRetentionDays
	}
	return conf.RetentionDays
}

func publishWindowDays(conf *visorconfig.Stats) int {
	if conf == nil || conf.CXOPublishWindow == 0 {
		return defaultCXOPublishWindow
	}
	return conf.CXOPublishWindow
}

// transportsProbe returns a closure that snapshots the visor's live
// transports each tick. Closed transports are filtered.
func transportsProbe(v *Visor) func() []stats.TransportProbe {
	return func() []stats.TransportProbe {
		if v.tpM == nil {
			return nil
		}
		var out []stats.TransportProbe
		// Once per tick, not per transport: both are the same for every one.
		self := v.selfPublicIP()
		localIPs, _ := netutil.LocalNetworkInterfaceIPs() //nolint:errcheck // best-effort; nil is handled
		v.tpM.WalkTransports(func(tp *transport.ManagedTransport) bool {
			if tp.Closed() {
				return true
			}
			bw := tp.GetBandwidth()
			lat := tp.GetLatencyStats()
			sent, recv := tp.Checkpoints()
			out = append(out, stats.TransportProbe{
				ID:            tp.Entry.ID,
				Edges:         []cipher.PubKey{tp.Entry.Edges[0], tp.Entry.Edges[1]},
				Type:          string(tp.Entry.Type),
				Label:         string(tp.Entry.Label),
				SentBytes:     bw.SentBytes,
				RecvBytes:     bw.RecvBytes,
				ThroughputBps: tp.GetThroughputBps(),
				LatencyMS:     stats.LatencyTriple{Min: lat.Min, Max: lat.Max, Avg: lat.Avg},
				SameNetwork:   tp.SameNetwork(self, localIPs),
				Sent:          wireCheckpoints(sent),
				Recv:          wireCheckpoints(recv),
			})
			return true
		})
		return out
	}
}

// tierStatesProbe returns the tier states probe. skynet means at least 2 live transports,
// the same rule TPD uses.
func tierStatesProbe(v *Visor) func() map[string]bool {
	return func() map[string]bool {
		states := map[string]bool{
			"process": true,
			"dmsg":    isDMSGOnline(v),
			"skynet":  countLiveTransports(v) >= skynetMinTransports,
		}
		return states
	}
}

func isDMSGOnline(v *Visor) bool {
	if v.dmsgC == nil {
		return false
	}
	// Do not use Ready(), a one-shot latch that never reopens. AllSessions() shows real
	// current dmsg connectivity.
	return len(v.dmsgC.AllSessions()) > 0
}

func countLiveTransports(v *Visor) int {
	if v.tpM == nil {
		return 0
	}
	n := 0
	v.tpM.WalkTransports(func(tp *transport.ManagedTransport) bool {
		if !tp.Closed() {
			n++
		}
		return true
	})
	return n
}

// serviceStatesProbe reports running apps by name, with visor always true. All apps are
// kept, not only those in Service Discovery.
func serviceStatesProbe(v *Visor) func() map[string]bool {
	return func() map[string]bool {
		states := map[string]bool{"visor": true}
		if v.procM == nil {
			return states
		}
		v.procM.Range(func(appName string, _ *appserver.Proc) bool {
			states[appName] = true
			return true
		})
		return states
	}
}

// wireCheckpoints converts a transport's digest state to its telemetry form.
func wireCheckpoints(s transport.DigestState) telemetrywire.DirCheckpoints {
	d := telemetrywire.DirCheckpoints{Epoch: s.Epoch}
	for i, cp := range s.Recent {
		d.Recent[i] = telemetrywire.Checkpoint{Offset: cp.Offset, Digest: cp.Digest}
	}
	for i, cp := range s.Coarse {
		d.Coarse[i] = telemetrywire.Checkpoint{Offset: cp.Offset, Digest: cp.Digest}
	}
	return d
}
