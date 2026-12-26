// Package rpcgrpc pkg/visor/rpcgrpc/server_ping_tree.go c3-vis-core
// StreamPingTree runs the ping-tree BFS inside the visor.
// TODO: gate on the dmsgWL whitelist before opening it to the network.
package rpcgrpc

import (
	"context"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport"
)

// Defaults for unset PingTreeRequest fields.
const (
	defaultPingTreeTries         = 1
	defaultPingTreePacketSizeKb  = 2
	defaultPingTreePingTimeout   = 30 * time.Second
	defaultPingTreeSetupTimeout  = 30 * time.Second
	defaultPingTreeConcurrency   = 16
	pingTreeEventChannelCapacity = 256
)

// pingTreeCfg is the normalized request with all defaults resolved.
type pingTreeCfg struct {
	MaxLevel            int
	Hops                int
	Tries               int
	PacketSizeKb        int
	PingTimeout         time.Duration
	SetupTimeout        time.Duration
	Concurrency         int
	OnlineOnly          bool
	MinVersion          string
	UseTransportLatency bool
	DmsgOnly            bool
	DmsgPreCheck        bool
	Retries             int
	DryRun              bool
}

func normalizePingTreeRequest(req *PingTreeRequest) pingTreeCfg {
	c := pingTreeCfg{
		MaxLevel:            int(req.MaxLevel),
		Hops:                int(req.Hops),
		Tries:               int(req.Tries),
		PacketSizeKb:        int(req.PacketSizeKb),
		PingTimeout:         time.Duration(req.PingTimeoutNs),
		SetupTimeout:        time.Duration(req.SetupTimeoutNs),
		Concurrency:         int(req.Concurrency),
		OnlineOnly:          req.OnlineOnly,
		MinVersion:          req.MinVersion,
		UseTransportLatency: req.UseTransportLatency,
		DmsgOnly:            req.DmsgOnly,
		DmsgPreCheck:        req.DmsgPreCheck,
		Retries:             int(req.Retries),
		DryRun:              req.DryRun,
	}
	if c.Tries <= 0 {
		c.Tries = defaultPingTreeTries
	}
	if c.PacketSizeKb <= 0 {
		c.PacketSizeKb = defaultPingTreePacketSizeKb
	}
	if c.PingTimeout <= 0 {
		c.PingTimeout = defaultPingTreePingTimeout
	}
	if c.SetupTimeout <= 0 {
		c.SetupTimeout = defaultPingTreeSetupTimeout
	}
	if c.Concurrency <= 0 {
		c.Concurrency = defaultPingTreeConcurrency
	}
	return c
}

// pingTreeCandidate is a discovered (transport, peer) pair. Visited is keyed by remote PK,
// so a peer is pinged once.
type pingTreeCandidate struct {
	tpID     string
	tpType   string
	remotePK string
	parentPK string
	level    int
}

// pingTreeTotals accumulates run-wide counters. Read by the final
// RunDone emission. All fields are int32 for direct proto field copy.
type pingTreeTotals struct {
	mu              sync.Mutex
	discovered      atomic.Int32
	pinged          atomic.Int32
	succeeded       atomic.Int32
	failed          atomic.Int32
	skippedCached   atomic.Int32
	peakInFlight    int32
	currentInFlight atomic.Int32 // tracked via atomic, snapshot to peak under mu
}

// levelStats counts one BFS level for its LevelDone event, apart from run totals.
type levelStats struct {
	succeeded     atomic.Int32
	failed        atomic.Int32
	skippedCached atomic.Int32
}

func (t *pingTreeTotals) bumpInFlight(delta int32) {
	cur := t.currentInFlight.Add(delta)
	if delta > 0 {
		t.mu.Lock()
		if cur > t.peakInFlight {
			t.peakInFlight = cur
		}
		t.mu.Unlock()
	}
}

