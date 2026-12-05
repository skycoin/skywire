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
		{state("skychat", "abc", running), ""},
	}
	for _, c := range cases {
		if got := AppLink(c.state); got != c.want {
			t.Errorf("%s %v: %q, want %q", c.state.Binary, c.state.Args, got, c.want)
		}
	}
}
