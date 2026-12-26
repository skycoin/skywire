// Package router pkg/router/mux_shape.go c2-net-routing
//
// Shape of an (app, exit) session is k active tunnels with n_1..n_k legs, such as "2x2". This
// file only measures and reports it. See docs/design/mux-shape-axis.md.
package router

import (
	"sort"
	"strings"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/router/routersettings"
)

// Where a session's shape TARGET came from, reported as MuxInfo.ShapeSource.
const (
	// shapeSourceAuto is mux.shape=auto, tunnel.count tunnels at the widths the existing knobs
	// already hold.
	shapeSourceAuto = "auto"
	// shapeSourceKnob is an operator-named shape.
	shapeSourceKnob = "mux.shape"
)

// Shape is a session's multiplexing shape: one entry per ACTIVE tunnel,
// holding that tunnel's leg count. The zero Shape is "no active tunnel".
type Shape struct {
	// Legs is per-tunnel, widest first, so two sessions holding the same
	// multiset of tunnels print and compare the same.
	Legs []int
}

// newShape orders legs widest-first and drops the counts below one: a tunnel
// always has at least one leg (invariant I6).
func newShape(legs []int) Shape {
	if len(legs) == 0 {
		return Shape{}
	}
	out := make([]int, 0, len(legs))
	for _, n := range legs {
		if n < 1 {
			n = 1
		}
		out = append(out, n)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(out)))
	return Shape{Legs: out}
}

// uniformShape is the shape of k tunnels at n legs each — the "<k>x<n>" half
// of the grammar.
func uniformShape(k, n int) Shape {
	if k < 1 {
		return Shape{}
	}
	legs := make([]int, k)
	for i := range legs {
		legs[i] = n
	}
	return newShape(legs)
}

// parseShape reads an explicit "<k>x<n>" or "n1,n2,…" and refuses "auto". The grammar lives
// in routersettings.
func parseShape(raw string) (Shape, error) {
	legs, err := routersettings.ParseShapeSpec(raw)
	if err != nil {
		return Shape{}, err
	}
	return newShape(legs), nil
}

// Tunnels is k.
func (s Shape) Tunnels() int { return len(s.Legs) }

// Chains is the sum of n_i. That plus the standby pool is the chain budget every move
// conserves.
func (s Shape) Chains() int {
	n := 0
	for _, l := range s.Legs {
		n += l
	}
	return n
}

// String renders "<k>x<n>" or "n1,n2,…", as parseShape reads it, or empty with no active
// tunnel.
func (s Shape) String() string { return routersettings.FormatShapeSpec(s.Legs) }

// Equal compares two shapes as multisets (newShape has already ordered them).
func (s Shape) Equal(o Shape) bool {
	if len(s.Legs) != len(o.Legs) {
		return false
	}
	for i := range s.Legs {
		if s.Legs[i] != o.Legs[i] {
			return false
		}
	}
	return true
}

// shapeSession keys one session: the dialing app and the exit it dials. An
// app's tunnels to two different exits are two sessions with two shapes.
type shapeSession struct {
	app  string
	exit cipher.PubKey
}

// sessionKeyFor keys a group by dialing app and farEndPK. Desc.Dst is the local visor on
// both edges, so it would merge all exits.
func sessionKeyFor(rg *RouteGroup) shapeSession {
	if rg == nil {
		return shapeSession{}
	}
	return shapeSession{app: rg.AppName(), exit: rg.farEndPK()}
}

// sessionKeyOf is the same key from a snapshot, falling back to the descriptor's Src without
// FarEndPK.
func sessionKeyOf(in MuxInfo) shapeSession {
	exit := in.FarEndPK
	if exit.Null() {
		exit = in.Desc.SrcPK()
	}
	return shapeSession{app: in.AppName, exit: exit}
}

// shapeInput is a group's held leg count and resolved mux.shape value.
type shapeInput struct {
	legTarget int
	spec      string
}

