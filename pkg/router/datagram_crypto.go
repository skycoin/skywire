// Package router pkg/router/datagram_crypto.go c2-net-routing
//
// Per-datagram AEAD for DatagramRouteGroup (#2607), since stream Noise desyncs on loss.
// ChaCha20-Poly1305 (RFC 7539), 8-byte counter nonce, RFC 6479 replay window.

package router

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"

	"github.com/skycoin/skywire/pkg/cipher"
)

// Datagram AEAD wire constants. Public so Stage 4's MaxPayload
// computation can subtract the correct overhead.
const (
	// DatagramCounterSize is the on-wire counter prefix length.
	DatagramCounterSize = 8

	// DatagramTagSize is the Poly1305 authentication tag length.
	DatagramTagSize = chacha20poly1305.Overhead

	// DatagramOverhead is the per-datagram wire overhead, counter prefix plus auth tag.
	DatagramOverhead = DatagramCounterSize + DatagramTagSize

	// MaxDatagramPlaintext is the largest plaintext that fits one DatagramPacket after sealing.
	MaxDatagramPlaintext = MaxDatagramPayload - DatagramOverhead

	// DefaultRekeyTimeInterval is the time-based rekey trigger, 2 minutes as in WireGuard.
	DefaultRekeyTimeInterval = 2 * time.Minute

	// DefaultRekeyPacketLimit is the packet-count rekey trigger, well below the ChaCha 2^60
	// bound.
	DefaultRekeyPacketLimit uint64 = 1 << 32

	// replayWindowSize is the replay window in bits, as in WireGuard. RFC 6479 recommends 1024+.
	replayWindowSize = 2048

	// replayWindowWords is the underlying bitmap length in uint64s.
	replayWindowWords = replayWindowSize / 64
)

// Errors surfaced by DatagramCipher operations.
var (
	// ErrCounterExhausted is returned by Seal at the rekey limit. The caller should rekey and
	// retry.
	ErrCounterExhausted = errors.New("datagram-crypto: counter exhausted, rekey required")

	// ErrAEADAuth covers bad tag, out-of-window and replayed counters. They are not told apart,
	// so an attacker probing the window learns nothing.
	ErrAEADAuth = errors.New("datagram-crypto: auth failure")

	// ErrCiphertextTooShort is returned when the input to Open is
	// shorter than the minimum (counter prefix + tag).
	ErrCiphertextTooShort = errors.New("datagram-crypto: ciphertext shorter than overhead")

	// ErrPlaintextTooLong is returned when Seal's input exceeds
	// MaxDatagramPlaintext.
	ErrPlaintextTooLong = errors.New("datagram-crypto: plaintext exceeds MaxDatagramPlaintext")
)

// Role identifies which direction's subkey a cipher uses.
type Role uint8

const (
	// RoleInitiator is the side that dialed the route.
	RoleInitiator Role = iota
	// RoleResponder is the side that accepted the route.
	RoleResponder
)

// DatagramCipher is one direction's AEAD state, with a counter outbound or a replay window
// inbound. It is thread-safe.
type DatagramCipher struct {
	role    Role
	destPK  cipher.PubKey // for AAD binding on outbound; sender's PK on inbound
	aead    atomic.Pointer[cipherEpoch]
	rekeyMu sync.Mutex // serializes Rekey calls

	// The sender's next nonce, reset by rekey. Outbound only.
	outCounter atomic.Uint64 // atomic

	// Inbound replay window over the replayWindowSize counters up to top, guarded by inMu.
	inMu     sync.Mutex
	inWindow [replayWindowWords]uint64
	inTop    uint64
}

// cipherEpoch is the AEAD and rekey thresholds of one epoch, swapped atomically so in-flight
// Seal and Open see a consistent one.
type cipherEpoch struct {
	aead interface { // chacha20poly1305.New returns this shape
		Seal(dst, nonce, plaintext, additionalData []byte) []byte
		Open(dst, nonce, ciphertext, additionalData []byte) ([]byte, error)
	}
	openedAt    time.Time
	timeLimit   time.Duration
	packetLimit uint64
}

