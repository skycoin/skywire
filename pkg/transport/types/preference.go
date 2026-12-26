// Package tptypes pkg/transport/types/preference.go c2-net-transport
package tptypes

import (
	"cmp"
	"slices"
	"sync/atomic"
)

// defaultPreference is STCPR, QUIC, SUDPH, STCP, WT, WS, WEBRTC, DMSG. Direct browser
// carriers precede WEBRTC, DMSG (relay) is last, unknown after.
var defaultPreference = []Type{STCPR, QUIC, SUDPH, STCP, WT, WS, WEBRTC, DMSG}

// preferenceOrder is the active order, settable via SetPreferenceOrder.
// Stored atomically so reads are lock-free in hot path code.
var preferenceOrder atomic.Pointer[[]Type]

// TypePreference returns a sort priority for the given transport type.
// Lower values are preferred. Unknown types sort last.
func TypePreference(t Type) int {
	order := preferenceOrder.Load()
	if order == nil {
		order = &defaultPreference
	}
	for i, ot := range *order {
		if ot == t {
			return i
		}
	}
	return len(*order)
}

// PreferenceOrder returns a copy of the active order, which callers should use rather than
// assume the default.
func PreferenceOrder() []Type {
	order := preferenceOrder.Load()
	if order == nil {
		return append([]Type(nil), defaultPreference...)
	}
	return append([]Type(nil), (*order)...)
}

// PreferredOrder returns candidates sorted by preference without changing the input. All type
// choices use it. Unlisted types stay last.
func PreferredOrder(candidates ...Type) []Type {
	out := make([]Type, len(candidates))
	copy(out, candidates)
	slices.SortStableFunc(out, func(a, b Type) int {
		return cmp.Compare(TypePreference(a), TypePreference(b))
	})
	return out
}

// SetPreferenceOrder overrides the preference order. Nil or empty restores the default.
func SetPreferenceOrder(order []Type) {
	if len(order) == 0 {
		preferenceOrder.Store(nil)
		return
	}
	cp := make([]Type, len(order))
	copy(cp, order)
	preferenceOrder.Store(&cp)
}

// ParsePreferenceOrder parses strings into Types, silently skipping unknown ones.
func ParsePreferenceOrder(s []string) []Type {
	known := map[string]Type{
		string(STCPR):       STCPR,
		string(QUIC):        QUIC, // "squicr"
		string(QUICLegacy):  QUIC, // "quic"  — back-compat alias
		string(QUICLegacy2): QUIC, // "squic" — back-compat alias
		string(SUDPH):       SUDPH,
		string(STCP):        STCP,
		string(WEBRTC):      WEBRTC,
		string(WS):          WS, // "swsr"
		string(WSLegacy):    WS, // "ws"    — back-compat alias
		string(WT):          WT, // "swtr"
		string(WTLegacy):    WT, // "wt"    — back-compat alias
		string(DMSG):        DMSG,
	}
	out := make([]Type, 0, len(s))
	for _, name := range s {
		if t, ok := known[name]; ok {
			out = append(out, t)
		}
	}
	return out
}

// DefaultPreferenceOrder returns a copy of the default, to restore it over gob RPC, where an
// empty slice means unchanged.
func DefaultPreferenceOrder() []Type {
	return append([]Type(nil), defaultPreference...)
}
