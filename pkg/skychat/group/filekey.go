// Package group pkg/skychat/group/filekey.go c3-app-chat
//
// Per-file keys for group attachments, HKDF-SHA256 of the group key bound to group and file
// ID. The app gets only these over RPC, so the group key never leaves the visor.
package group

import (
	"crypto/sha256"
	"fmt"
	"io"

	"golang.org/x/crypto/hkdf"
)

// fileKeyInfoPrefix domain-separates attachment keys. Change its version if the
// derivation changes.
const fileKeyInfoPrefix = "skychat-group-file-v1"

// deriveFileKey returns the 32-byte AEAD key for one attachment. It binds the group ID
// too, so a key is inert in another group even if a file ID repeats.
func deriveFileKey(groupKey []byte, groupID, fileID string) ([]byte, error) {
	if len(groupKey) != 32 {
		return nil, fmt.Errorf("group: file key: group key must be 32 bytes, got %d", len(groupKey))
	}
	if fileID == "" {
		return nil, fmt.Errorf("group: file key: empty file id")
	}
	info := make([]byte, 0, len(fileKeyInfoPrefix)+1+len(groupID)+1+len(fileID))
	info = append(info, fileKeyInfoPrefix...)
	info = append(info, '|')
	info = append(info, groupID...)
	info = append(info, '|')
	info = append(info, fileID...)

	out := make([]byte, 32)
	r := hkdf.New(sha256.New, groupKey, nil, info)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, fmt.Errorf("group: file key: hkdf: %w", err)
	}
	return out, nil
}

// FileKeys returns the key to seal a new attachment and the keys that may open one,
// current first. seal is nil for a plaintext group, so send the file as is.
func (r Record) FileKeys(fileID string) (seal []byte, open [][]byte, err error) {
	if !r.Encrypted() {
		return nil, nil, nil
	}
	keys := r.DecryptionKeys()
	if len(keys) == 0 {
		return nil, nil, errNoGroupKey
	}
	open = make([][]byte, 0, len(keys))
	for _, k := range keys {
		fk, dErr := deriveFileKey(k, r.ID, fileID)
		if dErr != nil {
			// A malformed ring entry must not take the whole set with it:
			// the key we actually need is probably one of the others.
			continue
		}
		open = append(open, fk)
	}
	if len(open) == 0 {
		return nil, nil, errNoGroupKey
	}
	// Derive seal from the current key, not open[0], so a change of ordering or a skipped key
	// cannot make it seal under a retired one.
	seal, err = deriveFileKey(r.AESKey, r.ID, fileID)
	if err != nil {
		return nil, nil, err
	}
	return seal, open, nil
}

// FileKeys resolves the attachment keys for a group this visor is in. A
// plaintext group yields a nil seal key and no error (see Record.FileKeys).
func (m *Manager) FileKeys(groupID, fileID string) (seal []byte, open [][]byte, epoch uint64, err error) {
	r, ok, err := m.store.Get(groupID)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("group: file keys: %w", err)
	}
	if !ok {
		return nil, nil, 0, fmt.Errorf("group: file keys: no record for %s", groupID)
	}
	seal, open, err = r.FileKeys(fileID)
	if err != nil {
		return nil, nil, 0, err
	}
	return seal, open, r.KeyEpoch, nil
}

// FileKeys is the live-session form, for the standalone chat app that owns
// its group session in-process instead of reaching a visor over RPC.
func (s *Session) FileKeys(fileID string) (seal []byte, open [][]byte, err error) {
	s.membersMu.RLock()
	defer s.membersMu.RUnlock()
	return s.cfg.Record.FileKeys(fileID)
}
