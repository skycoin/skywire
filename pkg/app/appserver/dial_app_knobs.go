// Package appserver pkg/app/appserver/dial_app_knobs.go c2-vis-appsvc
//
// The dial path reads per-app knobs for the app that owns the dial, so mux.width and
// mux.cap do not leak to other apps, and applies the pool filters.
package appserver

import (
	"fmt"
	"strings"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skysocks/skysettings"
)

// applyAppMuxKnobs sets per-app mux width and cap on a dial with MuxRoutes 1, or caps a
// larger one. 0 asks for the direct shortcut and must be left alone.
func applyAppMuxKnobs(m ProcManager, appName string, req *DialOptionsReq) {
	if m == nil || req == nil || appName == "" {
		return
	}
	vals, _, _, _ := m.AppSettingsState(appName)
	if len(vals) == 0 {
		return
	}
	width := int(vals[skysettings.MuxWidth])
	capN := int(vals[skysettings.MuxCap])
	if width <= 0 && capN <= 0 {
		return
	}
	if width > 0 && capN > 0 && width > capN {
		width = capN
	}
	if width > 0 && req.MuxRoutes == 1 && req.ForwardMuxRoutes == 0 && req.ReverseMuxRoutes == 0 {
		req.MuxRoutes = width
	}
	if capN > 0 {
		clamp := func(n int) int {
			if n > capN {
				return capN
			}
			return n
		}
		req.MuxRoutes = clamp(req.MuxRoutes)
		req.ForwardMuxRoutes = clamp(req.ForwardMuxRoutes)
		req.ReverseMuxRoutes = clamp(req.ReverseMuxRoutes)
	}
}

// parsePKList drops entries that do not parse, because a newer visor talking to an older
// app should still exclude what it can.
func parsePKList(pks []string) []cipher.PubKey {
	out := make([]cipher.PubKey, 0, len(pks))
	for _, s := range pks {
		var pk cipher.PubKey
		if err := pk.Set(strings.TrimSpace(s)); err != nil {
			continue
		}
		out = append(out, pk)
	}
	return out
}

// ErrFirstHopTypeRefused is returned when the first hop's transport type is not in
// pool.require_tp_types. The pool's retry usually picks another hop.
var ErrFirstHopTypeRefused = fmt.Errorf("first hop transport type not admitted by pool.require_tp_types")

// checkFirstHopType closes a new route group whose first hop type is not in want, since
// router filtering is visor-wide. nil if nothing can be judged.
func checkFirstHopType(rt router.Router, appName string, localPort routing.Port, want []string) error {
	if len(want) == 0 || rt == nil {
		return nil
	}
	for _, info := range rt.RouteGroupMuxInfoForApp(appName) {
		if uint16(info.Desc.DstPort()) != uint16(localPort) && //nolint:gosec
			uint16(info.Desc.SrcPort()) != uint16(localPort) { //nolint:gosec
			continue
		}
		if len(info.Legs) == 0 {
			return nil
		}
		got := strings.ToLower(info.Legs[0].TpType)
		for _, w := range want {
			if strings.EqualFold(strings.TrimSpace(w), got) {
				return nil
			}
		}
		return fmt.Errorf("%w: got %q, want one of %s", ErrFirstHopTypeRefused, got, strings.Join(want, "|"))
	}
	return nil
}

// routerFor returns the router behind a network's networker, or nil for dmsg or a mock,
// which leaves router-side checks inert.
func routerFor(net appnet.Type) router.Router {
	nw, err := appnet.ResolveNetworker(net)
	if err != nil {
		return nil
	}
	sw, ok := nw.(*appnet.SkywireNetworker)
	if !ok {
		return nil
	}
	return sw.Router()
}
