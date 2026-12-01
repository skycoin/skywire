//go:build !js

package visor

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skyenv"
)

func TestProxyAutoExitReplace(t *testing.T) {
	const exit = "exit"
	for _, c := range []struct {
		name         string
		listed       []string
		verifyFailed bool
		want         bool
	}{
		{"relaying and listed", []string{"a", exit}, false, false},
		{"relaying, discovery query failed", nil, false, false},
		{"relaying but no longer listed", []string{"a", "b"}, false, true},
		{"probe failed while listed", []string{exit}, true, true},
		{"probe failed, discovery query failed", nil, true, true},
	} {
		if got := proxyAutoExitReplace(exit, c.listed, c.verifyFailed); got != c.want {
			t.Errorf("%s: proxyAutoExitReplace = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestProxyExitPinError(t *testing.T) {
	err := errors.New("route not found")
	msg := proxyExitPinError("pin", []string{"a"}, err)
	for _, want := range []string{"pinned proxy exit pin", "route not found", "not listed in service discovery", "set explicitly", "skywire cli proxy start"} {
		if !strings.Contains(msg, want) {
			t.Errorf("pin error %q lacks %q", msg, want)
		}
	}
	if strings.Contains(proxyExitPinError("pin", []string{"pin"}, err), "not listed") {
		t.Error("a listed pin must not be reported as unlisted")
	}
	if strings.Contains(proxyExitPinError("pin", nil, err), "not listed") {
		t.Error("a failed discovery query says nothing about the listing")
	}
}

func TestBrowseUsesOwnExit(t *testing.T) {
	for _, c := range []struct {
		proxy, url string
		want       bool
	}{
		{"socks5://vnet:4445", "https://ip.skycoin.com/", true},
		{"vnet:1080", "https://example.com/a?b", true},
		{"", "https://example.com/", true},
		{"socks5h://127.0.0.1:4445", "http://neverssl.com/", true},
		{"socks5://vnet:4445", "http://abc.dmsg/", false},
		{"socks5://vnet:4445", "http://abc.skynet:80/", false},
		{"socks5://vnet:4445", "http://8000.vnet/", false},
		{"socks5://vnet:4445", "http://localhost:8000/", false},
		{"socks5://203.0.113.5:1080", "https://example.com/", false},
	} {
		if got := browseUsesOwnExit(c.proxy, c.url); got != c.want {
			t.Errorf("browseUsesOwnExit(%q, %q) = %v, want %v", c.proxy, c.url, got, c.want)
		}
	}
}

func TestBrowseProxyDownText(t *testing.T) {
	err := errors.New("socks connect tcp vnet:4445->example.com:443: unknown error general SOCKS server failure")
	for _, c := range []struct {
		name          string
		exit          string
		chosenByVisor bool
		pinError      string
		want          string
	}{
		{"choosing", "", false, "", "choosing an exit"},
		{"auto exit down", "k", true, "", "will switch to a live exit"},
		{"pin not up yet", "k", false, "", "pinned exit k has not connected"},
		{"pin failed", "k", false, "pinned proxy exit k is not relaying", "pinned proxy exit k is not relaying"},
	} {
		got := browseProxyDownText(c.exit, c.chosenByVisor, c.pinError, err)
		if !strings.HasPrefix(got, "This visor's proxy is not connected") || !strings.Contains(got, "No site returned this error") {
			t.Errorf("%s: text %q does not say the proxy is down", c.name, got)
		}
		if !strings.Contains(got, c.want) || !strings.Contains(got, err.Error()) {
			t.Errorf("%s: text %q lacks %q or the cause", c.name, got, c.want)
		}
	}
}

func TestProxyAutoTakenOver(t *testing.T) {
	for _, c := range []struct {
		name                         string
		configured                   string
		running, expectRunning, want bool
	}{
		{"loop's own running client", "", true, true, false},
		{"loop left it stopped", "", false, false, false},
		{"operator set a key", "k", true, true, true},
		{"operator started it while stopped", "", true, false, true},
	} {
		if got := proxyAutoTakenOver(c.configured, c.running, c.expectRunning); got != c.want {
			t.Errorf("%s: proxyAutoTakenOver = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSkysocksClientArgsWithExit(t *testing.T) {
	conf := []string{"--addr", ":1080", "--reconnect", "--srv", "old"}
	got := skysocksClientArgsWithExit(conf, "new", nil)
	want := []string{"--addr", ":1080", "--reconnect", "--srv", "new"}
	if !slices.Equal(got, want) {
		t.Fatalf("args = %v, want %v", got, want)
	}
	if !slices.Equal(conf, []string{"--addr", ":1080", "--reconnect", "--srv", "old"}) {
		t.Fatalf("configured args were modified: %v", conf)
	}
	if got := skysocksClientArgsWithExit(nil, "k", nil); !slices.Equal(got, []string{"app", "skysocks-client", "--addr", skyenv.SkysocksClientAddr, "--srv", "k"}) {
		t.Fatalf("empty config args = %v", got)
	}
}

// TestProxyAutoExitNotPersisted pins that the visor's own pick never reaches
// the config, and that app state still reports it as the live exit.
func TestProxyAutoExitNotPersisted(t *testing.T) {
	exit, _ := cipher.GenerateKeyPair()
	v := newProxyArgsVisor(t, []string{"--addr", ":1080", "--reconnect"})
	if err := v.skysocksClientStartAuto(exit.Hex(), nil); err != ErrProcNotAvailable {
		t.Fatalf("skysocksClientStartAuto = %v, want %v", err, ErrProcNotAvailable)
	}
	if srv := argValue(v.conf.Launcher.Apps[0].Args, "--srv"); srv != "" {
		t.Fatalf("auto start wrote --srv %s to the config", srv)
	}

	v.proxyAutoExitSet(exit.Hex())
	cfgArgs := v.conf.Launcher.Apps[0].Args
	st := &appserver.AppState{AppConfig: appserver.AppConfig{Name: skyenv.SkysocksClientName, Args: cfgArgs}}
	v.annotatePinnedExit(st)
	if st.AutoExit != exit.Hex() || argValue(st.Args, "--srv") != exit.Hex() {
		t.Fatalf("app state auto_exit %q args %v, want exit %s", st.AutoExit, st.Args, exit.Hex())
	}
	if argValue(v.conf.Launcher.Apps[0].Args, "--srv") != "" {
		t.Fatal("annotating app state changed the config args")
	}
	if pk, ok := v.browseDefaultExit(); !ok || pk.Hex() != exit.Hex() {
		t.Fatalf("browseDefaultExit = %v %v, want the auto exit", pk, ok)
	}
}

// TestSkysocksClientApp pins that a browser visor's skysocks-client entry,
// whose args carry no binary token, still counts, so the auto-exit loop can
// stop it before rotating.
func TestSkysocksClientApp(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		want bool
	}{
		{"skysocks-client", []string{"--addr", ":1080", "--reconnect"}, true},
		{"proxy-2", []string{"app", "skysocks-client", "--srv", "k"}, true},
		{"skychat", []string{"--addr", ":8001"}, false},
	} {
		if got := skysocksClientApp(c.name, c.args); got != c.want {
			t.Errorf("skysocksClientApp(%q, %v) = %v, want %v", c.name, c.args, got, c.want)
		}
	}
}

func TestSkysocksClientArgsWithExitSpares(t *testing.T) {
	got := skysocksClientArgsWithExit([]string{"--addr", ":1080"}, "a", []string{"b", "c"})
	want := []string{"--addr", ":1080", "--spare-srv", "b,c", "--srv", "a"}
	if !slices.Equal(got, want) {
		t.Fatalf("args = %v, want %v", got, want)
	}
	// The operator's own spares are kept.
	got = skysocksClientArgsWithExit([]string{"--addr", ":1080", "--spare-srv", "x"}, "a", []string{"b"})
	want = []string{"--addr", ":1080", "--spare-srv", "x", "--srv", "a"}
	if !slices.Equal(got, want) {
		t.Fatalf("args = %v, want %v", got, want)
	}
}

func TestProxyAutoSpares(t *testing.T) {
	keys := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"}
	failed := map[string]time.Time{"c": time.Now(), "d": time.Now().Add(-2 * proxyExitRecheckInterval)}
	got := proxyAutoSpares(keys, "a", failed)
	want := []string{"b", "d", "e", "f", "g", "h", "i", "j"}
	if !slices.Equal(got, want) {
		t.Fatalf("spares = %v, want %v", got, want)
	}
}
