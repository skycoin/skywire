// Package visor pkg/visor/embedded_proxystatus.go c3-vis-core
// visorStatusProvider implements proxystatus.Provider for the status hosts of the resolving
// proxies. It is read only, with no route control yet.
package visor

import (
	"cmp"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsgweb"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/proxystatus"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skynetweb"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// statusLogLookback bounds how far back the status page's log tail reaches.
const statusLogLookback = 30 * time.Minute

// statusEventsCap bounds the recent event lines a surface carries.
const statusEventsCap = 200

// statusMaxLogLines mirrors the renderer's maxLogLines cap so the snapshot never
// carries more log lines than the page would render.
const statusMaxLogLines = 200

// tailRecordLines formats the most recent up-to-cap Records into log lines
// (oldest first), matching the visor's live log format.
func tailRecordLines(recs []logging.Record, limit int) []string {
	if len(recs) > limit {
		recs = recs[len(recs)-limit:]
	}
	out := make([]string, 0, len(recs))
	for _, r := range recs {
		out = append(out, r.Format())
	}
	return out
}

// surfaceApp maps a status surface to the app or logger whose logs and route group it shows.
func surfaceApp(s proxystatus.Surface) string {
	switch s {
	case proxystatus.SurfaceDmsg:
		return skyenvDmsgWebApp
	case proxystatus.SurfaceSkynet:
		return skyenvSkynetWebApp
	case proxystatus.SurfaceSkysocks:
		return skyenv.SkysocksClientName
	default:
		return ""
	}
}

// visorStatusProvider adapts *Visor to proxystatus.Provider.
type visorStatusProvider struct{ v *Visor }

// proxyStatusProvider returns the provider injected into the resolving proxies'
// runtime configs. Returns nil-typed provider only when the visor is nil.
func (v *Visor) proxyStatusProvider() proxystatus.Provider { return &visorStatusProvider{v: v} }

// StatusSnapshot builds a surface's snapshot. A missing piece gives an empty section with a
// note, never a failed page.
func (p *visorStatusProvider) StatusSnapshot(surface proxystatus.Surface) (proxystatus.Snapshot, error) {
	if surface == proxystatus.SurfaceSkywire {
		return p.skywireSnapshot(), nil
	}
	app := surfaceApp(surface)
	if app == "" {
		return proxystatus.Snapshot{Surface: surface}, fmt.Errorf("unknown surface %q", surface)
	}
	snap := proxystatus.Snapshot{Surface: surface, App: app}

	if p.v.procM != nil {
		proc, ok := p.v.procM.ProcByName(app)
		snap.Running = ok && proc != nil
	}

	// Events are route and transport lifecycle lines and logs are app output, both from the
	// per-app ring.
	ringEvents, ringLogs := p.v.RecentAppEvents(app, logging.DebugLevel)
	if len(ringEvents) > 0 {
		snap.Events = tailRecordLines(ringEvents, statusEventsCap)
	}

	// Prefer the ring's logs, else the bbolt store. The procM guard stops LogsSince panicking on
	// a half-initialized visor.
	if len(ringLogs) > 0 {
		snap.Logs = tailRecordLines(ringLogs, statusMaxLogLines)
	} else if p.v.procM != nil {
		if logs, err := p.v.LogsSince(time.Now().Add(-statusLogLookback), app); err == nil {
			snap.Logs = logs
		} else {
			snap.Note = appendNote(snap.Note, "logs unavailable: "+err.Error())
		}
	}

	// The resolving proxies own no mux legs, so fill their layer sections instead.
	switch surface {
	case proxystatus.SurfaceDmsg:
		p.fillLayerBounded(&snap, "dmsg layer", p.fillDmsgLayer)
		snap.Requests = p.v.requestLog.Recent("dmsg")
	case proxystatus.SurfaceSkynet:
		p.fillLayerBounded(&snap, "skynet layer", p.fillSkynetLayer)
		snap.Requests = p.v.requestLog.Recent("skynet")
	case proxystatus.SurfaceSkysocks:
		// The skysocks tunnel's state is Legs/Streams/RangeSplit — no layer section.
	}

	// Each route group is one --tunnels stream. Model all of them, and copy the first one's legs
	// to snap.Legs for back-compat.
	var self cipher.PubKey
	if p.v.conf != nil && p.v.conf.Common != nil {
		self = p.v.conf.PK
		snap.SelfPK = self.String()
	}
	if infos, err := p.v.RouteGroupMuxInfo(app); err == nil {
		for ti, info := range infos {
			snap.Tunnels = append(snap.Tunnels, p.tunnelFrom(ti, info, self))
		}
		// Every active snapshot of a session carries its shape target, so take the first.
		for _, info := range infos {
			if info.ShapeSource != "" {
				snap.ShapeSource, snap.ShapeTunnels = info.ShapeSource, info.ShapeTunnels
				break
			}
		}
		for _, info := range infos {
			if info.DisjointRoutes > snap.DisjointRoutes {
				snap.DisjointRoutes = info.DisjointRoutes
			}
		}
		if len(snap.Tunnels) > 0 {
			snap.MuxEnabled = snap.Tunnels[0].MuxEnabled
			snap.Legs = snap.Tunnels[0].Legs
		}
		// Shortcut dials build no route group, so model each direct stream as a one-leg tunnel.
		if len(snap.Tunnels) == 0 {
			if direct, derr := p.v.AppDirectStreams(app); derr == nil {
				for di, s := range direct {
					snap.Tunnels = append(snap.Tunnels, p.directTunnel(di, s, self))
				}
				if len(snap.Tunnels) > 0 {
					snap.Legs = snap.Tunnels[0].Legs
					snap.Note = appendNote(snap.Note, "direct (0-hop) session: no route group is built for a shortcut-eligible dial")
				}
			}
		}
	} else {
		snap.Note = appendNote(snap.Note, "mux info unavailable: "+err.Error())
	}

	// Surface events are not collected here yet, so that section stays empty.
	return snap, nil
}

// resolverListenAddr renders a SOCKS5 listener as bound, "" when port is 0. It lives in
// visorconfig so conflict checks match.
func resolverListenAddr(addr string, port uint) string {
	return visorconfig.ResolverListenAddr(addr, port)
}

// chainTargetState labels what the visor knows is behind addr, or "". It does not dial,
// which would be slow and meaningless under js.
func (p *visorStatusProvider) chainTargetState(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return ""
	}
	if rt := p.v.embeddedSkynetWeb; rt != nil {
		if _, p2, e := net.SplitHostPort(rt.ListenAddr()); e == nil && p2 == port {
			return "skynet_web resolving proxy · " + runLabel(rt.Running())
		}
	}
	if rt := p.v.embeddedDmsgWeb; rt != nil {
		if _, p2, e := net.SplitHostPort(rt.ListenAddr()); e == nil && p2 == port {
			return "dmsg_web resolving proxy · " + runLabel(rt.Running())
		}
	}
	// skysocks-client binds SkysocksClientAddr, so its port alone
	// identifies it; the client is a managed app, so procM knows its liveness.
	if _, p2, e := net.SplitHostPort(skyenv.SkysocksClientAddr); e == nil && p2 == port {
		running := false
		if p.v.procM != nil {
			proc, ok := p.v.procM.ProcByName(skyenv.SkysocksClientName)
			running = ok && proc != nil
		}
		return "skysocks-client · " + runLabel(running)
	}
	return ""
}

