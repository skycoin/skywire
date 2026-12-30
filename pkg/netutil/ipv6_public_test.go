package netutil

import (
	"net"
	"testing"
)

func TestIsPublicIPv6(t *testing.T) {
	for s, want := range map[string]bool{
		"2600:1f18::1": true, "2a01:4f8::2": true, "2001:4860:4860::8888": true,
		"fd00::1": false, "fe80::1": false, "::1": false, "::": false, "1.2.3.4": false,
		"2001:db8::1": false, "2002:101:101::1": false, "2001:0:1::1": false, "": false,
	} {
		if got := IsPublicIPv6(net.ParseIP(s)); got != want {
			t.Errorf("IsPublicIPv6(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestPublicIPv6Of(t *testing.T) {
	v4 := IfaceAddr{Name: "wlan0", IP: net.ParseIP("192.168.1.2")}
	wifi := IfaceAddr{Name: "wlan0", IP: net.ParseIP("2600::2")}
	vpn := IfaceAddr{Name: "tun0", IP: net.ParseIP("2600::3")}
	if got := publicIPv6Of([]IfaceAddr{v4, wifi}, AddrPolicy{}); got != "2600::2" {
		t.Errorf("got %q", got)
	}
	if got := publicIPv6Of([]IfaceAddr{v4, vpn}, AddrPolicy{}); got != "" {
		t.Errorf("a tunnel address was used: %q", got)
	}
}
