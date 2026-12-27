// Package cliconfig cmd/skywire-cli/commands/config/gen_skychat_test.go c4-vis-cli
//
// Pins skychat's launch args. A wrong one breaks the CLI, doctor, browser and e2e access to
// the app with no build error, and nothing else asserts on them.
package cliconfig

import (
	"strings"
	"testing"
)

func join(args []string) string { return strings.Join(args, " ") }

// The default is a bound port, so internal skychat answers on the same address as external.
func TestSkychatInternalArgsBindTheConfiguredAddrByDefault(t *testing.T) {
	got := skychatInternalArgs("127.0.0.1:8001", false, false)
	if want := "--addr 127.0.0.1:8001"; join(got) != want {
		t.Fatalf("args = %q, want %q", join(got), want)
	}

	// The docker e2e configs need the all-interfaces form kept as is, not made loopback.
	got = skychatInternalArgs("*:8001", true, false)
	if want := "--addr *:8001 --pair-enable"; join(got) != want {
		t.Fatalf("args = %q, want %q", join(got), want)
	}
}

// --portless replaces the listener; it does not merely accompany it. An
// --addr left alongside it would be a lie about where the app is.
func TestSkychatInternalArgsPortlessDropsTheAddr(t *testing.T) {
	got := skychatInternalArgs("127.0.0.1:8001", false, true)
	if want := "--portless"; join(got) != want {
		t.Fatalf("args = %q, want %q", join(got), want)
	}
	if strings.Contains(join(got), "--addr") {
		t.Fatalf("portless args still carry an address: %q", join(got))
	}

	// Pairing is orthogonal to the listener: group chat needs the pair-RPC
	// channel whether or not anything is listening on TCP.
	got = skychatInternalArgs("127.0.0.1:8001", true, true)
	if want := "--portless --pair-enable"; join(got) != want {
		t.Fatalf("args = %q, want %q", join(got), want)
	}
}

// The external form keeps its "app skychat" prefix, being a command line, and otherwise
// matches the internal one.
func TestSkychatExternalArgsKeepTheAppPrefix(t *testing.T) {
	got := skychatExternalArgs("127.0.0.1:8001", true)
	if want := "app skychat --addr 127.0.0.1:8001 --pair-enable"; join(got) != want {
		t.Fatalf("args = %q, want %q", join(got), want)
	}
}