// StreamPingTree walks the neighborhood breadth-first from one TPD snapshot, pinging each
// level with bounded concurrency (see ping.proto). Level-1 fast path is a TODO.
func (s *PingServer) StreamPingTree(req *PingTreeRequest, stream PingService_StreamPingTreeServer) error {
	ctx := stream.Context()
	cfg := normalizePingTreeRequest(req)

	localPK := s.visor.LocalPK()
	localPKHex := localPK.String()

	// 1. Build adjacency from TPD's full transport entry set.
	entries, err := s.visor.FetchAllTransportEntries(ctx)
	if err != nil {
		return s.sendServerError(stream, "tpd_fetch_failed", err.Error())
	}
	adjacency := buildPingTreeAdjacency(entries)

	// 2. Set up sender goroutine + bounded event channel.
	eventCh := make(chan *PingTreeEvent, pingTreeEventChannelCapacity)
	sendErrCh := make(chan error, 1)
	go pingTreeSender(stream, eventCh, sendErrCh)

	// 3. BFS state.
	visited := map[string]bool{localPKHex: true}
	totals := &pingTreeTotals{}
	runStart := time.Now()
	terminationReason := "no_neighbors" // overwritten below as appropriate

	emit := func(payload isPingTreeEvent_Payload) {
		ev := &PingTreeEvent{
			TimestampNs: time.Now().UnixNano(),
			Payload:     payload,
		}
		// Only StatusUpdate may drop under pressure. The other events carry measurements.
		select {
		case eventCh <- ev:
		case <-ctx.Done():
		}
	}
	emitStatus := func(phase string, inFlight, pending int32, msg string) {
		ev := &PingTreeEvent{
			TimestampNs: time.Now().UnixNano(),
			Payload: &PingTreeEvent_StatusUpdate{
				StatusUpdate: &PingTreeStatusUpdate{
					Phase:    phase,
					InFlight: inFlight,
					Pending:  pending,
					Message:  msg,
				},
			},
		}
		// Non-blocking, since status text is not worth blocking on.
		select {
		case eventCh <- ev:
		default:
		}
	}

	// Level 1: direct neighbors of localPK in the adjacency.
	emitStatus("discovering_level_1", 0, 0, "")
	level1 := candidatesFromAdjacency(adjacency, localPKHex, localPKHex, 1, visited)
	for _, c := range level1 {
		totals.discovered.Add(1)
		emit(&PingTreeEvent_Discovered{
			Discovered: candidateToDiscovered(c),
		})
	}

	// Ping level 1.
	var level1Stats *levelStats
	if !cfg.DryRun {
		level1Stats = s.pingTreePingLevel(ctx, &cfg, 1, level1, totals, emit, emitStatus)
	} else {
		// Dry-run: mark every level-1 entry as "skipped" so the
		// totals still tally.
		level1Stats = &levelStats{}
		for _, c := range level1 {
			emit(&PingTreeEvent_PingResult{
				PingResult: &PingTreeResult{
					TpId:          c.tpID,
					TpType:        c.tpType,
					RemotePk:      c.remotePK,
					ParentPk:      c.parentPK,
					Level:         int32(c.level), //nolint:gosec // BFS level fits int32
					LatencySource: "skipped",
				},
			})
			totals.skippedCached.Add(1)
			level1Stats.skippedCached.Add(1)
		}
	}
	level1Done := levelDoneFor(level1, 1, level1Stats)
	emit(&PingTreeEvent_LevelDone{LevelDone: level1Done})

	// Check ctx between levels — client-disconnect tear-down.
	if ctx.Err() != nil {
		terminationReason = "context_cancel"
		goto FINALIZE
	}

	// Levels 2..N expand from the previous level's visors using the same snapshot.
	if cfg.MaxLevel == 0 || cfg.MaxLevel > 1 {
		parentsByLevel := map[int]map[string]bool{1: pksFromCandidates(level1)}
		for level := 2; ; level++ {
			if cfg.MaxLevel > 0 && level > cfg.MaxLevel {
				terminationReason = "max_level"
				break
			}
			if cfg.Hops > 0 && level > cfg.Hops {
				terminationReason = "hops_target"
				break
			}
			if ctx.Err() != nil {
				terminationReason = "context_cancel"
				break
			}

			parents := parentsByLevel[level-1]
			if len(parents) == 0 {
				terminationReason = "no_neighbors"
				break
			}

			emitStatus("discovering_level_"+itoa(level), 0, 0, "")
			var levelN []pingTreeCandidate
			for parentPK := range parents {
				for _, c := range candidatesFromAdjacency(adjacency, parentPK, parentPK, level, visited) {
					totals.discovered.Add(1)
					levelN = append(levelN, c)
					emit(&PingTreeEvent_Discovered{Discovered: candidateToDiscovered(c)})
				}
			}
			if len(levelN) == 0 {
				terminationReason = "no_neighbors"
				break
			}

			// --hops pings only the target level. Levels before it are discovered but not pinged.
			shouldPing := !cfg.DryRun && (cfg.Hops == 0 || cfg.Hops == level)
			var levelNStats *levelStats
			if shouldPing {
				levelNStats = s.pingTreePingLevel(ctx, &cfg, level, levelN, totals, emit, emitStatus)
			} else {
				levelNStats = &levelStats{}
				for _, c := range levelN {
					emit(&PingTreeEvent_PingResult{
						PingResult: &PingTreeResult{
							TpId:          c.tpID,
							TpType:        c.tpType,
							RemotePk:      c.remotePK,
							ParentPk:      c.parentPK,
							Level:         int32(c.level), //nolint:gosec // BFS level fits int32
							LatencySource: "skipped",
						},
					})
					totals.skippedCached.Add(1)
					levelNStats.skippedCached.Add(1)
				}
			}
			emit(&PingTreeEvent_LevelDone{LevelDone: levelDoneFor(levelN, level, levelNStats)})

			parentsByLevel[level] = pksFromCandidates(levelN)
			// Free the previous level's parent set; not needed again.
			delete(parentsByLevel, level-1)
		}
	} else {
		terminationReason = "max_level"
	}

FINALIZE:
	emit(&PingTreeEvent_RunDone{
		RunDone: &PingTreeRunDone{
			TotalDiscovered:    totals.discovered.Load(),
			TotalPinged:        totals.pinged.Load(),
			TotalSucceeded:     totals.succeeded.Load(),
			TotalFailed:        totals.failed.Load(),
			TotalSkippedCached: totals.skippedCached.Load(),
			WallTimeNs:         time.Since(runStart).Nanoseconds(),
			PeakInFlight:       totals.peakInFlight,
			TerminationReason:  terminationReason,
		},
	})

	close(eventCh)
	return <-sendErrCh
}

