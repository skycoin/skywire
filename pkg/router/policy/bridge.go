// Package policy pkg/router/policy/bridge.go c2-net-routing
//
// Converts RoutingContext, Candidate and RouteSpec to and from Starlark, and builds the
// pre-declared modules.
package policy

import (
	"fmt"
	"strings"
	"time"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
)

// preDeclared returns the script's top-level globals, the stdlib modules and RouteSpec.
// Other names are undefined at parse time.
func (e *Evaluator) preDeclared() starlark.StringDict {
	return starlark.StringDict{
		"datetime":   datetimeModule(e.clock),
		"geo":        geoModule(e.provider),
		"transports": transportsModule(e.provider),
		"peers":      peersModule(e.provider),
		"logging":    loggingModule(e),
		"RouteSpec":  starlark.NewBuiltin("RouteSpec", routeSpecCtor),
		"Candidate":  starlark.NewBuiltin("Candidate", candidateCtor),
		"Rotation":   starlark.NewBuiltin("Rotation", rotationCtor),
	}
}

// geoModule looks up peer PK geography. geo.country returns "??" for unknown PKs.
func geoModule(p Provider) *starlarkstruct.Module {
	return &starlarkstruct.Module{
		Name: "geo",
		Members: starlark.StringDict{
			"country": starlark.NewBuiltin("country", oneStringArg(func(pk string) starlark.Value {
				return starlark.String(p.Geo(pk))
			})),
		},
	}
}

// transportsModule gives latency(pk) in ms (0 unknown) and kind(pk) ("" unknown), memoized
// in the Provider.
func transportsModule(p Provider) *starlarkstruct.Module {
	return &starlarkstruct.Module{
		Name: "transports",
		Members: starlark.StringDict{
			"latency": starlark.NewBuiltin("latency", oneStringArg(func(pk string) starlark.Value {
				return starlark.MakeInt(p.Latency(pk))
			})),
			"kind": starlark.NewBuiltin("kind", oneStringArg(func(pk string) starlark.Value {
				return starlark.String(p.Kind(pk))
			})),
		},
	}
}

// peersModule exposes the operator's trust list and the visor's hypervisors.
func peersModule(p Provider) *starlarkstruct.Module {
	return &starlarkstruct.Module{
		Name: "peers",
		Members: starlark.StringDict{
			"is_trusted": starlark.NewBuiltin("is_trusted", oneStringArg(func(pk string) starlark.Value {
				return starlark.Bool(p.Trusted(pk))
			})),
			"is_hypervisor": starlark.NewBuiltin("is_hypervisor", oneStringArg(func(pk string) starlark.Value {
				return starlark.Bool(p.Hypervisor(pk))
			})),
			"has_transport": starlark.NewBuiltin("has_transport", oneStringArg(func(pk string) starlark.Value {
				return starlark.Bool(p.Connected(pk))
			})),
		},
	}
}

// loggingModule lets policies log through the evaluator's logger, rate limited per script.
func loggingModule(e *Evaluator) *starlarkstruct.Module {
	return &starlarkstruct.Module{
		Name: "logging",
		Members: starlark.StringDict{
			"info": starlark.NewBuiltin("info", oneStringArg(func(msg string) starlark.Value {
				e.logger("policy %s: info: %s", e.source, msg)
				return starlark.None
			})),
			"warn": starlark.NewBuiltin("warn", oneStringArg(func(msg string) starlark.Value {
				e.logger("policy %s: warn: %s", e.source, msg)
				return starlark.None
			})),
		},
	}
}

// oneStringArg wraps a func of one string PK as a Starlark builtin.
func oneStringArg(fn func(string) starlark.Value) func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
	return func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		if len(args) != 1 {
			return nil, fmt.Errorf("%s: expected 1 string arg, got %d", b.Name(), len(args))
		}
		s, ok := args[0].(starlark.String)
		if !ok {
			return nil, fmt.Errorf("%s: expected string, got %s", b.Name(), args[0].Type())
		}
		return fn(string(s)), nil
	}
}

