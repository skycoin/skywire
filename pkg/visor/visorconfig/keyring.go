// Package visorconfig pkg/visor/visorconfig/keyring.go c3-vis-core
package visorconfig

import (
	"github.com/skycoin/skywire/pkg/cipher"
)

// KeyRingTypeDeterministic is the only KeyRing.Type, keys derived from the visor secret key
// by a one-way HMAC chain.
const KeyRingTypeDeterministic = "deterministic"

// KeyEntry is one derived keypair with index and purpose label. It has no skycoin address,
// since it is a hypervisor identity, not a wallet.
type KeyEntry struct {
	Index     uint32 `json:"index"`
	Label     string `json:"label,omitempty"`
	PublicKey string `json:"public_key"`
	SecretKey string `json:"secret_key"`
}

// KeyRing holds keys derived one-way from the visor secret key (cipher.DeriveChildKey), so
// they need no backup and a leaked child cannot expose the visor key.
type KeyRing struct {
	Type      string     `json:"type"`
	NextIndex uint32     `json:"next_index"`
	Entries   []KeyEntry `json:"entries,omitempty"`
}

// deriveKeyEntry derives (read-only, no mutation) the entry for label+index from
// the visor secret key.
func (v1 *V1) deriveKeyEntry(label string, index uint32) (KeyEntry, error) {
	pk, sk, err := cipher.DeriveChildKey(v1.SK, label, index)
	if err != nil {
		return KeyEntry{}, err
	}
	return KeyEntry{
		Index:     index,
		Label:     label,
		PublicKey: pk.Hex(),
		SecretKey: sk.Hex(),
	}, nil
}

// DeriveKeyEntry derives the entry for label and index without changing the config, to
// regenerate a known key.
func (v1 *V1) DeriveKeyEntry(label string, index uint32) (KeyEntry, error) {
	v1.mu.RLock()
	defer v1.mu.RUnlock()
	return v1.deriveKeyEntry(label, index)
}

// MintKey derives the next entry (KeyRing.NextIndex), appends it and advances NextIndex. The
// caller persists with Flush().
func (v1 *V1) MintKey(label string) (KeyEntry, error) {
	v1.mu.Lock()
	defer v1.mu.Unlock()
	if v1.KeyRing == nil {
		v1.KeyRing = &KeyRing{Type: KeyRingTypeDeterministic}
	}
	entry, err := v1.deriveKeyEntry(label, v1.KeyRing.NextIndex)
	if err != nil {
		return KeyEntry{}, err
	}
	v1.KeyRing.Entries = append(v1.KeyRing.Entries, entry)
	v1.KeyRing.NextIndex++
	return entry, nil
}
