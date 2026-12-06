package ui2

import (
	"testing"

	"github.com/skycoin/skywire/pkg/app/appserver"
)

func TestAppLink(t *testing.T) {
	state := func(binary, otp string, status appserver.AppStatus, args ...string) *appserver.AppState {
		s := &appserver.AppState{Status: status, OTP: otp}
		s.Binary = binary
		s.Args = args
		return s
	}
	running := appserver.AppStatusRunning
	cases := []struct {
		state *appserver.AppState
		want  string
	}{
		{state("agent-server", "abc", running), "http://127.0.0.1:18090/#token=abc"},
		{state("agent-server", "abc", running, "-listen", "127.0.0.1:18100"), "http://127.0.0.1:18100/#token=abc"},
		{state("agent-server", "abc", running, "--listen=0.0.0.0:18101", "-listen-public"), "http://127.0.0.1:18101/#token=abc"},
		{state("agent-server", "abc", running, "-listen=192.168.1.5:18102", "-listen-public"), "http://192.168.1.5:18102/#token=abc"},
		{state("agent-server", "", running), ""},
		{state("agent-server", "abc", appserver.AppStatusStopped), ""},
	}
	for _, c := range cases {
		if got := AppLink("pk", "192.168.1.9", c.state); got != c.want {
			t.Errorf("%s %v: %q, want %q", c.state.Binary, c.state.Args, got, c.want)
		}
	}
}

// TestFunctionalAppLinkOfficialApps checks the links of the apps that
// getLink in node-apps-list.component.ts opens, with the args config gen
// writes for them.
func TestFunctionalAppLinkOfficialApps(t *testing.T) {
	state := func(name string, status appserver.AppStatus, args ...string) *appserver.AppState {
		s := &appserver.AppState{Status: status}
		s.Name, s.Binary, s.Args = name, "skywire", args
		return s
	}
	running, stopped := appserver.AppStatusRunning, appserver.AppStatusStopped
	cases := []struct {
		nodeIP string
		state  *appserver.AppState
		want   string
	}{
		{"192.168.1.9", state("skychat", running, "--addr", "127.0.0.1:8001", "--pair-enable"), "http://127.0.0.1:8001"},
		{"192.168.1.9", state("skychat", running, "app", "skychat", "--addr", "127.0.0.1:8002"), "http://127.0.0.1:8002"},
		{"192.168.1.9", state("skychat", appserver.AppStatusStarting), "http://127.0.0.1:8001"},
		{"192.168.1.9", state("skychat", running, "-addr", "*:8003"), "http://192.168.1.9:8003"},
		{"", state("skychat", running, "--addr=0.0.0.0:8004"), "http://127.0.0.1:8004"},
		{"192.168.1.9", state("skychat", running, "--portless", "--pair-enable"), "visors/pk/chat"},
		{"192.168.1.9", state("skychat", stopped, "--addr", "127.0.0.1:8001"), ""},
		{"192.168.1.9", state("skychat", appserver.AppStatusErrored), ""},
		{"192.168.1.9", state("vpn-client", stopped, "--dns", "1.1.1.1"), "visors/pk/vpn"},
		{"192.168.1.9", state("skydex-market", running, "--addr", ":8050"), "http://192.168.1.9:8050"},
		{"", state("skydex-market", running, "--addr", ":8050"), "http://127.0.0.1:8050"},
		{"192.168.1.9", state("skydex-client", running, "--addr", "localhost:9051", "--market-port", "8050"), "http://localhost:9051"},
		{"192.168.1.9", state("skydex-client", running), "http://192.168.1.9:8051"},
		{"192.168.1.9", state("skydex-client", stopped, "--addr", ":8051"), ""},
		{"192.168.1.9", state("skycoin-web", running, "--host", "127.0.0.1", "--port", "8002"), "http://127.0.0.1:8002"},
		{"192.168.1.9", state("skycoin-web", running, "skycoin", "web", "--port", "8002", "-w", "~/.skycoin/wallets"), "http://127.0.0.1:8002"},
		{"192.168.1.9", state("skycoin-web", running, "-H", "0.0.0.0", "-p", "8005"), "http://192.168.1.9:8005"},
		{"192.168.1.9", state("skycoin-web", running, "--no-listen"), "visors/pk/wallet"},
		{"192.168.1.9", state("skysocks", running), ""},
		{"192.168.1.9", state("mine", running, "-url", "https://example.org/ui"), "https://example.org/ui"},
		{"192.168.1.9", state("mine", running, "-url", "javascript:alert(1)"), ""},
	}
	for _, c := range cases {
		if got := AppLink("pk", c.nodeIP, c.state); got != c.want {
			t.Errorf("%s %v (node %q): %q, want %q", c.state.Name, c.state.Args, c.nodeIP, got, c.want)
		}
	}
}
