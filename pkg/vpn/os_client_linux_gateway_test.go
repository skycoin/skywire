//go:build linux && !android

package vpn

import (
	"net/netip"
	"os/exec"
	"strings"
	"testing"
)

func TestDefaultRouteGateway(t *testing.T) {
	table := "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
		"docker0\t000011AC\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0\n" +
		"wlan0\t00000000\t0100A8C0\t0003\t0\t0\t600\t00000000\t0\t0\t0\n" +
		"eno1\t00000000\t0101A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n" +
		"tun0\t00000000\t00000000\t0001\t0\t0\t0\t00000000\t0\t0\t0\n"
	gw, err := defaultRouteGateway(strings.NewReader(table))
	if err != nil || gw != netip.MustParseAddr("192.168.1.1") {
		t.Fatalf("got %v, %v, want 192.168.1.1, the lowest metric with a gateway", gw, err)
	}
	if _, err := defaultRouteGateway(strings.NewReader(table[:strings.Index(table, "wlan0")])); err != errCouldFindDefaultNetworkGateway {
		t.Fatalf("a table with no default route gave %v", err)
	}
}

// TestDefaultNetworkGatewayMatchesIPRoute checks this host's table against `ip r`.
func TestDefaultNetworkGatewayMatchesIPRoute(t *testing.T) {
	out, err := exec.Command("ip", "-4", "route", "show", "default").Output()
	if err != nil || len(strings.Fields(string(out))) < 3 {
		t.Skip("no ip command or no default route")
	}
	gw, err := DefaultNetworkGateway()
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Fields(string(out))[2]; gw.String() != want {
		t.Fatalf("got %v, ip route says %s", gw, want)
	}
}