// sessionShape is one entry per active tunnel with its alive leg count. Standby tunnels are
// the pool.
func sessionShape(infos []MuxInfo) Shape {
	legs := make([]int, 0, len(infos))
	for i := range infos {
		if infos[i].TunnelRole != tunnelRoleActive {
			continue
		}
		legs = append(legs, aliveLegs(infos[i]))
	}
	return newShape(legs)
}

// aliveLegs counts open-transport legs as the converger's aliveLegCount does, including
// quiesced ones. A tunnel never has zero.
func aliveLegs(in MuxInfo) int {
	n := 0
	for _, l := range in.Legs {
		if l.Alive {
			n++
		}
	}
	if n < 1 {
		n = 1
	}
	return n
}

// applySessionShapes fills Shape, ShapeTarget and ShapeSource on active tunnels. in is
// parallel to infos and may be short or nil.
func applySessionShapes(infos []MuxInfo, in []shapeInput) {
	type session struct {
		idx    []int
		legs   []int
		widths []int
		spec   string
	}
	byKey := map[shapeSession]*session{}
	keys := make([]shapeSession, 0, len(infos))
	for i := range infos {
		if infos[i].TunnelRole != tunnelRoleActive {
			continue
		}
		// Key by the dialing app, as shapeStep's ledger does. KnobApp is empty without a per-app
		// override.
		key := sessionKeyOf(infos[i])
		s := byKey[key]
		if s == nil {
			s = &session{spec: routersettings.ShapeAuto}
			byKey[key] = s
			keys = append(keys, key)
		}
		alive := aliveLegs(infos[i])
		width := alive
		if i < len(in) {
			if in[i].legTarget > 0 {
				width = in[i].legTarget
			}
			if in[i].spec != "" {
				s.spec = in[i].spec
			}
		}
		s.idx = append(s.idx, i)
		s.legs = append(s.legs, alive)
		s.widths = append(s.widths, width)
	}
	for _, key := range keys {
		s := byKey[key]
		cur := newShape(s.legs)
		target, source := shapeTarget(s.spec, s.widths)
		counts, last := shapeMoves.read(key)
		k := 0
		if source == shapeSourceKnob {
			k = target.Tunnels()
		}
		for _, i := range s.idx {
			infos[i].Shape = cur.String()
			infos[i].ShapeTarget = target.String()
			infos[i].ShapeSource = source
			infos[i].ShapeTunnels = k
			infos[i].MoveCounts = counts
			infos[i].LastMove = last
		}
	}
}

// shapeTarget resolves the target shape. An explicit value wins, and "auto" or an
// unparseable one gives the widths the knobs already hold.
func shapeTarget(spec string, autoWidths []int) (Shape, string) {
	if spec != "" && !strings.EqualFold(strings.TrimSpace(spec), routersettings.ShapeAuto) {
		if s, err := parseShape(spec); err == nil {
			return s, shapeSourceKnob
		}
	}
	return newShape(autoWidths), shapeSourceAuto
}

// shapeLegTarget is the auto-rule leg count, muxWidthTarget or the wider idle width. It is 0
// unless the tunnel is active.
func (rg *RouteGroup) shapeLegTarget() int {
	if rg == nil || rg.TunnelRole() != tunnelRoleActive {
		return 0
	}
	t := rg.muxWidthTarget()
	if w := rg.poolIdleWidth(); w > t {
		t = w
	}
	if t < 1 {
		t = 1
	}
	return t
}

// shapeSpec is the mux.shape value in force for this group: the app's own
// override when `route settings --app` set one, else the visor-wide value.
func (rg *RouteGroup) shapeSpec() string {
	if rg == nil {
		return routersettings.ShapeAuto
	}
	return rg.knobs().Text(routersettings.MuxShape)
}

// shapeInputOf collects what a group contributes to its session's shape.
func shapeInputOf(rg *RouteGroup) shapeInput {
	return shapeInput{legTarget: rg.shapeLegTarget(), spec: rg.shapeSpec()}
}
