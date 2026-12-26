// Package noise pkg/dmsg/noise/noise.go c1-net-dmsg
package noise

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/flynn/noise"
	"golang.org/x/crypto/hkdf"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

var noiseLogger = logging.MustGetLogger("noise")

// errClassicalOnly refuses a handshake without the ML-KEM secret, since PQ negotiation is not
// authenticated and a MITM could strip it. Visors since v1.3.80 do the hybrid.
var errClassicalOnly = errors.New("noise: the peer negotiated a classical-only handshake; post-quantum is required (the peer needs skywire v1.3.80 or later)")

// ErrInvalidCipherText occurs when a ciphertext is received which is too short in size.
var ErrInvalidCipherText = errors.New("noise decrypt unsafe: ciphertext cannot be less than 8 bytes")

// nonceSize is the noise cipher state's nonce size in bytes.
const nonceSize = 8

// tagSize is the AEAD tag length of both noise ciphers, ChaChaPoly and AESGCM.
const tagSize = 16

// Config hold noise parameters.
type Config struct {
	LocalPK   cipher.PubKey // Local instance static public key.
	LocalSK   cipher.SecKey // Local instance static secret key.
	RemotePK  cipher.PubKey // Remote instance static public key.
	Initiator bool          // Whether the local instance initiates the connection.
}

// Noise handles the handshake and the frame's cryptography.
// All operations on Noise are not guaranteed to be thread-safe.
type Noise struct {
	pk   cipher.PubKey
	sk   cipher.SecKey
	init bool

	pattern noise.HandshakePattern
	hs      *noise.HandshakeState
	enc     *noise.CipherState
	dec     *noise.CipherState

	encNonce uint64 // increment after encryption
	decNonce uint64 // expect increment with each subsequent packet

	// The ML-KEM-768 hybrid is required, and a peer that does not reciprocate is refused. See
	// docs/design/pq-hybrid-noise-handshake.md.
	suite      noise.CipherSuite // retained to rebuild CipherStates for the hybrid re-key
	pqInit     *pqInitiator      // initiator's ephemeral ML-KEM keys (lazily generated)
	pqSendData []byte            // PQ payload queued for the next handshake message
	pqSecret   []byte            // derived ML-KEM shared secret, once available
	pqActive   bool              // true once the hybrid key has been mixed in
}

// PQActive reports whether the ML-KEM secret was mixed into the transport keys.
func (ns *Noise) PQActive() bool { return ns.pqActive }

// New creates a Noise with the given handshake pattern and the Secp256k1 curve.
func New(pattern noise.HandshakePattern, config Config) (*Noise, error) {
	dh := Secp256k1{staticSK: config.LocalSK[:]}
	if !config.RemotePK.Null() {
		dh.peerStatic = config.RemotePK[:]
	}
	suite := noise.NewCipherSuite(dh, cipherChaChaPoly, noise.HashSHA256)
	nc := noise.Config{
		CipherSuite: suite,
		Random:      rand.Reader,
		Pattern:     pattern,
		Initiator:   config.Initiator,
		StaticKeypair: noise.DHKey{
			Public:  config.LocalPK[:],
			Private: config.LocalSK[:],
		},
	}
	if !config.RemotePK.Null() {
		nc.PeerStatic = config.RemotePK[:]
	}

	hs, err := noise.NewHandshakeState(nc)
	if err != nil {
		return nil, err
	}
	return &Noise{
		pk:      config.LocalPK,
		sk:      config.LocalSK,
		init:    config.Initiator,
		pattern: pattern,
		hs:      hs,
		suite:   suite,
	}, nil
}

// KKAndSecp256k1 creates a Noise with the KK pattern and Secp256k1.
func KKAndSecp256k1(config Config) (*Noise, error) {
	return New(noise.HandshakeKK, config)
}

// XKAndSecp256k1 creates a Noise with the XK pattern and Secp256k1.
func XKAndSecp256k1(config Config) (*Noise, error) {
	return New(noise.HandshakeXK, config)
}

// GetEncNonce returns underlying encNonce.
func (ns *Noise) GetEncNonce() uint64 {
	return ns.encNonce
}

// GetDecNonce returns underlying decNonce.
func (ns *Noise) GetDecNonce() uint64 {
	return ns.decNonce
}

// MakeHandshakeMessage generates the next handshake message. Its payload carries the ML-KEM
// public key or ciphertext (see pqOfferPayload).
func (ns *Noise) MakeHandshakeMessage() (res []byte, err error) {
	payload := ns.pqOfferPayload()
	if ns.hs.MessageIndex() < len(ns.pattern.Messages)-1 {
		res, _, _, err = ns.hs.WriteMessage(nil, payload)
		return
	}

	res, ns.dec, ns.enc, err = ns.hs.WriteMessage(nil, payload)
	if err == nil {
		err = ns.applyHybrid()
	}
	return res, err
}