// NewDatagramCipher builds a cipher from a 32-byte master key, role and bind PK (destination
// outbound, sender inbound, used in AAD). Zero cfg values mean defaults.
func NewDatagramCipher(masterKey [32]byte, role Role, bindPK cipher.PubKey, cfg *DatagramCipherConfig) (*DatagramCipher, error) {
	dc := &DatagramCipher{role: role, destPK: bindPK}
	if err := dc.installEpoch(masterKey, cfg); err != nil {
		return nil, err
	}
	return dc, nil
}

// DatagramCipherConfig tunes the rekey thresholds. Zero values use
// the package defaults (2 min / 2^32 packets).
type DatagramCipherConfig struct {
	TimeLimit   time.Duration
	PacketLimit uint64
}

func (dc *DatagramCipher) installEpoch(masterKey [32]byte, cfg *DatagramCipherConfig) error {
	// HKDF-SHA256 gives a subkey per role, so the two directions never share a key.
	info := []byte("skywire-datagram-v1-init")
	if dc.role == RoleResponder {
		info = []byte("skywire-datagram-v1-resp")
	}
	h := hkdf.New(sha256.New, masterKey[:], nil, info)
	subkey := make([]byte, chacha20poly1305.KeySize)
	if _, err := io.ReadFull(h, subkey); err != nil {
		return fmt.Errorf("datagram-crypto: hkdf: %w", err)
	}
	aead, err := chacha20poly1305.New(subkey)
	if err != nil {
		return fmt.Errorf("datagram-crypto: new chacha: %w", err)
	}

	tl := DefaultRekeyTimeInterval
	pl := DefaultRekeyPacketLimit
	if cfg != nil {
		if cfg.TimeLimit > 0 {
			tl = cfg.TimeLimit
		}
		if cfg.PacketLimit > 0 {
			pl = cfg.PacketLimit
		}
	}

	dc.aead.Store(&cipherEpoch{
		aead:        aead,
		openedAt:    time.Now(),
		timeLimit:   tl,
		packetLimit: pl,
	})
	dc.outCounter.Store(0)
	dc.inMu.Lock()
	for i := range dc.inWindow {
		dc.inWindow[i] = 0
	}
	dc.inTop = 0
	dc.inMu.Unlock()
	return nil
}

// Rekey installs a new epoch, resetting the counter and replay window. Both sides must swap
// in lockstep, driven by the caller.
func (dc *DatagramCipher) Rekey(masterKey [32]byte, cfg *DatagramCipherConfig) error {
	dc.rekeyMu.Lock()
	defer dc.rekeyMu.Unlock()
	return dc.installEpoch(masterKey, cfg)
}

// NeedsRekey reports whether a time or packet trigger has fired. It does not change state.
func (dc *DatagramCipher) NeedsRekey() bool {
	ep := dc.aead.Load()
	if ep == nil {
		return false
	}
	if time.Since(ep.openedAt) >= ep.timeLimit {
		return true
	}
	if dc.outCounter.Load() >= ep.packetLimit {
		return true
	}
	return false
}

// MaxPlaintext returns the largest plaintext Seal accepts.
func (dc *DatagramCipher) MaxPlaintext() int {
	return MaxDatagramPlaintext
}

// Seal encrypts and returns [counter (8)][ciphertext+tag], with AAD from routeID and destPK.
// It returns ErrCounterExhausted at the rekey limit.
func (dc *DatagramCipher) Seal(routeID uint32, plaintext []byte) ([]byte, error) {
	if len(plaintext) > MaxDatagramPlaintext {
		return nil, ErrPlaintextTooLong
	}
	ep := dc.aead.Load()
	if ep == nil {
		return nil, errors.New("datagram-crypto: cipher uninitialised")
	}
	counter := dc.outCounter.Add(1) - 1 // first nonce = 0
	if counter >= ep.packetLimit {
		// Roll back — we didn't consume a counter the receiver
		// could ever observe.
		dc.outCounter.Add(^uint64(0))
		return nil, ErrCounterExhausted
	}

	var nonce [chacha20poly1305.NonceSize]byte
	binary.BigEndian.PutUint64(nonce[4:], counter)

	aad := makeAAD(routeID, dc.destPK)

	out := make([]byte, DatagramCounterSize, DatagramCounterSize+len(plaintext)+DatagramTagSize)
	binary.BigEndian.PutUint64(out, counter)
	out = ep.aead.Seal(out, nonce[:], plaintext, aad)
	return out, nil
}

