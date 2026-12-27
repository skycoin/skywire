// Package appnet pkg/app/appnet/carrier_dial_test.go c2-vis-appsvc
package appnet

import (
	"context"
	"testing"

	"github.com/skycoin/skywire/pkg/router"

	"github.com/stretchr/testify/require"
)

func TestCarrierDialContext(t *testing.T) {
	require.False(t, CarrierDial(context.Background()), "an ordinary dial is not a carrier dial")
	require.False(t, CarrierDial(nil), "a nil context must not panic") //nolint:staticcheck // SA1012: nil-safety is the assertion
	require.True(t, CarrierDial(WithCarrierDial(context.Background())))

	// The marker survives derivation, which is how it reaches the networker:
	// the visor wraps the dial ctx and then applies a timeout to it.
	ctx, cancel := context.WithCancel(WithCarrierDial(context.Background()))
	defer cancel()
	require.True(t, CarrierDial(ctx))
}

// A carrier dial is exempt from min_hops, since its destination terminates the session
// and hops hide nothing. It does not override an explicit per-dial mux.
func TestCarrierDialExemptFromMinHops(t *testing.T) {
	// stubRouter reports 1; wrap it so this one reports a privacy-configured 3.
	r := &SkywireNetworker{r: minHopsThree{}}

	require.False(t, r.directShortcutEligible(&router.DialOptions{}, false),
		"min_hops=3 keeps an ordinary dial out of the 0-hop shortcut")
	require.True(t, r.directShortcutEligible(&router.DialOptions{}, true),
		"a carrier dial takes the shortcut despite min_hops=3")
	require.False(t, r.directShortcutEligible(&router.DialOptions{MuxRoutes: 2}, true),
		"an explicit per-dial mux still forms a route group, carrier or not")
}

// minHopsThree is stubRouter with the one answer this test cares about
// changed: a visor configured for sender privacy.
type minHopsThree struct{ stubRouter }

func (minHopsThree) EffectiveMinHops(*router.DialOptions) uint16 { return 3 }
