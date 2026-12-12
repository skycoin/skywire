// Package pty pkg/pty/key_access.go c3-vis-pty
package pty

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/skycoin/skywire/pkg/cipher"
)

// KeyAccess limits what one whitelisted key may do on this host. A key
// without an entry keeps full access as the host's user.
type KeyAccess struct {
	PK cipher.PubKey
	// Root, when set, is the only folder the key may use: its file mount sees
	// this folder as /, and its shell and exec are refused, because a shell
	// can leave any folder.
	Root string
	// User, when set, is the account the key's shell, exec and file mount
	// run as. Only a visor running as root can switch to another user.
	User string
	// Users are other accounts a client may ask for with --remote-user.
	Users []string
	// refused is set for an entry that failed its check, so the key gets
	// nothing at all rather than more than the entry meant to give.
	refused bool
}

var (
	// errKeyAccessFilesOnly refuses a shell or exec to a key limited to a folder.
	errKeyAccessFilesOnly = errors.New("this key may only use files in its folder on this visor")
	// errKeyAccessRefused refuses every request of a key whose entry is invalid.
	errKeyAccessRefused = errors.New("this key's access entry on this visor is invalid")
)

// KeyAccessCheck returns the first problem in entries: a root that is not an
// absolute path, or a user this visor cannot run as.
func KeyAccessCheck(entries []KeyAccess) error {
	for _, entry := range entries {
		if err := keyAccessEntryCheck(entry); err != nil {
			return err
		}
	}
	return nil
}

func keyAccessEntryCheck(entry KeyAccess) error {
	if entry.Root != "" && !filepath.IsAbs(entry.Root) {
		return errors.New("pty key access root must be an absolute path: " + entry.Root)
	}
	for _, name := range append([]string{entry.User}, entry.Users...) {
		if name != "" && !RemoteUserNameValid(name) {
			return fmt.Errorf("pty key access user %q is not a valid user name", name)
		}
		if _, err := runAsResolve(name); err != nil {
			return err
		}
	}
	return nil
}

// KeyAccessSet replaces the per-key limits for every connection opened after
// the call. An invalid entry is kept as a refusal of its key, and the first
// such problem is returned.
func (h *Host) KeyAccessSet(entries []KeyAccess) error {
	var problem error
	byPK := make(map[cipher.PubKey]KeyAccess, len(entries))
	for _, entry := range entries {
		if err := keyAccessEntryCheck(entry); err != nil {
			entry.refused = true
			if problem == nil {
				problem = err
			}
		}
		byPK[entry.PK] = entry
	}
	h.keyAccessMu.Lock()
	h.keyAccess = byPK
	h.keyAccessMu.Unlock()
	return problem
}

// keyAccessOf returns the limits of pk, and false when it has none.
func (h *Host) keyAccessOf(pk cipher.PubKey) (KeyAccess, bool) {
	h.keyAccessMu.RLock()
	defer h.keyAccessMu.RUnlock()
	entry, found := h.keyAccess[pk]
	return entry, found
}

// keyAccessShellRefusal returns why pk may not have a shell or exec, or nil.
func (h *Host) keyAccessShellRefusal(pk cipher.PubKey) error {
	entry, found := h.keyAccessOf(pk)
	switch {
	case !found:
		return nil
	case entry.refused:
		return errKeyAccessRefused
	case entry.Root != "":
		return errKeyAccessFilesOnly
	}
	return nil
}

// keyRunAs returns the account pk's processes run as: nil for the visor's
// own user, or an error that refuses pk. requested is the user the client
// asked for, or "" for the key's default.
func (h *Host) keyRunAs(pk cipher.PubKey, requested string) (*runAs, error) {
	entry, found := h.keyAccessOf(pk)
	if found && entry.refused {
		return nil, errKeyAccessRefused
	}
	name := entry.User
	if requested != "" {
		if !RemoteUserNameValid(requested) || !keyAccessUserAllowed(entry, found, requested) {
			return nil, remoteUserRefusal(requested)
		}
		name = requested
	}
	return runAsResolve(name)
}
