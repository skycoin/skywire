package visor

import (
	"testing"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// TestBrowseDefaultExit checks that an unnamed browse uses the skysocks-client's --srv and
// that the app is matched by name, not by listen address.
func TestBrowseDefaultExit(t *testing.T) {
	exit, _ := cipher.GenerateKeyPair()
	v := &Visor{conf: &visorconfig.V1{Launcher: &visorconfig.Launcher{}}}
	if _, ok := v.browseDefaultExit(); ok {
		t.Fatal("no apps configured: must report no exit")
	}
	v.conf.Launcher.Apps = []appserver.AppConfig{{
		Name: skyenv.SkysocksClientName,
		Args: []string{"app", "skysocks-client", "--srv", exit.Hex(), "--addr", skyenv.SkysocksClientAddr},
	}}
	got, ok := v.browseDefaultExit()
	if !ok || got != exit {
		t.Fatalf("browseDefaultExit = (%s,%v), want (%s,true)", got, ok, exit)
	}
	if v.GetSkysocksClientAddress() != exit.Hex() {
		t.Fatal("GetSkysocksClientAddress must find the skysocks-client by its app name")
	}
}