// datetimeModule exposes time of day from an injected clock, so tests are deterministic.
func datetimeModule(clock Clock) *starlarkstruct.Module {
	return &starlarkstruct.Module{
		Name: "datetime",
		Members: starlark.StringDict{
			"now": starlark.NewBuiltin("now",
				func(_ *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
					return timeValue(clock.Now()), nil
				}),
			"weekday": starlark.NewBuiltin("weekday",
				func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
					if len(args) != 1 {
						return nil, fmt.Errorf("weekday: expected 1 arg, got %d", len(args))
					}
					t, ok := args[0].(*timeWrapper)
					if !ok {
						return nil, fmt.Errorf("weekday: expected datetime, got %s", args[0].Type())
					}
					return starlark.String(strings.ToLower(t.t.Weekday().String())), nil
				}),
		},
	}
}

// timeWrapper exposes a time.Time to Starlark with hour, minute and weekday().
type timeWrapper struct{ t time.Time }

func timeValue(t time.Time) *timeWrapper { return &timeWrapper{t: t} }

func (w *timeWrapper) String() string {
	return fmt.Sprintf("datetime(%s)", w.t.Format(time.RFC3339))
}
func (w *timeWrapper) Type() string          { return "datetime" }
func (w *timeWrapper) Freeze()               {}
func (w *timeWrapper) Truth() starlark.Bool  { return starlark.True }
func (w *timeWrapper) Hash() (uint32, error) { return uint32(w.t.UnixNano()), nil } //nolint:gosec
func (w *timeWrapper) AttrNames() []string   { return []string{"hour", "minute", "second"} }
func (w *timeWrapper) Attr(name string) (starlark.Value, error) {
	switch name {
	case "hour":
		return starlark.MakeInt(w.t.Hour()), nil
	case "minute":
		return starlark.MakeInt(w.t.Minute()), nil
	case "second":
		return starlark.MakeInt(w.t.Second()), nil
	}
	return nil, nil
}

// buildContextValue converts a RoutingContext to a Starlark struct.
func buildContextValue(rctx RoutingContext) starlark.Value {
	cliOverrides := starlark.NewDict(len(rctx.CLIOverrides))
	for k, v := range rctx.CLIOverrides {
		_ = cliOverrides.SetKey(starlark.String(k), starlark.String(v)) //nolint:errcheck
	}
	return starlarkstruct.FromStringDict(
		starlarkstruct.Default,
		starlark.StringDict{
			"app":     starlark.String(rctx.App),
			"peer_pk": starlark.String(rctx.PeerPK),
			"port":    starlark.MakeUint(uint(rctx.Port)),
			"now": starlark.NewBuiltin("now", func(_ *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
				return timeValue(rctx.Now), nil
			}),
			"cli_overrides":      cliOverrides,
			"reverse_candidates": buildCandidatesValue(rctx.ReverseCandidates),
			"is_direct_dial":     starlark.Bool(rctx.DirectDial),
			"transport_kind":     starlark.String(rctx.TransportKind),
		},
	)
}

// buildLegsValue converts the leg list to a Starlark list of structs.
func buildLegsValue(legs []LegInfo) starlark.Value {
	out := make([]starlark.Value, 0, len(legs))
	for _, l := range legs {
		hops := make([]starlark.Value, len(l.Hops))
		for j, h := range l.Hops {
			hops[j] = starlark.String(h)
		}
		out = append(out, starlarkstruct.FromStringDict(
			starlarkstruct.Default,
			starlark.StringDict{
				"index":       starlark.MakeInt(l.Index),
				"kind":        starlark.String(l.Kind),
				"latency_ms":  starlark.MakeInt(l.LatencyMs),
				"alive":       starlark.Bool(l.Alive),
				"sent_bytes":  starlark.MakeUint64(l.SentBytes),
				"recv_bytes":  starlark.MakeUint64(l.RecvBytes),
				"retransmits": starlark.MakeUint64(l.Retransmits),
				"hops":        starlark.NewList(hops),
			},
		))
	}
	return starlark.NewList(out)
}

// buildLegChangeValue converts LegChange to a Starlark struct:
// {event, leg_index}.
func buildLegChangeValue(change LegChange) starlark.Value {
	return starlarkstruct.FromStringDict(
		starlarkstruct.Default,
		starlark.StringDict{
			"event":     starlark.String(change.Event),
			"leg_index": starlark.MakeInt(change.LegIndex),
		},
	)
}

