// Package clirpc cmd/skywire-cli/commands/rpc/root_test.go c4-vis-cli
package clirpc

import (
	"testing"
)

// TestIsUnderBase checks that sub-paths do not match base+suffix, which would alias
// /all-transports/per-key-stats onto /all-transports and poison the CXO cache.
func TestIsUnderBase(t *testing.T) {
	const (
		base   = "https://tpd.skywire.skycoin.com"
		suffix = "/all-transports"
	)
	cases := []struct {
		url  string
		want bool
	}{
		{base + suffix, true},                          // exact
		{base + suffix + "?selfTransports=true", true}, // query
		{base + suffix + "#frag", true},                // fragment
		{base + suffix + "/per-key-stats", false},      // sub-path — the bug
		{base + suffix + "/stats", false},              // sub-path — sibling
		{base + suffix + "extra", false},               // no boundary char
		{base + "/other", false},                       // unrelated path
		{"", false},                                    // empty
	}
	for _, c := range cases {
		if got := isUnderBase(c.url, base, suffix); got != c.want {
			t.Errorf("isUnderBase(%q,%q,%q) = %v, want %v", c.url, base, suffix, got, c.want)
		}
	}
	if isUnderBase("https://x/y", "", "/y") {
		t.Error("empty base must never match")
	}
}
