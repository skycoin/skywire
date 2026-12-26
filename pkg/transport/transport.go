// Package transport pkg/transport/transport.go c2-net-transport
// operations.
package transport

import (
	"bytes"
	"crypto/sha256"
	"hash"
	"sync"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// MakeTransportID returns the same UUID for a pair of keys and type, whichever order the keys
// are in.
func MakeTransportID(keyA, keyB cipher.PubKey, netType types.Type) uuid.UUID {
	tpType := string(netType)
	keys := SortEdges(keyA, keyB)
	if len(tpType) > 32 {
		data := make([]byte, 0, 33*2+len(tpType))
		data = append(append(append(data, keys[0][:]...), keys[1][:]...), tpType...)
		return uuid.NewHash(sha256.New(), uuid.UUID{}, data, 0)
	}
	// uuid.NewHash(sha256.New(), uuid.UUID{}, keys ‖ type, 0) with pooled
	// buffers, since TinyGo heap allocates Sum256's state on every call.
	t := tpIDPool.Get().(*tpIDHasher)
	i := 16
	i += copy(t.buf[i:], keys[0][:])
	i += copy(t.buf[i:], keys[1][:])
	i += copy(t.buf[i:], tpType)
	t.h.Reset()
	t.h.Write(t.buf[:i]) //nolint:errcheck
	t.h.Sum(t.sum[:0])
	var id uuid.UUID
	copy(id[:], t.sum[:])
	tpIDPool.Put(t)
	id[6] &= 0x0f
	id[8] = (id[8] & 0x3f) | 0x80
	return id
}

// tpIDHasher holds MakeTransportID's state. buf[:16] stays zero, the
// all-zero namespace UUID.
type tpIDHasher struct {
	h   hash.Hash
	buf [16 + 33*2 + 32]byte
	sum [sha256.Size]byte
}

var tpIDPool = sync.Pool{New: func() any { return &tpIDHasher{h: sha256.New()} }}

// SortEdges sorts keys so that least-significant comes first
func SortEdges(keyA, keyB cipher.PubKey) [2]cipher.PubKey {
	if bytes.Compare(keyA[:], keyB[:]) < 0 {
		return [2]cipher.PubKey{keyA, keyB}
	}
	return [2]cipher.PubKey{keyB, keyA}
}

// TypeFromTransportID finds the type by replaying MakeTransportID over types.Known() and
// legacy names, as TPIDs are hashes. Returns "" if none.
func TypeFromTransportID(tpID uuid.UUID, keyA, keyB cipher.PubKey) types.Type {
	for _, t := range types.Known() {
		if MakeTransportID(keyA, keyB, t) == tpID {
			return t
		}
	}
	// Legacy wire names produce distinct IDs; normalize back to canonical so
	// callers see a stable type regardless of which name created the transport.
	for _, t := range []types.Type{types.QUICLegacy, types.QUICLegacy2, types.WSLegacy, types.WTLegacy} {
		if MakeTransportID(keyA, keyB, t) == tpID {
			return types.NormalizeType(t)
		}
	}
	return ""
}