// buildCandidatesValue converts the Go candidate list into a
// Starlark list of struct-shaped values.
func buildCandidatesValue(cs []Candidate) starlark.Value {
	out := make([]starlark.Value, len(cs))
	for i, c := range cs {
		hops := make([]starlark.Value, len(c.Hops))
		for j, h := range c.Hops {
			hops[j] = starlark.String(h)
		}
		hopsGeo := make([]starlark.Value, len(c.HopsGeo))
		for j, g := range c.HopsGeo {
			hopsGeo[j] = starlark.String(g)
		}
		kinds := make([]starlark.Value, len(c.TransportKinds))
		for j, k := range c.TransportKinds {
			kinds[j] = starlark.String(k)
		}
		out[i] = starlarkstruct.FromStringDict(
			starlarkstruct.Default,
			starlark.StringDict{
				"hops":            starlark.NewList(hops),
				"hops_geo":        starlark.NewList(hopsGeo),
				"est_latency_ms":  starlark.MakeInt(c.EstLatencyMs),
				"transport_kinds": starlark.NewList(kinds),
			},
		)
	}
	return starlark.NewList(out)
}

// routeSpecCtor is the script's RouteSpec(...), keyword arguments only.
func routeSpecCtor(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 {
		return nil, fmt.Errorf("RouteSpec: positional arguments not allowed; use kwargs")
	}
	dict := starlark.StringDict{
		"chosen":                    starlark.None,
		"reverse_chosen":            starlark.None,
		"mux":                       starlark.MakeInt(0),
		"forward_mux":               starlark.MakeInt(0),
		"reverse_mux":               starlark.MakeInt(0),
		"min_hops":                  starlark.MakeInt(0),
		"forward_min_hops":          starlark.MakeInt(0),
		"reverse_min_hops":          starlark.MakeInt(0),
		"fallback":                  starlark.String(""),
		"distribution":              starlark.String(""),
		"rotation_interval_seconds": starlark.MakeInt(0),
	}
	for _, kv := range kwargs {
		key := string(kv[0].(starlark.String))
		if _, ok := dict[key]; !ok {
			return nil, fmt.Errorf("RouteSpec: unknown field %q", key)
		}
		dict[key] = kv[1]
	}
	return starlarkstruct.FromStringDict(starlarkstruct.Default, dict), nil
}

// rotationCtor is the script's Rotation(...), returned by on_tick, keyword arguments only.
func rotationCtor(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 {
		return nil, fmt.Errorf("Rotation: positional arguments not allowed; use kwargs")
	}
	dict := starlark.StringDict{
		"drop_legs":    starlark.NewList(nil),
		"add_leg":      starlark.Bool(false),
		"exclude_hops": starlark.NewList(nil),
	}
	for _, kv := range kwargs {
		key := string(kv[0].(starlark.String))
		if _, ok := dict[key]; !ok {
			return nil, fmt.Errorf("Rotation: unknown field %q", key)
		}
		dict[key] = kv[1]
	}
	return starlarkstruct.FromStringDict(starlarkstruct.Default, dict), nil
}

// candidateCtor lets a policy build a Candidate itself, mostly in tests.
func candidateCtor(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 {
		return nil, fmt.Errorf("Candidate: positional arguments not allowed; use kwargs")
	}
	dict := starlark.StringDict{
		"hops":            starlark.NewList(nil),
		"hops_geo":        starlark.NewList(nil),
		"est_latency_ms":  starlark.MakeInt(0),
		"transport_kinds": starlark.NewList(nil),
	}
	for _, kv := range kwargs {
		key := string(kv[0].(starlark.String))
		if _, ok := dict[key]; !ok {
			return nil, fmt.Errorf("Candidate: unknown field %q", key)
		}
		dict[key] = kv[1]
	}
	return starlarkstruct.FromStringDict(starlarkstruct.Default, dict), nil
}

