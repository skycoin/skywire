// Package appnet tests SkywireNetworker's routed fallback paths with a stub router whose
// dials fail.
package appnet

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/routing"
)

// stubRouter embeds a nil router.Router and overrides only what the networker calls, so
// any other call panics.
type stubRouter struct {
	router.Router
	err error
}

func (s stubRouter) DialRoutes(context.Context, cipher.PubKey, routing.Port, routing.Port, *router.DialOptions) (net.Conn, error) {
	return nil, s.err
}

// Returns 1 so these tests exercise the DialRoutes fallback, not min-hops. Without it
// the embedded nil router would panic here.
func (s stubRouter) EffectiveMinHops(*router.DialOptions) uint16 {
	return 1
}

func (s stubRouter) PingRoute(context.Context, cipher.PubKey, routing.Port, routing.Port, *router.DialOptions) (net.Conn, error) {
	return nil, s.err
}

func (s stubRouter) DialRoutesDatagram(context.Context, cipher.PubKey, routing.Port, routing.Port, *router.DialOptions) (net.Conn, *router.DatagramRouteGroup, error) {
	return nil, nil, s.err
}

func (s stubRouter) AcceptRoutes(context.Context) (net.Conn, error) {
	return nil, s.err
}

func stubNetworker(err error) *SkywireNetworker {
	r, _ := NewSkywireNetworker(logging.MustGetLogger("sn-router-test"), stubRouter{err: err}).(*SkywireNetworker)
	return r
}

func TestSkywireNetworker_DialRoutedFallback(t *testing.T) {
	r := stubNetworker(errors.New("dial routes failed"))
	pk, _ := cipher.GenerateKeyPair()
	addr := Addr{Net: TypeSkynet, PubKey: pk, Port: 5}

	// No AppDirectMux → tryDirectDial returns false; falls through to
	// DialRoutes, which errors.
	_, err := r.Dial(addr)
	require.Error(t, err)

	_, err = r.DialContext(context.Background(), addr)
	require.Error(t, err)
}

func TestSkywireNetworker_PingRoutedFallback(t *testing.T) {
	r := stubNetworker(errors.New("ping route failed"))
	pk, _ := cipher.GenerateKeyPair()
	addr := Addr{Net: TypeSkynet, PubKey: pk, Port: 5}

	_, err := r.Ping(pk, addr)
	require.Error(t, err)

	_, err = r.PingContext(context.Background(), pk, addr)
	require.Error(t, err)
}

func TestSkywireNetworker_DialPacketContext(t *testing.T) {
	r := stubNetworker(errors.New("datagram dial failed"))
	pk, _ := cipher.GenerateKeyPair()
	addr := Addr{Net: TypeSkynet, PubKey: pk, Port: 5}

	_, err := r.DialPacketContext(context.Background(), addr)
	require.Error(t, err)
}

func TestSkywireNetworker_ServeRouteGroupStops(t *testing.T) {
	// AcceptRoutes returns a net.ErrClosed-wrapped error → serveRouteGroup
	// recognizes the terminal condition and returns instead of looping.
	r := stubNetworker(ErrClosedConn)
	err := r.serveRouteGroup(context.Background())
	require.Error(t, err)
}

// TestSkywireNetworker_DirectShortcutEligible checks that only MuxRoutes==0 takes the
// direct shortcut, and that 1 or more forms a route group.
func TestSkywireNetworker_DirectShortcutEligible(t *testing.T) {
	r := stubNetworker(nil)
	cases := []struct {
		mux  int
		want bool
	}{
		{0, true},  // unset → fast path
		{1, false}, // explicit single route → route group
		{2, false}, // mux → route group
		{4, false},
	}
	for _, c := range cases {
		got := r.directShortcutEligible(&router.DialOptions{MuxRoutes: c.mux}, false)
		if got != c.want {
			t.Errorf("directShortcutEligible(MuxRoutes=%d) = %v, want %v", c.mux, got, c.want)
		}
	}
}

func TestSkywireNetworker_TryDirectDialNoMux(t *testing.T) {
	r := stubNetworker(nil)
	pk, _ := cipher.GenerateKeyPair()
	addr := Addr{Net: TypeSkynet, PubKey: pk, Port: 5}

	_, ok := r.tryDirectDial(addr, "app")
	require.False(t, ok)

	_, ok = r.tryDirectPingDial(addr, nil)
	require.False(t, ok)
}
