// Package visor pkg/visor/api_state_diag.go c3-vis-core
//
// The `diag` section of `visor state`: the in-process plumbing — router
// intake, transport read queue and per-transport handlers/pong health, VStream
// muxes, dmsg session ping health and relay state, Go runtime — that until now
// could only be inferred from logs. Every value is a cheap read of live
// counters; the section is built for the default snapshot.
package visor

import (
	"cmp"
	"runtime"
	"runtime/metrics"
	"slices"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// DiagSnapshot builds the diag section. Every part is best-effort on a
// partially initialized visor: a missing subsystem leaves its field nil.
func (v *Visor) DiagSnapshot() *visorapi.DiagSnapshot {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	d := &visorapi.DiagSnapshot{Runtime: visorapi.DiagRuntime{
		Goroutines:  runtime.NumGoroutine(),
		HeapAllocMB: float64(m.HeapAlloc) / (1 << 20),
		SysMB:       float64(m.Sys) / (1 << 20),
		NumGC:       m.NumGC,
		GoVersion:   runtime.Version(),
	}}
	live := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	metrics.Read(live)
	if live[0].Value.Kind() == metrics.KindUint64 {
		d.Runtime.HeapLiveMB = float64(live[0].Value.Uint64()) / (1 << 20)
	}
	d.Runtime.Pressure = v.pressure.diag()

	if n, last := logging.PanicStats(); n > 0 {
		d.Panics = &visorapi.DiagPanics{Count: n, Last: last}
	}

	if v.tpM != nil {
		depth, capacity := v.tpM.ReadQueue()
		d.TransportReadQueue = &visorapi.DiagQueue{Depth: depth, Capacity: capacity}
		d.TransportEvents = v.tpM.Events()
		d.TransportLastClose = v.tpM.LastCloses()
		d.DialStats, d.DialFailures = v.tpM.DialStats()
		now := time.Now()
		v.tpM.WalkTransports(func(mt *transport.ManagedTransport) bool {
			if mt.Closed() {
				return true
			}
			ago := -1.0
			if at := mt.LastRecvAt(); !at.IsZero() {
				ago = now.Sub(at).Seconds()
			}
			d.Transports = append(d.Transports, visorapi.DiagTransport{
				ID:              mt.Entry.ID,
				Remote:          mt.Remote(),
				Type:            string(mt.Type()),
				MissedPongs:     mt.MissedPongs(),
				PongSeen:        mt.PongSeen(),
				LastRecvAgoS:    ago,
				MalformedFrames: mt.MalformedFrames(),
				Handlers:        mt.Handlers(),
			})
			return true
		})
		slices.SortFunc(d.Transports, func(a, b visorapi.DiagTransport) int {
			return cmp.Compare(a.ID.String(), b.ID.String())
		})
	}

	if rs, ok := v.router.(interface {
		RouteSourceStats() router.RouteSourceStats
	}); ok {
		stats := rs.RouteSourceStats()
		d.RouteSource = &stats
	}

	if is, ok := v.router.(interface{ IntakeStats() router.IntakeStats }); ok {
		stats := is.IntakeStats()
		d.Intake = &stats
	}

	if ss, ok := v.router.(interface {
		SetupPathStats() router.SetupPathStats
	}); ok {
		stats := ss.SetupPathStats()
		d.RouteSetup = &stats
	}

	if v.router != nil {
		d.MuxEvents = v.router.MuxEvents()
	}

	for _, mux := range []struct {
		name string
		m    *transport.VStreamMux
	}{
		{"skynet_forward", v.skynetFwdMux},
		{"app_direct", v.appDirectMux},
		{"visor_rpc", v.transportRPCMux},
	} {
		if mux.m == nil {
			continue
		}
		d.VStream = append(d.VStream, visorapi.DiagVStreamMux{
			Name:            mux.name,
			VStreamMuxStats: mux.m.Stats(),
			StreamList:      mux.m.StreamInfo(""),
		})
	}

	if v.dmsgC != nil {
		dd := &visorapi.DiagDmsg{Unpublished: v.dmsgC.Unpublished()}
		for _, s := range v.dmsgC.AllSessions() {
			dd.Sessions = append(dd.Sessions, visorapi.DiagDmsgSession{
				PK:        s.RemotePK(),
				Carrier:   s.Carrier(),
				Protocol:  s.Protocol(),
				Streams:   s.NumStreams(),
				LatencyMS: float64(s.LastPing()) / 1e6,
				PingFails: s.PingFails(),
			})
		}
		slices.SortFunc(dd.Sessions, func(a, b visorapi.DiagDmsgSession) int {
			return cmp.Compare(a.PK.String(), b.PK.String())
		})
		dd.RelayNominees = sortedPKs(v.dmsgC.RelayPeers())
		for pk, n := range v.dmsgC.RelaySessionStreams() {
			dd.RelayingFor = append(dd.RelayingFor, visorapi.DiagRelayClient{PK: pk, Streams: n})
		}
		slices.SortFunc(dd.RelayingFor, func(a, b visorapi.DiagRelayClient) int {
			return cmp.Compare(a.PK.String(), b.PK.String())
		})
		dd.RelayBackoff = relayTimers(v.dmsgC.RelayBackoffs())
		dd.RelayDialSkip = relayTimers(v.dmsgC.RelayDialSkips())
		dd.OverSkynet = v.dmsgSkynet.snapshot()
		d.Dmsg = dd
	}
	d.Reach = v.reachCardStats()
	d.SUDPH = v.sudphControlDiag()
	d.Autoconnect = v.autoconnectDiag()
	return d
}

// sudphControlDiag reports the sudph control sessions, or nil when the address
// resolver client keeps no such counts or none was ever opened.
func (v *Visor) sudphControlDiag() *visorapi.DiagSUDPHControl {
	r, ok := v.arClient.(addrresolver.SUDPHControlReporter)
	if !ok {
		return nil
	}
	s := r.SUDPHControlStats()
	if s.Sessions == 0 && s.ConnectFailures == 0 {
		return nil
	}
	return &visorapi.DiagSUDPHControl{
		Sessions:           s.Sessions,
		ConnectFailures:    s.ConnectFailures,
		Ends:               s.Ends,
		LastEnd:            s.LastEnd,
		LastEndAt:          s.LastEndAt,
		LastSessionSecs:    s.LastSessionAge.Seconds(),
		CurrentSessionSecs: s.CurrentSessionAge.Seconds(),
	}
}

func relayTimers(m map[cipher.PubKey]time.Time) []visorapi.DiagRelayTimer {
	if len(m) == 0 {
		return nil
	}
	now := time.Now()
	out := make([]visorapi.DiagRelayTimer, 0, len(m))
	for pk, until := range m {
		out = append(out, visorapi.DiagRelayTimer{PK: pk, RemainingS: until.Sub(now).Seconds()})
	}
	slices.SortFunc(out, func(a, b visorapi.DiagRelayTimer) int {
		return cmp.Compare(a.PK.String(), b.PK.String())
	})
	return out
}