// pingTreeSender drains eventCh to stream.Send until it closes. A Send error ends the run.
func pingTreeSender(stream PingService_StreamPingTreeServer, eventCh <-chan *PingTreeEvent, errCh chan<- error) {
	for ev := range eventCh {
		if err := stream.Send(ev); err != nil {
			errCh <- err
			// Drain so the producer never blocks during teardown.
			for range eventCh {
			}
			return
		}
	}
	errCh <- nil
}

// sendServerError emits a ServerError event and closes the stream.
// Used for unrecoverable conditions detected before the BFS starts.
func (s *PingServer) sendServerError(stream PingService_StreamPingTreeServer, code, msg string) error {
	_ = stream.Send(&PingTreeEvent{ //nolint:errcheck // best-effort terminal event; we're closing anyway
		TimestampNs: time.Now().UnixNano(),
		Payload: &PingTreeEvent_ServerError{
			ServerError: &PingTreeServerError{Code: code, Message: msg},
		},
	})
	return nil
}

// pingTreePingLevel pings one level with bounded concurrency and waits for all. At level 1
// UseTransportLatency reuses a known transport RTT.
func (s *PingServer) pingTreePingLevel(
	ctx context.Context,
	cfg *pingTreeCfg,
	level int,
	candidates []pingTreeCandidate,
	totals *pingTreeTotals,
	emit func(isPingTreeEvent_Payload),
	emitStatus func(string, int32, int32, string),
) *levelStats {
	sem := make(chan struct{}, cfg.Concurrency)
	var wg sync.WaitGroup
	stats := &levelStats{}

	var pending atomic.Int32
	pending.Store(int32(len(candidates))) //nolint:gosec // candidate count is bounded by BFS frontier, fits int32
	emitStatus("pinging_level_"+itoa(level), 0, pending.Load(), "")

	for _, c := range candidates {
		if ctx.Err() != nil {
			break
		}

		// Only level 1 has local transports to the candidates.
		if level == 1 && cfg.UseTransportLatency {
			if result, hit := s.tryTransportLatencyFastPath(c); hit {
				emit(&PingTreeEvent_PingResult{PingResult: result})
				totals.skippedCached.Add(1)
				stats.skippedCached.Add(1)
				pending.Add(-1)
				emitStatus(
					"pinging_level_"+itoa(level),
					totals.currentInFlight.Load(),
					pending.Load(),
					"",
				)
				continue
			}
		}

		sem <- struct{}{}
		wg.Add(1)
		pending.Add(-1)
		totals.bumpInFlight(1)
		go func(cand pingTreeCandidate) {
			defer func() {
				<-sem
				totals.bumpInFlight(-1)
				// emitStatus must run before wg.Done, or it can send on the closed eventCh.
				emitStatus(
					"pinging_level_"+itoa(level),
					totals.currentInFlight.Load(),
					pending.Load(),
					"",
				)
				wg.Done()
			}()
			result := s.pingOneTransport(ctx, cfg, cand)
			emit(&PingTreeEvent_PingResult{PingResult: result})
			totals.pinged.Add(1)
			if result.Failed {
				totals.failed.Add(1)
				stats.failed.Add(1)
			} else {
				totals.succeeded.Add(1)
				stats.succeeded.Add(1)
			}
		}(c)
	}

	wg.Wait()
	return stats
}