// ProcessHandshakeMessage processes a received handshake message and appends the payload.
func (ns *Noise) ProcessHandshakeMessage(msg []byte) (err error) {
	if ns.hs.MessageIndex() < len(ns.pattern.Messages)-1 {
		var payload []byte
		payload, _, _, err = ns.hs.ReadMessage(nil, msg)
		if err == nil {
			ns.pqHandlePeerPayload(payload)
		}
		return
	}

	var payload []byte
	payload, ns.enc, ns.dec, err = ns.hs.ReadMessage(nil, msg)
	if err == nil {
		ns.pqHandlePeerPayload(payload)
		err = ns.applyHybrid()
	}
	return err
}

// pqOfferPayload returns the ML-KEM public key or ciphertext for the next message, or nil. If
// keygen fails nothing is offered and applyHybrid refuses the handshake.
func (ns *Noise) pqOfferPayload() []byte {
	if ns.init && ns.pqInit == nil && ns.pqSecret == nil {
		k, err := newPQInitiator()
		if err != nil {
			noiseLogger.WithError(err).
				Warn("post-quantum keygen failed; the handshake will be refused")
			return nil
		}
		ns.pqInit = k
		return k.PublicKey
	}
	if ns.pqSendData != nil {
		out := ns.pqSendData
		ns.pqSendData = nil
		return out
	}
	return nil
}

// pqHandlePeerPayload encapsulates or decapsulates the peer's ML-KEM payload. A bad payload
// leaves PQ off, and applyHybrid refuses the handshake.
func (ns *Noise) pqHandlePeerPayload(payload []byte) {
	if len(payload) == 0 || ns.pqSecret != nil {
		return
	}
	switch {
	case !ns.init && len(payload) == pqPublicKeySize:
		ct, ss, err := pqEncapsulate(payload)
		if err == nil {
			ns.pqSecret = ss
			ns.pqSendData = ct
		}
	case ns.init && ns.pqInit != nil && len(payload) == pqCiphertextSize:
		if ss, err := ns.pqInit.decapsulate(payload); err == nil {
			ns.pqSecret = ss
		}
	}
}

// applyHybrid mixes the ML-KEM secret, bound to the handshake transcript, into the transport
// CipherStates. It is a no-op without PQ, and the external nonce is unchanged.
func (ns *Noise) applyHybrid() error {
	// Drop the ephemeral ML-KEM key on return, after the downgrade check, so memory cannot be
	// used to recompute the PQ secret.
	if ns.enc != nil && ns.dec != nil {
		defer func() { ns.pqInit = nil }()
	}
	if ns.pqSecret == nil || ns.enc == nil || ns.dec == nil {
		// No ML-KEM secret means an old peer or a MITM stripping it, so refuse.
		if ns.enc != nil && ns.dec != nil {
			// Handshake completed classical-only, in either role: refused.
			return errClassicalOnly
		}
		return nil
	}
	cb := ns.hs.ChannelBinding()
	encKey := ns.enc.UnsafeKey()
	decKey := ns.dec.UnsafeKey()
	newEnc, err := combineHybridKey(encKey[:], ns.pqSecret, cb, 32)
	if err != nil {
		return err
	}
	newDec, err := combineHybridKey(decKey[:], ns.pqSecret, cb, 32)
	if err != nil {
		return err
	}
	var ek, dk [32]byte
	copy(ek[:], newEnc)
	copy(dk[:], newDec)
	ns.enc = noise.UnsafeNewCipherState(ns.suite, ek, 0)
	ns.dec = noise.UnsafeNewCipherState(ns.suite, dk, 0)
	ns.pqActive = true
	// Best-effort wipe of the shared secret; it's no longer needed.
	for i := range ns.pqSecret {
		ns.pqSecret[i] = 0
	}
	ns.pqSecret = nil
	return nil
}

// HandshakeFinished indicate whether handshake was completed.
func (ns *Noise) HandshakeFinished() bool {
	return ns.hs.MessageIndex() == len(ns.pattern.Messages)
}

// WriterTurn reports whether the next handshake message is ours to write. Check it before
// MakeHandshakeMessage. It is false once the handshake is done.
func (ns *Noise) WriterTurn() bool {
	if ns.HandshakeFinished() {
		return false
	}
	even := ns.hs.MessageIndex()%2 == 0
	if ns.init {
		return even
	}
	return !even
}

// ChannelBinding returns the handshake hash. It comes from public bytes, so it identifies the
// session but must never be used as a key. Use ExportKey.
func (ns *Noise) ChannelBinding() []byte {
	return ns.hs.ChannelBinding()
}

// errExportBeforeHandshake is returned by ExportKey before the handshake ends.
var errExportBeforeHandshake = errors.New("noise: key export before the handshake finished")

// ExportKey derives a 32 byte secret per label, equal on both peers, from the transport keys
// in initiator-responder order, salted with the handshake hash (RFC 5869).
func (ns *Noise) ExportKey(label string) ([32]byte, error) {
	var out [32]byte
	if !ns.HandshakeFinished() || ns.enc == nil || ns.dec == nil {
		return out, errExportBeforeHandshake
	}
	initToResp, respToInit := ns.enc.UnsafeKey(), ns.dec.UnsafeKey()
	if !ns.init {
		initToResp, respToInit = respToInit, initToResp
	}
	secret := append(initToResp[:], respToInit[:]...)
	h := hkdf.New(sha256.New, secret, ns.hs.ChannelBinding(), []byte(label))
	_, err := io.ReadFull(h, out[:])
	return out, err
}