// parseRouteSpec reads the RouteSpec(...) struct back into the Go RouteSpec.
func parseRouteSpec(v starlark.Value) (RouteSpec, error) {
	// None means "fall back to default."
	if _, ok := v.(starlark.NoneType); ok {
		return RouteSpec{}, nil
	}
	s, ok := v.(*starlarkstruct.Struct)
	if !ok {
		return RouteSpec{}, fmt.Errorf("expected struct, got %s", v.Type())
	}
	out := RouteSpec{}

	if chosen, err := s.Attr("chosen"); err == nil && chosen != nil {
		if _, ok := chosen.(starlark.NoneType); !ok {
			cand, err := parseCandidate(chosen)
			if err != nil {
				return RouteSpec{}, fmt.Errorf("chosen: %w", err)
			}
			out.Chosen = &cand
		}
	}
	if rev, err := s.Attr("reverse_chosen"); err == nil && rev != nil {
		if _, ok := rev.(starlark.NoneType); !ok {
			cand, err := parseCandidate(rev)
			if err != nil {
				return RouteSpec{}, fmt.Errorf("reverse_chosen: %w", err)
			}
			out.ReverseChosen = &cand
		}
	}
	out.Mux = readIntField(s, "mux")
	out.ForwardMux = readIntField(s, "forward_mux")
	out.ReverseMux = readIntField(s, "reverse_mux")
	out.MinHops = readIntField(s, "min_hops")
	out.ForwardMinHops = readIntField(s, "forward_min_hops")
	out.ReverseMinHops = readIntField(s, "reverse_min_hops")
	out.Fallback = readStrField(s, "fallback")
	out.Distribution = readStrField(s, "distribution")
	out.RotationIntervalSeconds = readIntField(s, "rotation_interval_seconds")
	return out, nil
}

// parseRotationAction converts on_tick's result to a RotationAction. None and missing fields
// are zero.
func parseRotationAction(v starlark.Value) (RotationAction, error) {
	if _, ok := v.(starlark.NoneType); ok {
		return RotationAction{}, nil
	}
	s, ok := v.(*starlarkstruct.Struct)
	if !ok {
		return RotationAction{}, fmt.Errorf("expected struct, got %s", v.Type())
	}
	out := RotationAction{
		AddLeg:        readBoolField(s, "add_leg"),
		AddForwardLeg: readBoolField(s, "add_forward_leg"),
		ExcludeHops:   readStrListField(s, "exclude_hops"),
	}
	if drops, err := s.Attr("drop_legs"); err == nil && drops != nil {
		if _, ok := drops.(starlark.NoneType); !ok {
			if lst, ok := drops.(*starlark.List); ok {
				it := lst.Iterate()
				defer it.Done()
				var v starlark.Value
				for it.Next(&v) {
					if n, ok := v.(starlark.Int); ok {
						i, _ := n.Int64()
						out.DropLegs = append(out.DropLegs, int(i))
					}
				}
			}
		}
	}
	return out, nil
}

func parseCandidate(v starlark.Value) (Candidate, error) {
	s, ok := v.(*starlarkstruct.Struct)
	if !ok {
		return Candidate{}, fmt.Errorf("expected candidate struct, got %s", v.Type())
	}
	return Candidate{
		Hops:           readStrListField(s, "hops"),
		HopsGeo:        readStrListField(s, "hops_geo"),
		EstLatencyMs:   readIntField(s, "est_latency_ms"),
		TransportKinds: readStrListField(s, "transport_kinds"),
	}, nil
}

func readIntField(s *starlarkstruct.Struct, name string) int {
	v, err := s.Attr(name)
	if err != nil || v == nil {
		return 0
	}
	if i, ok := v.(starlark.Int); ok {
		n, _ := i.Int64()
		return int(n)
	}
	return 0
}

func readBoolField(s *starlarkstruct.Struct, name string) bool {
	v, err := s.Attr(name)
	if err != nil || v == nil {
		return false
	}
	if b, ok := v.(starlark.Bool); ok {
		return bool(b)
	}
	return false
}

func readStrField(s *starlarkstruct.Struct, name string) string {
	v, err := s.Attr(name)
	if err != nil || v == nil {
		return ""
	}
	if str, ok := v.(starlark.String); ok {
		return string(str)
	}
	return ""
}

func readStrListField(s *starlarkstruct.Struct, name string) []string {
	v, err := s.Attr(name)
	if err != nil || v == nil {
		return nil
	}
	list, ok := v.(*starlark.List)
	if !ok {
		return nil
	}
	out := make([]string, list.Len())
	for i := 0; i < list.Len(); i++ {
		if s, ok := list.Index(i).(starlark.String); ok {
			out[i] = string(s)
		}
	}
	return out
}