// tryTransportLatencyFastPath returns a result from a local transport's smoothed RTT, or
// false so the caller pings live.
func (s *PingServer) tryTransportLatencyFastPath(cand pingTreeCandidate) (*PingTreeResult, bool) {
	var pk cipher.PubKey
	if err := pk.Set(cand.remotePK); err != nil {
		return nil, false
	}
	latencyMS := s.visor.GetTransportLatencyByRemotePK(pk)
	return transportLatencyResult(cand, latencyMS)
}

// transportLatencyResult builds the result from an RTT in ms, or false if unusable. It is
// split out for tests.
func transportLatencyResult(cand pingTreeCandidate, latencyMS float64) (*PingTreeResult, bool) {
	if latencyMS <= 0 {
		return nil, false
	}
	pingNs := int64(latencyMS * float64(time.Millisecond))
	return &PingTreeResult{
		TpId:          cand.tpID,
		TpType:        cand.tpType,
		RemotePk:      cand.remotePK,
		ParentPk:      cand.parentPK,
		Level:         int32(cand.level), //nolint:gosec // BFS level fits int32
		LatencySource: "transport_summary",
		PingAvgNs:     pingNs,
		PingP50Ns:     pingNs,
		PingP99Ns:     pingNs,
		SampleCount:   1,
	}, true
}