// LocalStatic returns the local static public key.
func (ns *Noise) LocalStatic() cipher.PubKey {
	return ns.pk
}

// RemoteStatic returns the remote static public key.
// Returns an empty public key if the peer static key is invalid.
func (ns *Noise) RemoteStatic() cipher.PubKey {
	raw := ns.hs.PeerStatic()
	if len(raw) != len(cipher.PubKey{}) {
		return cipher.PubKey{}
	}
	var pk cipher.PubKey
	copy(pk[:], raw)
	return pk
}

// EncryptUnsafe encrypts plaintext without interlocking, should only
// be used with external lock.
func (ns *Noise) EncryptUnsafe(plaintext []byte) []byte {
	return ns.encryptAppend(make([]byte, 0, nonceSize+len(plaintext)+tagSize), plaintext)
}

// encryptAppend appends the nonce and ciphertext of plaintext to dst. It must
// be used with an external lock, like EncryptUnsafe.
func (ns *Noise) encryptAppend(dst, plaintext []byte) []byte {
	ns.encNonce++
	dst = binary.BigEndian.AppendUint64(dst, ns.encNonce)
	return ns.enc.Cipher().Encrypt(dst, ns.encNonce, nil, plaintext)
}

// DecryptUnsafe decrypts ciphertext without interlocking, should only
// be used with external lock.
func (ns *Noise) DecryptUnsafe(ciphertext []byte) ([]byte, error) {
	return ns.decryptAppend(nil, ciphertext)
}

// decryptAppend appends the plaintext of ciphertext to dst. It must be used
// with an external lock, like DecryptUnsafe.
func (ns *Noise) decryptAppend(dst, ciphertext []byte) ([]byte, error) {
	if len(ciphertext) < nonceSize {
		return nil, ErrInvalidCipherText
	}
	recvSeq := binary.BigEndian.Uint64(ciphertext[:nonceSize])
	if recvSeq <= ns.decNonce {
		return nil, fmt.Errorf("received decryption nonce (%d) is not larger than previous (%d)", recvSeq, ns.decNonce)
	}
	ns.decNonce = recvSeq
	return ns.dec.Cipher().Decrypt(dst, recvSeq, nil, ciphertext[nonceSize:])
}

// SealWithNonce encrypts with the caller's nonce, which must be unique per key. The nonce is
// not prepended and encNonce is untouched. Returns nil before the handshake is done.
func (ns *Noise) SealWithNonce(nonce uint64, plaintext []byte) []byte {
	if ns.enc == nil {
		return nil
	}
	return ns.enc.Cipher().Encrypt(nil, nonce, nil, plaintext)
}

// OpenWithNonce decrypts a SealWithNonce frame in any order, leaving decNonce alone. It does
// not check replay, which the reorder buffer must handle.
func (ns *Noise) OpenWithNonce(nonce uint64, ciphertext []byte) ([]byte, error) {
	if ns.dec == nil {
		return nil, ErrInvalidCipherText
	}
	return ns.dec.Cipher().Decrypt(nil, nonce, nil, ciphertext)
}

// NonceMap is a map of used nonces.
// Deprecated: Use NonceWindow instead for bounded memory usage.
type NonceMap map[uint64]struct{}

// DecryptWithNonceMap is equivalent to DecryptNonce, instead it uses NonceMap to track nonces instead of a counter.
// Deprecated: Use DecryptWithNonceWindow instead.
func (ns *Noise) DecryptWithNonceMap(nm NonceMap, ciphertext []byte) ([]byte, error) {
	if len(ciphertext) < nonceSize {
		return nil, ErrInvalidCipherText
	}
	recvSeq := binary.BigEndian.Uint64(ciphertext[:nonceSize])
	if _, ok := nm[recvSeq]; ok {
		return nil, fmt.Errorf("received decryption nonce (%d) is repeated", recvSeq)
	}
	plaintext, err := ns.dec.Cipher().Decrypt(nil, recvSeq, nil, ciphertext[nonceSize:])
	if err != nil {
		return nil, err
	}
	nm[recvSeq] = struct{}{}
	return plaintext, nil
}

// DecryptWithNonceWindow decrypts using a sliding nonce window, so memory stays bounded by
// NonceWindowSize.
func (ns *Noise) DecryptWithNonceWindow(nw *NonceWindow, ciphertext []byte) ([]byte, error) {
	if len(ciphertext) < nonceSize {
		return nil, ErrInvalidCipherText
	}
	recvSeq := binary.BigEndian.Uint64(ciphertext[:nonceSize])
	if err := nw.Check(recvSeq); err != nil {
		return nil, err
	}
	plaintext, err := ns.dec.Cipher().Decrypt(nil, recvSeq, nil, ciphertext[nonceSize:])
	if err != nil {
		return nil, err
	}
	return plaintext, nil
}