// Open verifies and decrypts Seal's output and records the counter. Every failure is
// ErrAEADAuth, to leak no timing signal.
func (dc *DatagramCipher) Open(routeID uint32, sealed []byte) ([]byte, error) {
	if len(sealed) < DatagramOverhead {
		return nil, ErrCiphertextTooShort
	}
	ep := dc.aead.Load()
	if ep == nil {
		return nil, errors.New("datagram-crypto: cipher uninitialised")
	}

	counter := binary.BigEndian.Uint64(sealed[:DatagramCounterSize])
	ct := sealed[DatagramCounterSize:]

	// Cheap replay check first. The window is committed only after auth, so a forged packet
	// cannot poison it.
	if !dc.replayPrecheck(counter) {
		return nil, ErrAEADAuth
	}

	var nonce [chacha20poly1305.NonceSize]byte
	binary.BigEndian.PutUint64(nonce[4:], counter)
	aad := makeAAD(routeID, dc.destPK)

	pt, err := ep.aead.Open(nil, nonce[:], ct, aad)
	if err != nil {
		return nil, ErrAEADAuth
	}
	if !dc.replayCommit(counter) {
		// Lost a race with another goroutine that committed the
		// same counter first — treat as replay.
		return nil, ErrAEADAuth
	}
	return pt, nil
}

// replayPrecheck returns false for a too old or seen counter. Commit happens only after
// authentication.
func (dc *DatagramCipher) replayPrecheck(counter uint64) bool {
	dc.inMu.Lock()
	defer dc.inMu.Unlock()
	if counter+replayWindowSize <= dc.inTop {
		return false // beyond the trailing edge
	}
	if counter <= dc.inTop {
		// Inside the window — check the bit.
		word, bit := replayWindowPosition(dc.inTop - counter)
		return dc.inWindow[word]&bit == 0
	}
	return true // ahead of inTop — always fresh
}

// replayCommit marks the counter seen. It returns false if another goroutine got there
// first, so a datagram is not delivered twice.
func (dc *DatagramCipher) replayCommit(counter uint64) bool {
	dc.inMu.Lock()
	defer dc.inMu.Unlock()
	if counter > dc.inTop {
		shift := counter - dc.inTop
		if shift >= replayWindowSize {
			// Slide reset — far ahead of previous top.
			for i := range dc.inWindow {
				dc.inWindow[i] = 0
			}
		} else {
			// Shift the bitmap left by `shift` bits.
			shiftLeft(&dc.inWindow, uint(shift))
		}
		dc.inTop = counter
		word, bit := replayWindowPosition(0)
		dc.inWindow[word] |= bit
		return true
	}
	// counter <= dc.inTop and within window per precheck.
	word, bit := replayWindowPosition(dc.inTop - counter)
	if dc.inWindow[word]&bit != 0 {
		return false // raced
	}
	dc.inWindow[word] |= bit
	return true
}

// replayWindowPosition locates the counter that is offset behind the top. The
// top is bit 0 of the last word, and shiftLeft moves older ones up from there.
func replayWindowPosition(offset uint64) (word int, bit uint64) {
	return replayWindowWords - 1 - int(offset/64), uint64(1) << (offset % 64) //nolint:gosec
}

// shiftLeft shifts the bitmap left by n bits (n < replayWindowSize).
// Older counters move toward the top bit of word 0 and fall off there.
func shiftLeft(w *[replayWindowWords]uint64, n uint) {
	wordShift := n / 64
	bitShift := n % 64
	if wordShift > 0 {
		for i := range replayWindowWords {
			src := i + int(wordShift) //nolint:gosec // wordShift bounded by replayWindowWords (32) which fits in int
			if src < replayWindowWords {
				w[i] = w[src]
			} else {
				w[i] = 0
			}
		}
	}
	if bitShift > 0 {
		for i := range replayWindowWords - 1 {
			w[i] = (w[i] << bitShift) | (w[i+1] >> (64 - bitShift))
		}
		w[replayWindowWords-1] <<= bitShift
	}
}

// makeAAD builds the associated data, big-endian routeID then the 33-byte destPK.
func makeAAD(routeID uint32, destPK cipher.PubKey) []byte {
	out := make([]byte, 4+len(destPK))
	binary.BigEndian.PutUint32(out, routeID)
	copy(out[4:], destPK[:])
	return out
}