// pingOneTransport pings one transport and returns p50, p99 and jitter. Canceled=true marks
// a ctx cancel, not a failure.
func (s *PingServer) pingOneTransport(
	ctx context.Context,
	cfg *pingTreeCfg,
	cand pingTreeCandidate,
) *PingTreeResult {
	result := &PingTreeResult{
		TpId:          cand.tpID,
		TpType:        cand.tpType,
		RemotePk:      cand.remotePK,
		ParentPk:      cand.parentPK,
		Level:         int32(cand.level), //nolint:gosec // BFS level fits int32
		LatencySource: "live_ping",
	}

	var pk cipher.PubKey
	if err := pk.Set(cand.remotePK); err != nil {
		result.Failed = true
		result.SetupErr = "invalid remote pk: " + err.Error()
		return result
	}

	pingConf := PingConf{
		PK:       pk,
		Tries:    cfg.Tries,
		PcktSize: cfg.PacketSizeKb,
	}

	// Setup phase: route setup OR dmsg dial. Timeout per setup.
	setupCtx, setupCancel := context.WithTimeout(ctx, cfg.SetupTimeout)
	defer setupCancel()
	setupStart := time.Now()

	dialDone := make(chan error, 1)
	go func() {
		if cfg.DmsgOnly {
			dialDone <- s.visor.DialDmsgPing(pk)
		} else {
			dialDone <- s.visor.DialPing(pingConf)
		}
	}()

	select {
	case err := <-dialDone:
		result.SetupLatencyNs = time.Since(setupStart).Nanoseconds()
		if err != nil {
			result.Failed = true
			result.SetupErr = err.Error()
			if ctx.Err() != nil {
				result.Canceled = true
			}
			return result
		}
	case <-setupCtx.Done():
		result.SetupLatencyNs = time.Since(setupStart).Nanoseconds()
		result.Failed = true
		if ctx.Err() != nil {
			result.SetupErr = "context canceled during setup"
			result.Canceled = true
		} else {
			result.SetupErr = "setup timeout after " + cfg.SetupTimeout.String()
		}
		return result
	}

	// Ping phase: run cfg.Tries pings; aggregate stats.
	samples := make([]float64, 0, cfg.Tries)
	for i := 0; i < cfg.Tries; i++ {
		if ctx.Err() != nil {
			result.Canceled = true
			break
		}
		pingCtx, pingCancel := context.WithTimeout(ctx, cfg.PingTimeout)
		latencyCh := make(chan time.Duration, 1)
		errPingCh := make(chan error, 1)
		go func() {
			var (
				latency time.Duration
				err     error
			)
			if cfg.DmsgOnly {
				latency, err = s.visor.DmsgPingOnce(pingConf)
			} else {
				latency, err = s.visor.PingOnce(pingConf)
			}
			if err != nil {
				errPingCh <- err
				return
			}
			latencyCh <- latency
		}()
		select {
		case latency := <-latencyCh:
			samples = append(samples, float64(latency.Nanoseconds()))
		case err := <-errPingCh:
			if result.PingErr == "" {
				result.PingErr = err.Error()
			}
		case <-pingCtx.Done():
			if result.PingErr == "" {
				result.PingErr = "ping timeout after " + cfg.PingTimeout.String()
			}
		}
		pingCancel()
	}

	// Teardown errors are ignored since nothing can act on them.
	if cfg.DmsgOnly {
		_ = s.visor.StopDmsgPing(pk) //nolint:errcheck
	} else {
		_ = s.visor.StopPing(pk) //nolint:errcheck
	}

	result.SampleCount = int32(len(samples)) //nolint:gosec // sample count <= cfg.Tries (int32 input field)
	if len(samples) == 0 {
		result.Failed = true
		if result.PingErr == "" {
			result.PingErr = "no successful pings"
		}
		return result
	}
	result.PingAvgNs, result.PingP50Ns, result.PingP99Ns, result.JitterNs = aggregatePingSamples(samples)
	return result
}

