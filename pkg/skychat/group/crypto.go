// Package group pkg/skychat/group/crypto.go c3-app-chat
//
// AES-GCM envelope helpers for ModePrivate groups. A fresh random 12-byte nonce per message
// makes reuse under the shared key negligible.
package group

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"fmt"
)

// Encrypt returns ciphertext and nonce for a ModePrivate group, for the caller to set on
// the Message. It errors only on a wrong key length or RNG failure.
func Encrypt(key, plaintext []byte) (ciphertext, nonce []byte, err error) {
	if len(key) != 32 {
		return nil, nil, fmt.Errorf("group crypto: AES key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, fmt.Errorf("group crypto: aes.NewCipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, fmt.Errorf("group crypto: cipher.NewGCM: %w", err)
	}
	nonce = make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, fmt.Errorf("group crypto: nonce rand: %w", err)
	}
	ciphertext = gcm.Seal(nil, nonce, plaintext, nil)
	return ciphertext, nonce, nil
}

// Decrypt is the inverse of Encrypt. Show callers' users a generic "[decryption failed]",
// not the raw error, so the kind of failure does not leak.
func Decrypt(key, ciphertext, nonce []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("group crypto: AES key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("group crypto: aes.NewCipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("group crypto: cipher.NewGCM: %w", err)
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, fmt.Errorf("group crypto: nonce length: got %d want %d", len(nonce), gcm.NonceSize())
	}
	pt, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("group crypto: gcm.Open: %w", err)
	}
	return pt, nil
}
