// Package group pkg/skychat/group/joincost.go c3-app-chat
//
// Anti-flood for joins. Keys are free, so a proof of work prices each identity and a token
// bucket bounds the rate. It is not Sybil resistance.
package group

import (
	"crypto/sha256"
	"encoding/binary"
	"math/bits"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// powDomain separates the proof's hash from other SHA-256 uses, so it cannot be replayed
// as a signature preimage.
const powDomain = "skychat:group-join-pow:v1"

// Difficulty bounds, in leading zero bits.
const (
	// DefaultJoinPoWBits is tens of milliseconds on one core. It is not zero, or only
	// operators who already knew would be protected.
	DefaultJoinPoWBits uint8 = 18

	// MaxJoinPoWBits caps any demanded difficulty, since it travels in attacker-supplied
	// invite text and could otherwise burn a joiner's CPU.
	MaxJoinPoWBits uint8 = 26
)

// joinPoWWindow is the allowed clock difference on a proof's timestamp, which stops
// precomputing proofs while allowing skew and solve time.
const joinPoWWindow = 10 * time.Minute

// JoinPoW is a solved proof of work carried by a join request.
type JoinPoW struct {
	// TSUnix is the timestamp the proof is bound to, in Unix seconds.
	// Inside the hash, so changing it invalidates the work.
	TSUnix int64 `json:"ts_unix"`

	// Nonce is the value the requester searched for.
	Nonce uint64 `json:"nonce"`

	// Bits is the difficulty the requester believes was asked. It is advisory and only logged,
	// as the verifier uses its own requirement.
	Bits uint8 `json:"bits"`
}

// joinPoWPreimage binds a proof to domain, group, requester and time, so it cannot be
// reused across groups or identities or mined in advance.
func joinPoWPreimage(groupID string, requester cipher.PubKey, tsUnix int64, nonce uint64) []byte {
	buf := make([]byte, 0, len(powDomain)+1+len(groupID)+1+33+8+8)
	buf = append(buf, powDomain...)
	buf = append(buf, '|')
	buf = append(buf, groupID...)
	buf = append(buf, '|')
	buf = append(buf, requester[:]...)
	var ts [8]byte
	binary.BigEndian.PutUint64(ts[:], uint64(tsUnix)) //nolint:gosec
	buf = append(buf, ts[:]...)
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], nonce)
	buf = append(buf, n[:]...)
	return buf
}

// leadingZeroBits counts the zero bits at the front of a digest.
func leadingZeroBits(sum [32]byte) uint8 {
	var n uint8
	for _, b := range sum {
		if b != 0 {
			return n + uint8(bits.LeadingZeros8(b)) //nolint:gosec
		}
		n += 8
	}
	return n
}

// joinPoWStrength returns how many leading zero bits a proof actually
// achieves.
func joinPoWStrength(groupID string, requester cipher.PubKey, p JoinPoW) uint8 {
	return leadingZeroBits(sha256.Sum256(joinPoWPreimage(groupID, requester, p.TSUnix, p.Nonce)))
}

// VerifyJoinPoW checks a proof against the current difficulty and returns why it failed.
// The requester PK must be the transport-authenticated one.
func VerifyJoinPoW(groupID string, requester cipher.PubKey, p JoinPoW, requiredBits uint8, now time.Time) (bool, string) {
	if requiredBits == 0 {
		return true, ""
	}
	if p.Nonce == 0 && p.TSUnix == 0 {
		return false, "no proof of work"
	}
	ts := time.Unix(p.TSUnix, 0)
	if d := now.Sub(ts); d > joinPoWWindow || d < -joinPoWWindow {
		// Stale or future-dated. Both are the same defect: work that was
		// not done for this moment.
		return false, "proof of work is outside the accepted time window"
	}
	if got := joinPoWStrength(groupID, requester, p); got < requiredBits {
		return false, "proof of work is too weak"
	}
	return true, ""
}

// SolveJoinPoW searches single-threaded for a nonce meeting bits until deadline, and
// reports whether it succeeded.
func SolveJoinPoW(groupID string, requester cipher.PubKey, bits uint8, at time.Time, deadline time.Time) (JoinPoW, bool) {
	if bits == 0 {
		return JoinPoW{}, true
	}
	if bits > MaxJoinPoWBits {
		bits = MaxJoinPoWBits
	}
	p := JoinPoW{TSUnix: at.Unix(), Bits: bits}
	// Start at 1: a zero nonce with a zero timestamp is the "no proof"
	// sentinel VerifyJoinPoW checks for.
	for nonce := uint64(1); ; nonce++ {
		p.Nonce = nonce
		if joinPoWStrength(groupID, requester, p) >= bits {
			return p, true
		}
		// Check the clock rarely — time.Now() costs more than the hash.
		if nonce%4096 == 0 && !deadline.IsZero() && time.Now().After(deadline) {
			return JoinPoW{}, false
		}
	}
}

// clampJoinPoWBits normalizes a difficulty from an untrusted source (an
// invite link, a challenge from another visor, an operator's typo).
func clampJoinPoWBits(b uint8) uint8 {
	if b > MaxJoinPoWBits {
		return MaxJoinPoWBits
	}
	return b
}

// --- rate limiting ---------------------------------------------------------

// Join-rate defaults. Only admissions and queue insertions spend a token, so honest
// re-asks never drain the bucket.
const (
	// DefaultJoinBurst is how many requests a group absorbs back to back, sized for a team
	// joining at once.
	DefaultJoinBurst = 10

	// DefaultJoinRefill is how long one token takes to return.
	DefaultJoinRefill = 10 * time.Minute

	// DefaultMaxPendingJoins caps the undecided queue. At the cap new requests are refused as
	// retryable, since evicting old ones would help an attacker.
	DefaultMaxPendingJoins = 64
)

// joinBucket is a per-group token bucket, in memory and per admin, since persisting it
// would make each cheap refusal cost a disk write.
type joinBucket struct {
	mu     sync.Mutex
	tokens map[string]float64
	last   map[string]time.Time
	burst  float64
	refill time.Duration
}

func newJoinBucket(burst int, refill time.Duration) *joinBucket {
	if burst <= 0 {
		burst = DefaultJoinBurst
	}
	if refill <= 0 {
		refill = DefaultJoinRefill
	}
	return &joinBucket{
		tokens: make(map[string]float64),
		last:   make(map[string]time.Time),
		burst:  float64(burst),
		refill: refill,
	}
}

// allow spends a token for id if one is available. Returns whether it was
// spent and, when it was not, how long until the next one.
func (b *joinBucket) allow(id string, now time.Time) (bool, time.Duration) {
	if b == nil {
		// A Manager built without a bucket must fail open, or the group would refuse everyone.
		return true, 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	last, seen := b.last[id]
	if !seen {
		// First contact: a full bucket, minus this request.
		b.tokens[id] = b.burst - 1
		b.last[id] = now
		return true, 0
	}
	// Refill for elapsed time, capped at burst.
	if elapsed := now.Sub(last); elapsed > 0 {
		b.tokens[id] += elapsed.Seconds() / b.refill.Seconds()
		if b.tokens[id] > b.burst {
			b.tokens[id] = b.burst
		}
		b.last[id] = now
	}
	if b.tokens[id] >= 1 {
		b.tokens[id]--
		return true, 0
	}
	missing := 1 - b.tokens[id]
	return false, time.Duration(missing * float64(b.refill))
}

// forget drops a group's bucket state. Called when a group is deleted so
// the map doesn't grow with dead IDs.
func (b *joinBucket) forget(id string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	delete(b.tokens, id)
	delete(b.last, id)
	b.mu.Unlock()
}