// aggregatePingSamples returns avg, p50, p99 and population stddev in ns. All are zero with
// no samples, and stddev is zero below two.
func aggregatePingSamples(samples []float64) (avg, p50, p99, jitter int64) {
	if len(samples) == 0 {
		return 0, 0, 0, 0
	}
	sum := 0.0
	for _, s := range samples {
		sum += s
	}
	avgF := sum / float64(len(samples))
	avg = int64(avgF)

	// Percentiles use a sorted copy, which is cheap for so few tries.
	sorted := make([]float64, len(samples))
	copy(sorted, samples)
	slices.Sort(sorted)
	p50 = int64(sorted[len(sorted)/2])
	// p99 over a tiny sample is effectively max; that's the right
	// behavior — synth's directive cares about tail latency.
	p99idx := (len(sorted) * 99) / 100
	if p99idx >= len(sorted) {
		p99idx = len(sorted) - 1
	}
	p99 = int64(sorted[p99idx])

	if len(samples) < 2 {
		return avg, p50, p99, 0
	}
	var sq float64
	for _, s := range samples {
		d := s - avgF
		sq += d * d
	}
	jitter = int64(math.Sqrt(sq / float64(len(samples))))
	return avg, p50, p99, jitter
}

// pingTreeAdjacencyEntry is a neighbor in the PK map. Each transport makes two edges, one
// per direction.
type pingTreeAdjacencyEntry struct {
	tpID     string
	tpType   string
	remotePK string
}

func buildPingTreeAdjacency(entries []*transport.Entry) map[string][]pingTreeAdjacencyEntry {
	adj := make(map[string][]pingTreeAdjacencyEntry, len(entries)/2)
	for _, e := range entries {
		if e == nil {
			continue
		}
		a, b := e.Edges[0].String(), e.Edges[1].String()
		adj[a] = append(adj[a], pingTreeAdjacencyEntry{
			tpID:     e.ID.String(),
			tpType:   string(e.Type),
			remotePK: b,
		})
		if a != b {
			adj[b] = append(adj[b], pingTreeAdjacencyEntry{
				tpID:     e.ID.String(),
				tpType:   string(e.Type),
				remotePK: a,
			})
		}
	}
	return adj
}

// candidatesFromAdjacency returns a parent's next-level candidates and marks them visited,
// so siblings do not repeat them.
func candidatesFromAdjacency(
	adj map[string][]pingTreeAdjacencyEntry,
	pivotPK, parentPK string,
	level int,
	visited map[string]bool,
) []pingTreeCandidate {
	neighbors := adj[pivotPK]
	out := make([]pingTreeCandidate, 0, len(neighbors))
	for _, n := range neighbors {
		if visited[n.remotePK] {
			continue
		}
		visited[n.remotePK] = true
		out = append(out, pingTreeCandidate{
			tpID:     n.tpID,
			tpType:   n.tpType,
			remotePK: n.remotePK,
			parentPK: parentPK,
			level:    level,
		})
	}
	return out
}

func candidateToDiscovered(c pingTreeCandidate) *PingTreeDiscovered {
	return &PingTreeDiscovered{
		TpId:     c.tpID,
		TpType:   c.tpType,
		RemotePk: c.remotePK,
		ParentPk: c.parentPK,
		Level:    int32(c.level), //nolint:gosec // BFS level fits int32
	}
}

func pksFromCandidates(cs []pingTreeCandidate) map[string]bool {
	out := make(map[string]bool, len(cs))
	for _, c := range cs {
		out[c.remotePK] = true
	}
	return out
}

func levelDoneFor(candidates []pingTreeCandidate, level int, stats *levelStats) *PingTreeLevelDone {
	ev := &PingTreeLevelDone{
		Level:     int32(level),           //nolint:gosec // BFS level int fits int32
		Attempted: int32(len(candidates)), //nolint:gosec // candidate count fits int32
	}
	if stats != nil {
		ev.Succeeded = stats.succeeded.Load()
		ev.Failed = stats.failed.Load()
		ev.SkippedCached = stats.skippedCached.Load()
	}
	return ev
}

// itoa is a 1-allocation int-to-string used in StatusUpdate phase
// strings. Avoids pulling strconv just for this.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
