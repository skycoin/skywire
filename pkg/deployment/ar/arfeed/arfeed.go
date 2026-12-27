// Package arfeed pkg/deployment/ar/arfeed/arfeed.go c3-net-discovery
//
// Wire layout of the AR's CXO bindings feed, free of HTTP code so visors can import it.
// Two dense 16-wide levels from pk-hex[2:4] let Preview fetch one bucket by index.
package arfeed

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// Version is the bucket leaf's version byte. Bump it on any breaking change to the
// encoding or tree layout.
const Version = 1

// Levels is the depth of the bucket tree. Each level is named by one hex
// character of the peer's public key.
const Levels = 2

// Fanout is the children per level. registry.Refs has degree 16, so a level no wider is
// one Refs node and an indexed fetch costs one round-trip.
const Fanout = 16

// KeyOffset is the first hex character used for the path. It skips byte zero, which in a
// compressed secp256k1 key is always 0x02 or 0x03.
const KeyOffset = 2

// BucketCount is the number of buckets the publisher always materializes.
const BucketCount = 1 << (4 * Levels)

// ErrBadVersion is returned by DecodeBucket for an unknown version byte. It means the
// frame cannot be read, not that a retry would help.
var ErrBadVersion = errors.New("arfeed: unsupported bucket frame version")

// PeerBindings is one peer's AR bindings. Absent ones are omitted and field order is
// fixed, so unchanged content encodes to identical bytes.
type PeerBindings struct {
	STCPR *addrresolver.VisorData `json:"stcpr,omitempty"`
	SUDPH *addrresolver.VisorData `json:"sudph,omitempty"`
	QUIC  *addrresolver.VisorData `json:"squicr,omitempty"`
	WT    *addrresolver.VisorData `json:"swtr,omitempty"`
}

// Empty reports whether the record carries no binding at all, in which case
// the publisher drops the peer from its bucket.
func (b *PeerBindings) Empty() bool {
	return b == nil || (b.STCPR == nil && b.SUDPH == nil && b.QUIC == nil && b.WT == nil)
}

// Get returns the binding for one transport type, or nil.
func (b *PeerBindings) Get(t types.Type) *addrresolver.VisorData {
	if b == nil {
		return nil
	}
	switch types.NormalizeType(t) {
	case types.STCPR:
		return b.STCPR
	case types.SUDPH:
		return b.SUDPH
	case types.QUIC:
		return b.QUIC
	case types.WT:
		return b.WT
	default:
		return nil
	}
}

// Set installs the binding for one transport type; a nil value clears it.
// Reports whether the type was a bindable one.
func (b *PeerBindings) Set(t types.Type, v *addrresolver.VisorData) bool {
	switch types.NormalizeType(t) {
	case types.STCPR:
		b.STCPR = v
	case types.SUDPH:
		b.SUDPH = v
	case types.QUIC:
		b.QUIC = v
	case types.WT:
		b.WT = v
	default:
		return false
	}
	return true
}

// Segments returns the per-level names of pk's bucket, outermost first.
func Segments(pk cipher.PubKey) []string {
	h := pk.Hex()
	out := make([]string, Levels)
	for i := range Levels {
		out[i] = h[KeyOffset+i : KeyOffset+i+1]
	}
	return out
}

// Indices returns the child positions of pk's bucket. It relies on dense, name-sorted
// levels, and a malformed segment gives -1, which is a miss.
func Indices(pk cipher.PubKey) []int {
	segs := Segments(pk)
	out := make([]int, len(segs))
	for i, s := range segs {
		n, err := strconv.ParseUint(s, 16, 8)
		if err != nil {
			out[i] = -1
			continue
		}
		out[i] = int(n)
	}
	return out
}

// BucketPath returns the full tree path of pk's bucket, e.g. "a/3".
func BucketPath(pk cipher.PubKey) string {
	return strings.Join(Segments(pk), "/")
}

// BucketPathAt returns the path of the i'th bucket in the dense enumeration
// the publisher materializes, for 0 <= i < BucketCount.
func BucketPathAt(i int) string {
	segs := make([]string, Levels)
	for lvl := Levels - 1; lvl >= 0; lvl-- {
		segs[lvl] = fmt.Sprintf("%x", i%Fanout)
		i /= Fanout
	}
	return strings.Join(segs, "/")
}

// EncodeBucket encodes a bucket as version-framed gzipped JSON with sorted keys, so
// unchanged content gives identical bytes.
func EncodeBucket(peers map[cipher.PubKey]*PeerBindings) ([]byte, error) {
	pks := make([]string, 0, len(peers))
	idx := make(map[string]*PeerBindings, len(peers))
	for pk, b := range peers {
		if b.Empty() {
			continue
		}
		h := pk.Hex()
		pks = append(pks, h)
		idx[h] = b
	}
	slices.Sort(pks)

	payload := make([]byte, 0, 64+len(pks)*256)
	payload = append(payload, '{')
	for i, h := range pks {
		body, err := json.Marshal(idx[h])
		if err != nil {
			return nil, err
		}
		if i > 0 {
			payload = append(payload, ',')
		}
		payload = append(payload, '"')
		payload = append(payload, h...)
		payload = append(payload, '"', ':')
		payload = append(payload, body...)
	}
	payload = append(payload, '}')
	return cxoutils.FrameGzip(Version, payload), nil
}

// DecodeBucket parses a bucket leaf. An unknown version gives ErrBadVersion so readers
// fall back instead of misparsing.
func DecodeBucket(blob []byte) (map[string]*PeerBindings, error) {
	version, body, ok := cxoutils.UnframeGzip(blob)
	if !ok {
		return nil, errors.New("arfeed: empty bucket body")
	}
	if version != Version {
		return nil, fmt.Errorf("%w: got %d want %d", ErrBadVersion, version, Version)
	}
	out := make(map[string]*PeerBindings)
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	return out, nil
}
