// Package pty pkg/pty/rsync_subsystem.go c3-vis-pty
package pty

import (
	"context"
	"errors"
	"net"
	"net/url"
	"path"
	"strings"

	"github.com/skycoin/skywire/pkg/logging"
)

// errRsyncChildMissing refuses rsync when no child command is set.
var errRsyncChildMissing = errors.New("this visor has no command to serve rsync")

// RsyncChildCommandSet sets the command that serves one rsync stream on its
// stdin and stdout. The host always uses it, so the visor itself holds no
// rsync code, and adds --root when the key has a folder.
func (h *Host) RsyncChildCommandSet(argv []string) {
	h.keyAccessMu.Lock()
	h.rsyncChildArgv = append([]string(nil), argv...)
	h.keyAccessMu.Unlock()
}

func (h *Host) rsyncChildCommand() []string {
	h.keyAccessMu.RLock()
	defer h.keyAccessMu.RUnlock()
	return append([]string(nil), h.rsyncChildArgv...)
}

// rsyncAdmit refuses an rsync request that this host could not serve.
func (h *Host) rsyncAdmit(uri *url.URL) error {
	if strings.HasPrefix(path.Clean(uri.EscapedPath()), RsyncURI) && len(h.rsyncChildCommand()) == 0 {
		return errRsyncChildMissing
	}
	return nil
}

// handleRsync serves one rsync stream in a child process, which runs as the
// user of the key or, without one, as the user of the visor.
func handleRsync(h *Host) connHandleFunc {
	return func(ctx context.Context, uri *url.URL, conn net.Conn) error {
		log := logging.MustGetLogger("dmsgpty:rsync")
		if h.dmsgC != nil {
			if ml := h.dmsgC.MasterLogger(); ml != nil {
				log = ml.PackageLogger("dmsgpty:rsync")
			}
		}
		pk := remotePKFromCtx(ctx)
		user, err := h.keyRunAs(pk, subsystemURIUser(uri))
		if err != nil {
			_ = conn.Close() //nolint:errcheck
			return err
		}
		entry, _ := h.keyAccessOf(pk)
		return h.childServe(ctx, log, conn, h.rsyncChildCommand(), entry.Root, user)
	}
}
