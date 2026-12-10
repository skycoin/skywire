// Package disc pkg/dmsg/disc/entry_sign.go c1-net-dmsg
package disc

import (
	"github.com/skycoin/skywire/pkg/cipher"
)

// entrySignedPayload is the bytes an entry signature covers: the entry with
// no Signature and no PQBinding. The binding is signed on its own, and leaving
// it out keeps these bytes the same for parsers that predate it.
func entrySignedPayload(e *Entry) ([]byte, error) {
	entry := *e
	entry.Signature = ""
	entry.PQBinding = nil
	return signedPayload(entry)
}

// VerifySignature checks if the entry's signature matches its
// PubKey.
func (e *Entry) VerifySignature() error {
	// Get and parse signature.
	signature := cipher.Sig{}
	err := signature.UnmarshalText([]byte(e.Signature))
	if err != nil {
		return err
	}

	entryJSON, err := entrySignedPayload(e)
	if err != nil {
		return err
	}

	return cipher.VerifyPubKeySignedPayload(e.Static, signature, entryJSON)
}

// Sign signs the Entry with the provided SecKey.
func (e *Entry) Sign(sk cipher.SecKey) error {
	// Clear previous signature, in case there was any.
	e.Signature = ""

	entryJSON, err := entrySignedPayload(e)
	if err != nil {
		return err
	}

	sig, err := cipher.SignPayload(entryJSON, sk)
	if err != nil {
		return err
	}
	e.Signature = sig.Hex()
	return nil
}
