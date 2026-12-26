// Package visor pkg/visor/embedded_proxystatus_skywire.go c3-vis-core
// The skywire status surface draws every app and subsystem that holds a route group or
// direct stream.
package visor

import (
	"fmt"
	"net"
	"sort"
	"strings"
	"time"

	"github.com/0magnet/bottle/vnet"
	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/proxyroute"
	"github.com/skycoin/skywire/pkg/proxystatus"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// statusTransport is what the route tree shows of one transport.
type statusTransport struct {
	Type          string
	LatencyMS     float64
	ThroughputBps float64
}

// tunnelFrom converts one route group into a status Tunnel.
func (p *visorStatusProvider) tunnelFrom(index int, info visorapi.MuxRouteGroupInfo, self cipher.PubKey) proxystatus.Tunnel {
	return statusTunnelOf(index, info, self, p.hopThroughputBps)
}

// statusTunnelOf converts one route group into a status Tunnel. throughput
// gives a hop transport's peak goodput, and may be nil.
func statusTunnelOf(index int, info visorapi.MuxRouteGroupInfo, self cipher.PubKey, throughput func(string) float64) proxystatus.Tunnel {
	// The exit is the descriptor end that is not this visor, so do not hardcode DstPK. Our port
	// is the one the app knows.
	exit, localPort, remotePort := info.FarEndPK, info.Desc.DstPort, info.Desc.SrcPort
	if exit == info.Desc.DstPK {
		localPort, remotePort = info.Desc.SrcPort, info.Desc.DstPort
	}
	if exit.Null() {
		exit, localPort, remotePort = info.Desc.DstPK, info.Desc.SrcPort, info.Desc.DstPort
		if exit == self {
			exit, localPort, remotePort = info.Desc.SrcPK, info.Desc.DstPort, info.Desc.SrcPort
		}
	}
	t := proxystatus.Tunnel{
		Index:      index,
		ExitPK:     exit.String(),
		MuxEnabled: info.MuxEnabled,
		// "active" / "standby", as the dialing app labeled it. Empty
		// unless this visor is the one holding the tunnels.
		Role:       info.TunnelRole,
		LegReserve: info.LegReserve,
		AuditionMS: info.AgeMS,
		LocalPort:  uint16(localPort),
		RemotePort: uint16(remotePort),
	}
	for _, leg := range info.Legs {
		t.Legs = append(t.Legs, proxyLegFrom(leg, throughput))
	}
	return t
}

// directTunnel models one direct (0-hop) stream as a one-leg tunnel.
func (p *visorStatusProvider) directTunnel(index int, s transport.VStreamInfo, self cipher.PubKey) proxystatus.Tunnel {
	return statusDirectTunnelOf(index, s, self, p.statusTransportOf)
}

// statusTransportOf is what this visor's transport manager knows of tpID.
func (p *visorStatusProvider) statusTransportOf(tpID uuid.UUID) statusTransport {
	tpType, rtt := p.directTpDetail(tpID)
	return statusTransport{Type: tpType, LatencyMS: rtt, ThroughputBps: p.hopThroughputBps(tpID.String())}
}

// statusDirectTunnelOf models a direct stream as a one-leg tunnel, since it has no route
// group.
func statusDirectTunnelOf(index int, s transport.VStreamInfo, self cipher.PubKey, lookup func(uuid.UUID) statusTransport) proxystatus.Tunnel {
	tp := lookup(s.TpID)
	return proxystatus.Tunnel{
		Index:  index,
		ExitPK: s.RemotePK.String(),
		Legs: []proxystatus.Leg{{
			Index:       index,
			TransportID: s.TpID.String(),
			TpType:      tp.Type,
			RemotePK:    s.RemotePK.String(),
			LatencyMS:   tp.LatencyMS,
			// Describe the direct path as one hop so the type, transport id and RTT render.
			Hops: []proxystatus.Hop{{
				From:          self.String(),
				To:            s.RemotePK.String(),
				TpID:          s.TpID.String(),
				TpType:        tp.Type,
				LatencyMS:     tp.LatencyMS,
				ThroughputBps: tp.ThroughputBps,
			}},
			Direct: true,
			// The tree renderer skips legs that are not alive, and a stream in StreamInfo is alive.
			Alive:     true,
			SentBytes: s.SentBytes,
			RecvBytes: s.RecvBytes,
		}},
	}
}

// statusRouteUsers is the input for route user trees, shared by the status page and the
// hypervisor routing tab.
type statusRouteUsers struct {
	self   cipher.PubKey
	groups []visorapi.MuxRouteGroupInfo
	direct []transport.VStreamInfo
	// appPorts names the launcher app listening on each port.
	appPorts   map[uint16]string
	running    func(app string) bool
	throughput func(tpID string) float64
	transport  func(tpID uuid.UUID) statusTransport
	// dmsgPeers are the far ends of each app's dmsg connections, for the
	// apps in dmsgApps, in that order.
	dmsgApps  []string
	dmsgPeers map[string][]string
}

// consumers groups route groups and streams by app, dialed before accepted. An accepted
// group is named after the app on its port.
func (s statusRouteUsers) consumers() []proxystatus.Consumer {
	byName := map[string]*proxystatus.Consumer{}
	consumer := func(name string, inbound bool) *proxystatus.Consumer {
		c, ok := byName[name]
		if !ok {
			c = &proxystatus.Consumer{Name: name, Inbound: inbound}
			byName[name] = c
		}
		return c
	}
	for _, info := range s.groups {
		t := statusTunnelOf(0, info, s.self, s.throughput)
		name, inbound := info.AppName, false
		if name == "" {
			name, inbound = statusInboundName(s.appPorts, t.LocalPort), true
		}
		c := consumer(name, inbound)
		t.Index = len(c.Tunnels)
		c.Tunnels = append(c.Tunnels, t)
	}
	for _, d := range s.direct {
		name := d.AppName
		if name == "" {
			// The visor's own streams (skymail, dmsg over skynet) carry no app name.
			name = "visor"
		}
		c := consumer(name, false)
		c.Tunnels = append(c.Tunnels, statusDirectTunnelOf(len(c.Tunnels), d, s.self, s.transport))
	}
	// An app's connections over dmsg, such as a skynet forward that fell back
	// to dmsg, hold no route group, so they are listed by peer.
	for _, app := range s.dmsgApps {
		for _, pk := range s.dmsgPeers[app] {
			c := consumer(app, false)
			c.DmsgPeers = append(c.DmsgPeers, pk)
		}
	}
	out := make([]proxystatus.Consumer, 0, len(byName))
	for _, c := range byName {
		if !c.Inbound && s.running != nil {
			c.Running = s.running(c.Name)
		}
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Inbound != b.Inbound {
			return !a.Inbound
		}
		return a.Name < b.Name
	})
	return out
}

