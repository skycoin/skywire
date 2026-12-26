// Package dmsghttp pkg/dmsg/dmsghttp/recursion_guard.go c1-net-dmsg
//
// A discovery lookup made inside RoundTrip can re-enter it through dmsgfirst and overflow the
// stack. A context marker sends that one lookup over the plain HTTP fallback.
package dmsghttp

import (
	"context"
)

// recursionGuardKey is the (unexported) context key marking that the
// current goroutine is executing inside HTTPTransport.RoundTrip.
type recursionGuardKey struct{}

// WithRecursionGuard tags ctx so discovery clients below RoundTrip, such as dmsgfirst, do not
// re-enter the same transport.
func WithRecursionGuard(ctx context.Context) context.Context {
	return context.WithValue(ctx, recursionGuardKey{}, true)
}

// InsideTransport reports whether ctx carries the WithRecursionGuard tag. When true,
// dmsgfirst uses the plain HTTP fallback.
func InsideTransport(ctx context.Context) bool {
	v, _ := ctx.Value(recursionGuardKey{}).(bool)
	return v
}
