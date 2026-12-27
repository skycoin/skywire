// Package clirpc cmd/skywire-cli/commands/rpc/transport_counts.go c4-vis-cli
package clirpc

import (
	"encoding/json"
	"fmt"
)

// TransportCountsURL lists each visor's transport counts, without transports to
// itself. The whole list at /all-transports is no longer served.
func TransportCountsURL(tpdBase string) string {
	return tpdBase + "/all-transports/per-key-stats?selfTransports=hide"
}

// TransportCountsByPK reads that body: public key to type to count, with the sum
// under "total".
func TransportCountsByPK(body string) (map[string]map[string]int, error) {
	var counts map[string]map[string]int
	if err := json.Unmarshal([]byte(body), &counts); err != nil {
		return nil, fmt.Errorf("parse transport counts: %w", err)
	}
	return counts, nil
}
