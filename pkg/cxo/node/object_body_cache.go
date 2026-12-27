// Package node pkg/cxo/node/object_body_cache.go c2-net-cxo
package node

import (
	"sync"

	"github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cxo/node/msg"
)

// Large objects are encoded once and the body is shared by every requester, so send
// queues hold references instead of copies.
const (
	sharedObjectMinBytes = 64 << 10 // smaller objects are cheaper to encode than to track
	sharedObjectMaxBytes = 64 << 20 // total encoded bytes kept for reuse
)

type objectBodyCache struct {
	mu    sync.Mutex
	items map[cipher.SHA256][]byte
	order []cipher.SHA256 // insertion order, oldest first
	bytes int
}

// body returns the encoded msg.Object body for key, reusing a cached one.
func (oc *objectBodyCache) body(key cipher.SHA256, val []byte) []byte {
	if len(val) < sharedObjectMinBytes {
		return (&msg.Object{Value: val}).Encode()
	}
	oc.mu.Lock()
	if b, ok := oc.items[key]; ok {
		oc.mu.Unlock()
		return b
	}
	oc.mu.Unlock()

	b := (&msg.Object{Value: val}).Encode()

	oc.mu.Lock()
	defer oc.mu.Unlock()
	if prev, ok := oc.items[key]; ok {
		return prev // encoded concurrently; keep the first
	}
	if oc.items == nil {
		oc.items = make(map[cipher.SHA256][]byte)
	}
	oc.items[key] = b
	oc.order = append(oc.order, key)
	oc.bytes += len(b)
	for oc.bytes > sharedObjectMaxBytes && len(oc.order) > 1 {
		old := oc.order[0]
		oc.order = oc.order[1:]
		oc.bytes -= len(oc.items[old])
		delete(oc.items, old)
	}
	return b
}