// listForwardedPortsSafe is ListForwardedPorts, returning none before the registry exists.
func (v *Visor) listForwardedPortsSafe() ([]visorapi.ForwardedPort, error) {
	if v.forwardedPorts == nil {
		return nil, nil
	}
	return v.ListForwardedPorts()
}

func runLabel(running bool) string {
	if running {
		return "running"
	}
	return "stopped"
}

// layerFromStats converts a resolving proxy's Stats into proxystatus.Layer.
func layerFromStats(listen, suffix, upstream string, started time.Time, uptimeSec int64,
	total, ok, failed uint64, active int64, lastReq *time.Time, lastErr string) *proxystatus.Layer {
	l := &proxystatus.Layer{
		Listen:        listen,
		Suffix:        suffix,
		Upstream:      upstream,
		UptimeSec:     uptimeSec,
		Requests:      total,
		Successful:    ok,
		Failed:        failed,
		Active:        active,
		LastRequestAt: lastReq,
		LastError:     lastErr,
	}
	if !started.IsZero() {
		t := started
		l.StartedAt = &t
	}
	return l
}

// aliasList renders a resolver's name→PK map as a stable, name-sorted list of
// full (never truncated) keys.
func aliasList(m map[string]cipher.PubKey) []proxystatus.Alias {
	if len(m) == 0 {
		return nil
	}
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	slices.Sort(names)
	out := make([]proxystatus.Alias, 0, len(names))
	for _, name := range names {
		out = append(out, proxystatus.Alias{Name: name, PK: m[name].String()})
	}
	return out
}

// statusFillBudget bounds each layer collector, since a blocked one would hang the page that
// is served through the proxy.
const statusFillBudget = 3 * time.Second

