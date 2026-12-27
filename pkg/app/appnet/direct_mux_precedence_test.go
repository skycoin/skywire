// Package appnet pkg/app/appnet/direct_mux_precedence_test.go c2-vis-appsvc
package appnet

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/router"
)

// applyGlobalMuxDefault mirrors DialContext's rule that the global mux_routes seeds an
// unset per-dial value, except on a --direct dial.
func applyGlobalMuxDefault(globalMuxRoutes int, opts *router.DialOptions) {
	directDial := opts.EnsureDirectTransport || opts.UseExistingTpOnly
	if globalMuxRoutes >= 1 && opts.MuxRoutes == 0 && !directDial {
		opts.MuxRoutes = globalMuxRoutes
	}
}

// A global mux_routes must not push a --direct dial into route-group setup, since a peer
// we hold a transport to needs no route or setup node.
func TestGlobalMuxRoutesDoesNotOverrideDirectDial(t *testing.T) {
	const globalMux = 1

	t.Run("plain dial inherits the global default", func(t *testing.T) {
		opts := &router.DialOptions{}
		applyGlobalMuxDefault(globalMux, opts)
		require.Equal(t, globalMux, opts.MuxRoutes,
			"a dial with no preference should still form a route group")
	})

	t.Run("--direct is exempt (EnsureDirectTransport)", func(t *testing.T) {
		opts := &router.DialOptions{EnsureDirectTransport: true}
		applyGlobalMuxDefault(globalMux, opts)
		require.Zero(t, opts.MuxRoutes,
			"MuxRoutes must stay unset so the app-direct shortcut is eligible")
	})

	t.Run("--direct is exempt (UseExistingTpOnly)", func(t *testing.T) {
		opts := &router.DialOptions{UseExistingTpOnly: true}
		applyGlobalMuxDefault(globalMux, opts)
		require.Zero(t, opts.MuxRoutes)
	})

	// #2751: an explicit per-dial mux request is the caller asking for a route
	// group in the same breath, and still wins over the shortcut.
	t.Run("an explicit per-dial --mux still wins, even with --direct", func(t *testing.T) {
		opts := &router.DialOptions{EnsureDirectTransport: true, MuxRoutes: 2}
		applyGlobalMuxDefault(globalMux, opts)
		require.Equal(t, 2, opts.MuxRoutes)
	})

	t.Run("no global default set leaves opts alone", func(t *testing.T) {
		opts := &router.DialOptions{}
		applyGlobalMuxDefault(0, opts)
		require.Zero(t, opts.MuxRoutes)
	})
}
