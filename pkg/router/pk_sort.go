// Package router pkg/router/pk_sort.go c2-net-routing
package router

import (
	"bytes"

	"github.com/skycoin/skywire/pkg/cipher"
)

// pkLess orders public keys by raw bytes, the same order as String() but without allocating,
// for hot sort paths such as the route BFS.
func pkLess(a, b cipher.PubKey) bool { return bytes.Compare(a[:], b[:]) < 0 }