// fillLayerBounded fills a scratch snapshot under statusFillBudget, so an abandoned
// goroutine is harmless. A timeout is noted by name.
func (p *visorStatusProvider) fillLayerBounded(snap *proxystatus.Snapshot, name string, fill func(*proxystatus.Snapshot)) {
	scratch := &proxystatus.Snapshot{Surface: snap.Surface, App: snap.App, Running: snap.Running}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fill(scratch)
	}()
	select {
	case <-done:
		snap.Running = scratch.Running
		snap.Layer = scratch.Layer
		snap.Names = scratch.Names
		snap.Sessions = scratch.Sessions
		snap.Forwards = scratch.Forwards
		snap.Conns = scratch.Conns
		if scratch.Note != "" {
			snap.Note = appendNote(snap.Note, scratch.Note)
		}
	case <-time.After(statusFillBudget):
		snap.Note = appendNote(snap.Note, name+" collection timed out after "+statusFillBudget.String()+" — section omitted")
	}
}

// fillDmsgLayer fills the dmsg proxy's summary, server sessions and name resolution state.
func (p *visorStatusProvider) fillDmsgLayer(snap *proxystatus.Snapshot) {
	rt := p.v.embeddedDmsgWeb
	if rt != nil {
		snap.Running = rt.Running()
		st := rt.Stats()
		upstream := rt.Upstream()
		snap.Layer = layerFromStats(rt.ListenAddr(), rt.Suffix(), upstream,
			st.StartedAt, st.UptimeSec, st.TotalRequests, st.Successful, st.Failed,
			st.Active, st.LastRequestAt, st.LastError)
		snap.Layer.UpstreamState = p.chainTargetState(upstream)
		snap.Names = &proxystatus.Names{
			Kind:    "dmsg discovery (public key destinations) + configured aliases",
			Suffix:  rt.Suffix(),
			Aliases: aliasList(rt.Aliases()),
		}
	} else {
		// The runtime is not constructed (resolver disabled): still render a layer
		// section so the page says "stopped" rather than showing nothing at all.
		snap.Layer = &proxystatus.Layer{Suffix: dmsgweb.DefaultDomainSuffix}
		snap.Note = appendNote(snap.Note, "dmsg resolving proxy is not enabled on this visor")
	}

	// dmsg sessions are the dmsg layer's real transport state: without one, no
	// .dmsg name can resolve. Read from the visor's dmsg client directly.
	snap.Sessions = p.dmsgSessions()
}

// dmsgSessions lists the visor's dmsg client sessions, with how each reaches
// its server.
func (p *visorStatusProvider) dmsgSessions() []proxystatus.DmsgSession {
	if p.v.dmsgC == nil {
		return nil
	}
	var out []proxystatus.DmsgSession
	for _, ses := range p.v.dmsgC.AllSessions() {
		s := proxystatus.DmsgSession{
			ServerPK: ses.RemotePK().String(),
			Protocol: ses.Protocol(),
			Streams:  ses.NumStreams(),
		}
		if a := ses.RemoteTCPAddr(); a != nil {
			s.Addr = a.String()
		}
		if d := ses.LastPing(); d > 0 {
			s.PingMS = float64(d) / float64(time.Millisecond)
		}
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b proxystatus.DmsgSession) int {
		return cmp.Compare(a.ServerPK, b.ServerPK)
	})
	return out
}

