// Package rpcutil pkg/util/rpcutil/method_missing.go c0-com-util
package rpcutil

import "strings"

// MethodMissing reports whether err means that the other side is too old to
// know the RPC method.
func MethodMissing(err error) bool {
	if err == nil {
		return false
	}
	// A server with generated wiring knows methods only, and names the service.
	return strings.Contains(err.Error(), "can't find method") ||
		strings.Contains(err.Error(), "can't find service")
}
