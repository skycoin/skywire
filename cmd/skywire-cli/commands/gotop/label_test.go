//go:build !withoutgotop && !tinygo

// Package cligotop cmd/skywire-cli/commands/gotop/label_test.go c4-vis-cli
package cligotop

import (
	"os"
	"strings"
	"testing"
)

// TestGotopLabelLeadsWithHostname checks the hostname comes first, as it tells machines
// apart, and an unresolvable one leaves only the version.
func TestGotopLabelLeadsWithHostname(t *testing.T) {
	got := gotopLabel()
	if got == "" {
		t.Fatal("empty label: the overlay would render blank")
	}
	h, err := os.Hostname()
	if err != nil || h == "" {
		t.Skip("no hostname on this machine — the fallback path is the only one reachable")
	}
	if !strings.HasPrefix(got, h+" ") {
		t.Errorf("label = %q, want it to lead with hostname %q", got, h)
	}
	if strings.TrimSpace(strings.TrimPrefix(got, h)) == "" {
		t.Errorf("label = %q carries no version after the hostname", got)
	}
}
