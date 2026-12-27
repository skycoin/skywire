// Package clirpc cmd/skywire-cli/commands/rpc/cxo_feed_map_test.go c4-vis-cli
package clirpc

import (
	"testing"

	"github.com/skycoin/skywire/deployment"
)

// TestCXOFeedForURLStats checks that the two tpd-stats aggregates map to CXO and that
// parameterized variants the publisher does not write do not.
func TestCXOFeedForURLStats(t *testing.T) {
	tpd := deployment.Prod.TransportDiscovery
	tpdDmsg := deployment.Prod.TransportDiscoveryDmsg

	cases := []struct {
		url       string
		wantFeed  string
		wantPath  string
		wantMatch bool
	}{
		{tpd + "/all-transports/stats", "tpd-stats", "network", true},
		{tpdDmsg + "/all-transports/stats", "tpd-stats", "network", true},
		{tpd + "/version", "tpd-stats", "versions", true},
		{tpdDmsg + "/version", "tpd-stats", "versions", true},
		// The endpoint's defaults, spelled out explicitly, still match.
		{tpd + "/version?on=all", "tpd-stats", "versions", true},
		{tpd + "/version?on=none", "tpd-stats", "versions", true},

		// Variants the publisher does not write must fall through to the
		// HTTP chain rather than be served a mismatched body.
		{tpd + "/all-transports/stats?selfTransports=hide", "", "", false},
		{tpd + "/version?on=true", "", "", false},
		{tpd + "/version?on=false", "", "", false},

		// The per-key rollup has its own feed, default table only.
		{tpd + "/all-transports/per-key-stats", "tpd-perkey", "keys", true},
		{tpdDmsg + "/all-transports/per-key-stats", "tpd-perkey", "keys", true},
		{tpd + "/all-transports/per-key-stats?selfTransports=hide", "", "", false},

		// And the sibling bulk endpoint keeps its own feed.
		{tpd + "/all-transports", "tpd-all-transports", "without-self", true},
	}

	for _, c := range cases {
		feed, path, ok := cxoFeedForURL(c.url)
		if ok != c.wantMatch || feed != c.wantFeed || path != c.wantPath {
			t.Errorf("cxoFeedForURL(%q) = (%q, %q, %v), want (%q, %q, %v)",
				c.url, feed, path, ok, c.wantFeed, c.wantPath, c.wantMatch)
		}
	}
}
