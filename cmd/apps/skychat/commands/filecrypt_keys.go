// Package commands cmd/apps/skychat/commands/filecrypt_keys.go c4-app-chat
//
// Group attachment keys come from the visor over RPC, or from the in-process --cxo-group
// session. They are not cached, so a retired key is never used after a rotation.
package commands

import (
	"fmt"
	"path/filepath"

	"github.com/skycoin/skywire/pkg/skychat/xfer"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// groupFileKeys resolves the seal and open keys for one attachment. A nil seal key with a nil
// error means a public group, whose files are sent and served unchanged.
func groupFileKeys(groupID, fileID string) (seal []byte, open [][]byte, err error) {
	if groupID == "" || fileID == "" {
		return nil, nil, fmt.Errorf("skychat: attachment keys: group id and file id required")
	}
	// Standalone first: when the app owns the session there is no visor to
	// ask, and asking would fail rather than fall through.
	if cxoGroupSess != nil && groupID == cxoGroup {
		return cxoGroupSess.FileKeys(fileID)
	}
	var res visorapi.GroupFileKeyResult
	if rErr := pairRPCCall("GroupFileKey", func(c visorapi.API) error {
		var cErr error
		res, cErr = c.GroupFileKey(visorapi.GroupFileKeyArgs{ID: groupID, FileID: fileID})
		return cErr
	}); rErr != nil {
		return nil, nil, fmt.Errorf("skychat: attachment keys: %w", rErr)
	}
	return res.Seal, res.Open, nil
}

// sealGroupAttachment writes the sealed container and returns false for a plaintext group. Any
// other failure is returned, so a group file is never sent in the clear by mistake.
func sealGroupAttachment(srcPath, dstPath, groupID, fileID, name string) (bool, error) {
	seal, _, err := groupFileKeys(groupID, fileID)
	if err != nil {
		return false, err
	}
	if len(seal) == 0 {
		return false, nil // plaintext group
	}
	if err := sealFileTo(srcPath, dstPath, groupID, fileID, name, seal); err != nil {
		return false, err
	}
	return true, nil
}

// storeGroupAttachment writes the copy this visor serves and re-sends, sealed or plain. Callers
// must propagate its error, or members could pull readable bytes.
func storeGroupAttachment(srcPath, groupID, fileID, name string) error {
	dir, err := downloadsDir()
	if err != nil {
		return err
	}
	dst := filepath.Join(dir, sentCopyName(xfer.Offer{ID: fileID, Name: name}))
	sealed, err := sealGroupAttachment(srcPath, dst, groupID, fileID, name)
	if err != nil {
		return fmt.Errorf("skychat: sealing %q for the group: %w", name, err)
	}
	if sealed {
		return nil
	}
	// Public group: no key exists, so the copy is stored as it is.
	if err := copyFile(srcPath, dst); err != nil {
		return fmt.Errorf("skychat: group attachment copy: %w", err)
	}
	return nil
}

// openAttachment returns a plaintext view of a downloads file, or errNotSealed to serve it from
// disk. Any other error means no key opens it, so it must not be served.
func openAttachment(path string) (*sealedFileReader, error) {
	hdr, err := sealedFileHeader(path)
	if err != nil {
		return nil, err // errNotSealed, or a genuinely broken header
	}
	_, open, err := groupFileKeys(hdr.GroupID, hdr.FileID)
	if err != nil {
		return nil, fmt.Errorf("skychat: attachment %s: %w", filepath.Base(path), err)
	}
	if len(open) == 0 {
		return nil, fmt.Errorf("skychat: attachment %s: group holds no key", filepath.Base(path))
	}
	return openSealedFile(path, open)
}
