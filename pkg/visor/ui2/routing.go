// Package ui2 pkg/visor/ui2/routing.go c3-vis-core
package ui2

import (
	"cmp"
	"sort"
	"strconv"

	"github.com/skycoin/skywire/pkg/cipher"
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

// Group is one active route group row.
type Group struct {
	App        string
	Initiator  bool
	Remote     string
	Ports      string
	Legs       int
	Sent       uint64
	Received   uint64
	UpSpeed    uint32
	DownSpeed  uint32
	FwdRID     string
	ConsumeRID string
	Hops       int
	NextTP     string
}

// GroupKey names a route group by its remote end and local port, the same
// for an active route and for its mux snapshot.
func GroupKey(remote cipher.PubKey, remotePort, localPort routing.Port) string {
	return remote.Hex() + ":" + strconv.Itoa(int(remotePort)) + ">" + strconv.Itoa(int(localPort))
}

// GroupAppTags maps each route group's GroupKey to the app name it was
// dialed with, such as skynet-client-8080 for a skynet forward.
func GroupAppTags(infos []visorapi.MuxRouteGroupInfo) map[string]string {
	tags := make(map[string]string, len(infos))
	for _, info := range infos {
		if info.AppName != "" {
			tags[GroupKey(info.Desc.SrcPK, info.Desc.SrcPort, info.Desc.DstPort)] = info.AppName
		}
	}
	return tags
}

// GroupsOf turns the visor's active routes into rows, sorted by app and
// ports. Each route is one route group and each of its transports one leg.
// A group shows the app name it was dialed with when tags has one, else
// the name `rg ls` shows.
func GroupsOf(routes []visorapi.AppRouteStatus, tags map[string]string) []Group {
	out := make([]Group, 0, len(routes))
	for _, ar := range routes {
		s := ar.Route
		app := ar.AppName
		if tag := tags[GroupKey(s.RemotePK, s.RemotePort, s.LocalPort)]; tag != "" {
			app = tag
		}
		g := Group{
			App:       app,
			Initiator: s.Initiator,
			Remote:    s.RemotePK.Hex(),
			Ports:     strconv.Itoa(int(s.RemotePort)) + ":" + strconv.Itoa(int(s.LocalPort)),
			Legs:      len(s.Transports),
			Sent:      s.BandwidthSent,
			Received:  s.BandwidthReceived,
			UpSpeed:   s.UploadSpeed,
			DownSpeed: s.DownloadSpeed,
			Hops:      len(s.Hops),
		}
		if len(s.Transports) > 0 {
			g.FwdRID = strconv.FormatUint(uint64(s.Transports[0].FwdRuleID), 10)
			g.ConsumeRID = strconv.FormatUint(uint64(s.Transports[0].RvsRuleID), 10)
			g.NextTP = s.Transports[0].ID.String()
		}
		out = append(out, g)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].App != out[j].App {
			return out[i].App < out[j].App
		}
		return out[i].Ports < out[j].Ports
	})
	return out
}

// Speed prints a rate in bytes per second, or "-" when idle.
func Speed(bps uint32) string {
	if bps == 0 {
		return "-"
	}
	return Bytes(uint64(bps)) + "/s"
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
