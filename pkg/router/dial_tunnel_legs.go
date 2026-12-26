// Package router pkg/router/dial_tunnel_legs.go c2-net-routing
//
// Raises an app tunnel's leg count at dial time, so it need not grow afterwards. It is here
// because the app process cannot read the visor's mux width.
package router

import "github.com/skycoin/skywire/pkg/router/policy/preset"

// applyDialTunnelLegs raises a single-route app tunnel to DialTunnelLegs (0 off, -1 mux
// width), skipping direct and datagram dials. It returns the applied count or 0.
func applyDialTunnelLegs(opts *DialOptions) int {
	if opts == nil || opts.MuxRoutes != 1 || opts.ForwardMuxRoutes != 0 || opts.ReverseMuxRoutes != 0 {
		return 0
	}
	if opts.AppName == "" || opts.EnsureDirectTransport || opts.Datagram {
		return 0
	}
	if opts.TunnelRole == tunnelRoleStandby {
		// A pooled tunnel is dialed single-leg and stays that way; the width
		// belongs to the ACTIVE tunnels (pool_arbiter.go).
		return 0
	}
	want := dialTunnelLegsFor(opts.AppName)
	if want == 0 {
		return 0
	}
	if want < 0 {
		// The visor's mux width is process-global (preset.AdaptRevActive); an
		// app with its own mux.app_width entry uses that instead.
		if n, ok := muxAppWidthFor(opts.AppName); ok {
			want = n
		} else {
			want = preset.AdaptRevActive()
		}
	}
	if want <= 1 {
		return 0
	}
	opts.MuxRoutes = want
	return want
}