// fillSkynetLayer fills the skynet proxy's summary, chain, forwarded ports and open
// forwarded conns.
func (p *visorStatusProvider) fillSkynetLayer(snap *proxystatus.Snapshot) {
	rt := p.v.embeddedSkynetWeb
	if rt != nil {
		snap.Running = rt.Running()
		st := rt.Stats()
		upstream := rt.Upstream()
		snap.Layer = layerFromStats(rt.ListenAddr(), rt.Suffix(), upstream,
			st.StartedAt, st.UptimeSec, st.TotalRequests, st.Successful, st.Failed,
			st.Active, st.LastRequestAt, st.LastError)
		snap.Layer.UpstreamState = p.chainTargetState(upstream)
		snap.Names = &proxystatus.Names{
			Kind:    "skynet route plane (public key destinations) + configured aliases",
			Suffix:  rt.Suffix(),
			Aliases: aliasList(rt.Aliases()),
		}
	} else {
		snap.Layer = &proxystatus.Layer{Suffix: skynetweb.DefaultDomainSuffix}
		snap.Note = appendNote(snap.Note, "skynet resolving proxy is not enabled on this visor")
	}

	// Forwarded ports: what this visor exposes to the mesh over skynet. Only the
	// skynet-plane entries belong on the skynet page.
	if fps, err := p.v.listForwardedPortsSafe(); err == nil {
		for _, f := range fps {
			if !f.Skynet {
				continue
			}
			snap.Forwards = append(snap.Forwards, proxystatus.Forward{
				Port:      f.Port,
				LocalPort: f.LocalPort,
				Label:     f.Label,
				Skynet:    f.Skynet,
				DMSG:      f.DMSG,
				UDP:       f.UDP,
			})
		}
		slices.SortFunc(snap.Forwards, func(a, b proxystatus.Forward) int {
			return cmp.Compare(a.Port, b.Port)
		})
	} else {
		snap.Note = appendNote(snap.Note, "forwarded ports unavailable: "+err.Error())
	}

	// Active raw forwarded conns through the skynet plane, with their metered
	// port pairs — the conn-level view standing in for route-group legs.
	if conns, err := p.v.ListRawTCP(); err == nil {
		for id, c := range conns {
			if c == nil || !strings.EqualFold(c.Network, "skynet") {
				continue
			}
			snap.Conns = append(snap.Conns, proxystatus.Conn{
				ID:         id.String(),
				Network:    c.Network,
				LocalPort:  c.LocalPort,
				RemotePort: c.RemotePort,
				LocalOnly:  c.LocalOnly,
			})
		}
		slices.SortFunc(snap.Conns, func(a, b proxystatus.Conn) int {
			return cmp.Compare(a.ID, b.ID)
		})
	}
}

func appendNote(existing, add string) string {
	if existing == "" {
		return add
	}
	return existing + " · " + add
}

// proxyLegFrom converts MuxLegInfo to proxystatus.Leg. A nil throughput leaves hop
// ThroughputBps at 0.
func proxyLegFrom(leg visorapi.MuxLegInfo, throughput func(string) float64) proxystatus.Leg {
	return proxystatus.Leg{
		Index:          leg.Index,
		TransportID:    leg.TransportID,
		TpType:         leg.TpType,
		RemotePK:       leg.RemotePK,
		LatencyMS:      leg.LatencyMS,
		Source:         leg.Source,
		RouteLatencyMS: leg.RouteLatencyMS,
		Direct:         leg.Direct,
		SentBytes:      leg.SentBytes,
		RecvBytes:      leg.RecvBytes,
		DupBytes:       leg.DupBytes,
		RepairBytes:    leg.RepairBytes,
		Retransmits:    leg.Retransmits,
		GoodputBps:     leg.GoodputBps,
		GoodputUpBps:   leg.GoodputUpBps,
		GoodputDownBps: leg.GoodputDownBps,
		Alive:          leg.Alive,
		Standby:        leg.Standby,
		Hops:           proxyHopsFrom(leg.Hops, throughput),
	}
}

// proxyHopsFrom converts MuxHopInfo to proxystatus.Hop, with full PKs and observed peak
// goodput.
func proxyHopsFrom(hops []visorapi.MuxHopInfo, throughput func(string) float64) []proxystatus.Hop {
	if len(hops) == 0 {
		return nil
	}
	out := make([]proxystatus.Hop, len(hops))
	for i, h := range hops {
		out[i] = proxystatus.Hop{
			TpID:      h.TpID,
			From:      h.From,
			To:        h.To,
			TpType:    h.TpType,
			LatencyMS: h.LatencyMS,
		}
		if throughput != nil {
			out[i].ThroughputBps = throughput(h.TpID)
		}
	}
	return out
}

// hopThroughputBps returns a transport's observed peak goodput from the local manager only,
// to avoid TPD calls. 0 means unknown.
func (p *visorStatusProvider) hopThroughputBps(tpID string) float64 {
	if p.v == nil || p.v.tpM == nil || tpID == "" {
		return 0
	}
	id, err := uuid.Parse(tpID)
	if err != nil {
		return 0
	}
	tp, err := p.v.tpM.GetTransportByID(id)
	if err != nil || tp == nil {
		return 0
	}
	return tp.GetThroughputBps()
}

// directTpDetail returns a direct stream's transport type and RTT, zero if the id no longer
// resolves.
func (p *visorStatusProvider) directTpDetail(tpID uuid.UUID) (string, float64) {
	if p.v == nil || p.v.tpM == nil {
		return "", 0
	}
	tp, err := p.v.tpM.GetTransportByID(tpID)
	if err != nil || tp == nil {
		return "", 0
	}
	return string(tp.Type()), tp.GetLatency()
}
