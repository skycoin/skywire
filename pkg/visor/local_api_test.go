package visor

import (
	"errors"
	"testing"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// stubAPI answers ErrProxyNotSupported from every method. The id field keeps it from being
// zero-size, since pointers to two zero-size values may compare equal.
type stubAPI struct {
	proxyDefaultAPI
	id int
}

// The suspend trio is on API but not on the generated stub this embeds.
func (*stubAPI) Suspend() error           { return ErrProxyNotSupported }
func (*stubAPI) Resume() error            { return ErrProxyNotSupported }
func (*stubAPI) Suspended() (bool, error) { return false, ErrProxyNotSupported }

func TestLocalAPIUnsetIsNil(t *testing.T) {
	t.Cleanup(func() { visorapi.RegisterLocalAPI(nil) })
	visorapi.RegisterLocalAPI(nil)

	if got := visorapi.LocalAPI(); got != nil {
		t.Fatalf("LocalAPI() = %v, want nil when no visor is registered", got)
	}
}

// The registered visor must be reachable, and reachable in a form whose Close
// cannot shut it down: skychat closes what it holds whenever it redials.
func TestLocalAPICloseDoesNotReachTheVisor(t *testing.T) {
	t.Cleanup(func() { visorapi.RegisterLocalAPI(nil) })
	visorapi.RegisterLocalAPI(&stubAPI{id: 1})

	api := visorapi.LocalAPI()
	if api == nil {
		t.Fatal("LocalAPI() = nil after registering")
	}
	if err := api.Close(); err != nil {
		t.Fatalf("Close() = %v, want nil — Close must not reach the visor", err)
	}
	// Everything else still goes through to it.
	if _, err := api.Health(); !errors.Is(err, ErrProxyNotSupported) {
		t.Fatalf("Health() = %v, want it forwarded to the registered visor", err)
	}
}

// Unregister is compare-and-clear: a visor finishing its shutdown after a
// replacement has registered must not take the live one out.
func TestUnregisterLocalAPIOnlyClearsItsOwn(t *testing.T) {
	t.Cleanup(func() { visorapi.RegisterLocalAPI(nil) })

	first, second := &stubAPI{id: 1}, &stubAPI{id: 2}
	visorapi.RegisterLocalAPI(first)
	visorapi.RegisterLocalAPI(second)

	visorapi.UnregisterLocalAPI(first)
	if visorapi.LocalAPI() == nil {
		t.Fatal("the replacement was cleared by the outgoing visor's unregister")
	}

	visorapi.UnregisterLocalAPI(second)
	if got := visorapi.LocalAPI(); got != nil {
		t.Fatalf("LocalAPI() = %v, want nil after the current visor unregistered", got)
	}
}