// statusInboundName names an accepted route group after the launcher app
// that listens on its local port, or by the port alone.
func statusInboundName(appPorts map[uint16]string, port uint16) string {
	if name := appPorts[port]; name != "" {
		return name + " (inbound)"
	}
	return fmt.Sprintf("inbound :%d", port)
}

// skywireSnapshot groups every route group and direct stream on the visor by
// the app that dialed it.
func (p *visorStatusProvider) skywireSnapshot() proxystatus.Snapshot {
	snap := proxystatus.Snapshot{Surface: proxystatus.SurfaceSkywire, App: "visor", Running: true}
	snap.DomainRoutes = p.domainRoutes()
	src := statusRouteUsers{
		appPorts:   map[uint16]string{},
		throughput: p.hopThroughputBps,
		transport:  p.statusTransportOf,
	}
	if p.v.conf != nil && p.v.conf.Common != nil {
		src.self = p.v.conf.PK
		snap.SelfPK = src.self.String()
	}
	if p.v.conf != nil && p.v.conf.Launcher != nil {
		for _, app := range p.v.conf.Launcher.Apps {
			if _, ok := src.appPorts[uint16(app.Port)]; !ok {
				src.appPorts[uint16(app.Port)] = app.Name
			}
		}
	}
	if p.v.procM != nil {
		src.running = func(app string) bool {
			proc, ok := p.v.procM.ProcByName(app)
			return ok && proc != nil
		}
		if p.v.conf != nil && p.v.conf.Launcher != nil {
			src.dmsgPeers = map[string][]string{}
			for _, ac := range p.v.conf.Launcher.Apps {
				proc, ok := p.v.procM.ProcByName(ac.Name)
				if !ok || proc == nil {
					continue
				}
				for _, pk := range proc.ConnectionPeers()[string(appnet.TypeDmsg)] {
					src.dmsgPeers[ac.Name] = append(src.dmsgPeers[ac.Name], pk.Hex())
				}
				if len(src.dmsgPeers[ac.Name]) > 0 {
					src.dmsgApps = append(src.dmsgApps, ac.Name)
				}
			}
		}
	}
	if infos, err := p.v.AllRouteGroupMuxInfo(); err == nil {
		src.groups = infos
	} else {
		snap.Note = appendNote(snap.Note, "route groups unavailable: "+err.Error())
	}
	if direct, err := p.v.AppDirectStreams(""); err == nil {
		src.direct = direct
	}
	snap.Consumers = src.consumers()
	if len(snap.Consumers) == 0 {
		snap.Note = appendNote(snap.Note, "nothing on this visor holds a route or a direct stream right now")
	}
	// Every resolving proxy's requests, and the dmsg sessions the .dmsg ones
	// may have gone through.
	snap.Requests = p.v.requestLog.Recent("")
	sessions := make(chan []proxystatus.DmsgSession, 1)
	go func() { sessions <- p.dmsgSessions() }()
	select {
	case snap.Sessions = <-sessions:
	case <-time.After(statusFillBudget):
		snap.Note = appendNote(snap.Note, "dmsg session collection timed out after "+statusFillBudget.String()+" — section omitted")
	}
	return snap
}

