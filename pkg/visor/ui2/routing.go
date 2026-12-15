// Package ui2 pkg/visor/ui2/routing.go c3-vis-core
package ui2

import (
	"cmp"
	"slices"
	"sort"
	"strconv"

	"github.com/skycoin/skywire/pkg/proxystatus"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// RoutingViews are the routing tab's sub views, after routing.component.html.
// The mux tree is the route visualizer page.
var RoutingViews = []string{"rules", "groups", "find", "calc", "policies"}

// Rule is one routing rule row.
type Rule struct {
	Key        string
	Type       string
	LocalPort  string
	RemotePK   string
	RemotePort string
	NextRID    string
	NextTP     string
	KeepAlive  string
}

// RulesOf turns the visor's rules into rows, by key.
func RulesOf(rules []routing.Rule) []Rule {
	out := make([]Rule, 0, len(rules))
	for _, r := range rules {
		s := r.Summary()
		if s == nil {
			continue
		}
		row := Rule{Key: strconv.FormatUint(uint64(s.KeyRouteID), 10), Type: s.Type.String(), KeepAlive: s.KeepAlive.String()}
		desc := func(d routing.RouteDescriptorFields) {
			row.LocalPort = strconv.Itoa(int(d.SrcPort))
			row.RemotePK = d.DstPK.Hex()
			row.RemotePort = strconv.Itoa(int(d.DstPort))
		}
		next := func(rid routing.RouteID, tp string) {
			row.NextRID = strconv.FormatUint(uint64(rid), 10)
			row.NextTP = tp
		}
		switch {
		case s.ConsumeFields != nil:
			desc(s.ConsumeFields.RouteDescriptor)
		case s.ForwardFields != nil:
			desc(s.ForwardFields.RouteDescriptor)
			next(s.ForwardFields.NextRID, s.ForwardFields.NextTID.String())
		case s.IntermediaryForwardFields != nil:
			next(s.IntermediaryForwardFields.NextRID, s.IntermediaryForwardFields.NextTID.String())
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		a, _ := strconv.ParseUint(out[i].Key, 10, 64) //nolint:errcheck
		b, _ := strconv.ParseUint(out[j].Key, 10, 64) //nolint:errcheck
		return a < b
	})
	return out
}

// RouteUser is one app or visor subsystem holding route groups or direct
// streams, with the route tree status.skywire draws for it.
type RouteUser struct {
	Name string
	// State is running, stopped or accepted, an i18n key suffix.
	State     string
	Tunnels   int
	Active    int
	Standby   int
	LiveLegs  int
	Sent      uint64
	Received  uint64
	UpSpeed   uint64
	DownSpeed uint64
	FarEnds   []string
	// DmsgConns counts the dmsg connections, which hold no route group.
	DmsgConns int
	// TreeHTML is proxystatus.RouteTreeHTML, which escapes every value.
	TreeHTML string
}

// RouteSpeed is a route group's current rate each way, in bytes per second.
type RouteSpeed struct {
	Up   uint64
	Down uint64
}

// routeSpeedKey names a route group by its far end and ports, the same for
// an active route and for its status tunnel.
func routeSpeedKey(remotePK string, remotePort, localPort uint16) string {
	return remotePK + ":" + strconv.Itoa(int(remotePort)) + ">" + strconv.Itoa(int(localPort))
}

// RouteSpeedsOf maps each active route group to its current rates.
func RouteSpeedsOf(routes []visorapi.AppRouteStatus) map[string]RouteSpeed {
	out := make(map[string]RouteSpeed, len(routes))
	for _, ar := range routes {
		s := ar.Route
		out[routeSpeedKey(s.RemotePK.Hex(), uint16(s.RemotePort), uint16(s.LocalPort))] = RouteSpeed{Up: uint64(s.UploadSpeed), Down: uint64(s.DownloadSpeed)}
	}
	return out
}

// RouteUsersOf turns the route users of status.skywire into rows, each with
// its route tree rooted at selfPK, in the order consumers has them.
func RouteUsersOf(selfPK string, consumers []proxystatus.Consumer, speeds map[string]RouteSpeed) []RouteUser {
	snap := proxystatus.Snapshot{Surface: proxystatus.SurfaceSkywire, SelfPK: selfPK}
	out := make([]RouteUser, 0, len(consumers))
	for _, c := range consumers {
		u := RouteUser{Name: c.Name, State: "stopped", Tunnels: len(c.Tunnels)}
		switch {
		case c.Inbound:
			u.State = "accepted"
		case c.Running, c.Name == "visor":
			u.State = "running"
		}
		for _, t := range c.Tunnels {
			if !slices.Contains(u.FarEnds, t.ExitPK) {
				u.FarEnds = append(u.FarEnds, t.ExitPK)
			}
			for _, l := range t.Legs {
				if l.Alive {
					u.LiveLegs++
				}
				u.Sent += l.SentBytes
				u.Received += l.RecvBytes
			}
			sp := speeds[routeSpeedKey(t.ExitPK, t.RemotePort, t.LocalPort)]
			u.UpSpeed += sp.Up
			u.DownSpeed += sp.Down
		}
		for _, pk := range c.DmsgPeers {
			if !slices.Contains(u.FarEnds, pk) {
				u.FarEnds = append(u.FarEnds, pk)
			}
		}
		u.DmsgConns = len(c.DmsgPeers)
		sub := proxystatus.ConsumerSnapshot(snap, c)
		u.Active, u.Standby = proxystatus.TunnelRoleCounts(sub)
		u.TreeHTML = proxystatus.RouteTreeHTML(sub)
		out = append(out, u)
	}
	return out
}

// Speed prints a rate in bytes per second, or "-" when idle.
func Speed(bps uint64) string {
	if bps == 0 {
		return "-"
	}
	return Bytes(bps) + "/s"
}

// Path is one route a route find or calculation returned: the visors it
// passes, ending at the destination.
type Path struct {
	Hops []string
	Dst  string
}

// PathQuery is a route find or calculation form and its answer.
type PathQuery struct {
	PK      string
	Calc    bool
	Dst     string
	MinHops string
	MaxHops string
	Count   string
	Paths   []Path
	Ran     bool
	Err     string
}

// Policies is the routing policies view.
type Policies struct {
	Default *visorapi.RoutingPolicyInfo
	Apps    []string
	PerApp  map[string]*visorapi.RoutingPolicyInfo
}

// PoliciesOf sorts the per-app policies by app name.
func PoliciesOf(s *visorapi.RoutingPoliciesSummary) Policies {
	p := Policies{PerApp: map[string]*visorapi.RoutingPolicyInfo{}}
	if s == nil {
		return p
	}
	p.Default = s.Default
	for name, info := range s.PerApp {
		if info != nil {
			p.Apps = append(p.Apps, name)
			p.PerApp[name] = info
		}
	}
	sort.Strings(p.Apps)
	return p
}

// Rules is one page of the routing rules view.
type Rules struct {
	PK    string
	Total int
	Rows  []Rule
	Pager Pager
	Err   string
}

func ruleKey(r Rule) uint64 {
	n, _ := strconv.ParseUint(r.Key, 10, 64) //nolint:errcheck
	return n
}

var ruleSorts = map[string]func(a, b Rule) int{
	"key":    func(a, b Rule) int { return cmp.Compare(ruleKey(a), ruleKey(b)) },
	"type":   func(a, b Rule) int { return cmp.Compare(a.Type, b.Type) },
	"remote": func(a, b Rule) int { return cmp.Compare(a.RemotePK, b.RemotePK) },
}

// SelectRules filters, sorts and pages rules for q.
func SelectRules(pk string, all []Rule, q ListQuery, errMsg string) Rules {
	rows := make([]Rule, 0, len(all))
	for _, x := range all {
		if q.Match(x.Key, x.Type, x.RemotePK, x.NextTP) {
			rows = append(rows, x)
		}
	}
	sortBy(rows, q, ruleSorts)
	r := Rules{PK: pk, Total: len(all), Err: errMsg}
	r.Rows, r.Pager = Paginate(rows, q, ListPageSize)
	return r
}

func (r Rules) url() string { return VisorURL(r.PK, "routing") + "/rules?list=1" }
