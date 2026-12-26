// Package disc pkg/dmsg/disc/recursion.go c1-net-dmsg
package disc

import (
	"context"
	"errors"
	"strings"
)

// ErrCircularDiscovery is returned when a dmsg-addressed discovery is queried from inside
// its own dial, which would otherwise recurse until stack overflow.
var ErrCircularDiscovery = errors.New("dmsg disc: circular lookup — a dmsg-addressed discovery cannot be reached from inside its own dial")

// inFlightKey marks a context chain with a discovery request running. The context already
// travels through the dmsg RoundTrip and DialStream to the lookup.
type inFlightKey struct{}

// withRequestInFlight tags ctx as carrying a discovery request.
func withRequestInFlight(ctx context.Context) context.Context {
	return context.WithValue(ctx, inFlightKey{}, struct{}{})
}

// requestInFlight reports whether a discovery request is already running on
// this chain.
func requestInFlight(ctx context.Context) bool {
	return ctx.Value(inFlightKey{}) != nil
}

// overDmsg reports whether requests go over dmsg. Only these are refused, since a nested
// plain-HTTP lookup is the way out of the cycle.
func overDmsg(address string) bool {
	return strings.HasPrefix(strings.ToLower(address), "dmsg://")
}