// domainRoutes lists the per-domain upstream rules and default, reading skynet_web first
// since its default leaves the visor.
func (p *visorStatusProvider) domainRoutes() []proxystatus.DomainRoute {
	var rules []proxyroute.Rule
	var def string
	if rt := p.v.embeddedSkynetWeb; rt != nil {
		rules, def = rt.UpstreamRules(), rt.Upstream()
	}
	if len(rules) == 0 {
		if rt := p.v.embeddedDmsgWeb; rt != nil {
			rules = rt.UpstreamRules()
		}
	}
	if len(rules) == 0 {
		return nil
	}
	if n, err := proxyroute.Normalize(rules); err == nil {
		rules = n
	}
	out := make([]proxystatus.DomainRoute, 0, len(rules)+1)
	for _, r := range rules {
		out = append(out, proxystatus.DomainRoute{Suffix: r.Suffix, Upstream: r.Upstream, Via: p.upstreamApp(r.Upstream)})
	}
	if def == "" {
		def = proxyroute.Direct
	}
	return append(out, proxystatus.DomainRoute{Suffix: "*", Upstream: def, Via: p.upstreamApp(def)})
}

// upstreamApp names the launcher app listening on addr's port, with its run state.
func (p *visorStatusProvider) upstreamApp(addr string) string {
	_, port, err := net.SplitHostPort(addr)
	if err != nil || p.v.conf == nil || p.v.conf.Launcher == nil {
		return ""
	}
	for _, app := range p.v.conf.Launcher.Apps {
		if !argsListenOn(app.Args, port) {
			continue
		}
		running := false
		if p.v.procM != nil {
			proc, ok := p.v.procM.ProcByName(app.Name)
			running = ok && proc != nil
		}
		return app.Name + " · " + runLabel(running)
	}
	return ""
}

// argsListenOn reports whether an app's args carry --addr on port.
func argsListenOn(args []string, port string) bool {
	for i, a := range args {
		v, ok := strings.CutPrefix(a, "--addr=")
		if !ok {
			if a != "--addr" || i+1 >= len(args) {
				continue
			}
			v = args[i+1]
		}
		v, _ = vnet.Split(v)
		if _, p, err := net.SplitHostPort(v); err == nil && p == port {
			return true
		}
	}
	return false
}
