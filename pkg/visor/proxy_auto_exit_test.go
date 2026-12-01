//go:build !js

package visor

import (
	"errors"
	"strings"
	"testing"

	"github.com/skycoin/skywire/pkg/cipher"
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

func TestProxyExitChosenByVisor(t *testing.T) {
	for _, c := range []struct {
		srv, auto string
		want      bool
	}{
		{"", "", false},
		{"", "k", false},
		{"k", "", false},
		{"k", "other", false},
		{"k", "k", true},
	} {
		if got := proxyExitChosenByVisor(c.srv, c.auto); got != c.want {
			t.Errorf("proxyExitChosenByVisor(%q, %q) = %v, want %v", c.srv, c.auto, got, c.want)
		}
	}
}

// TestProxyAutoExitMarker pins the auto and pin distinction across a restart:
// the visor's own pick is recorded so the next boot may replace it, and a key
// the operator sets afterwards clears the record, which makes it a pin.
func TestProxyAutoExitMarker(t *testing.T) {
	auto, _ := cipher.GenerateKeyPair()
	pin, _ := cipher.GenerateKeyPair()
	v := newProxyArgsVisor(t, []string{"app", "skysocks-client", "--addr", ":1080", "--reconnect"})

	if err := v.startSkysocksClient(auto.Hex(), true); err != ErrProcNotAvailable {
		t.Fatalf("startSkysocksClient = %v, want %v", err, ErrProcNotAvailable)
	}
	srv := argValue(v.conf.Launcher.Apps[0].Args, "--srv")
	if !proxyExitChosenByVisor(srv, v.conf.ProxyAutoExit()) {
		t.Fatalf("visor pick %s not recorded as its own (proxy_auto_exit %q)", srv, v.conf.ProxyAutoExit())
	}

	if err := v.StartSkysocksClient(pin.Hex()); err != ErrProcNotAvailable {
		t.Fatalf("StartSkysocksClient = %v, want %v", err, ErrProcNotAvailable)
	}
	srv = argValue(v.conf.Launcher.Apps[0].Args, "--srv")
	if srv != pin.Hex() || proxyExitChosenByVisor(srv, v.conf.ProxyAutoExit()) {
		t.Fatalf("operator key %s must be a pin (proxy_auto_exit %q)", srv, v.conf.ProxyAutoExit())
	}

	// The operator re-selecting the visor's old pick also makes it a pin.
	if err := v.startSkysocksClient(auto.Hex(), true); err != ErrProcNotAvailable {
		t.Fatal(err)
	}
	if err := v.StartSkysocksClient(auto.Hex()); err != ErrProcNotAvailable {
		t.Fatal(err)
	}
	if v.conf.ProxyAutoExit() != "" {
		t.Fatalf("operator start left proxy_auto_exit %q", v.conf.ProxyAutoExit())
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
