// Package pty pkg/pty/sftp_subsystem.go c3-vis-pty
// sftp subsystem, gated by the same whitelist as the pty with no separate ACL. A key with a
// KeyAccess root sees only that folder, others the whole host filesystem.
package pty

import (
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"os"

	"github.com/0magnet/sftp"

	"github.com/skycoin/skywire/pkg/logging"
)

// handleSftp returns the SftpURI handler, one sftp session per conn. A key with a KeyAccess
// user is served by a child process running as that user.
func handleSftp(h *Host) connHandleFunc {
	return func(ctx context.Context, uri *url.URL, conn net.Conn) error {
		log := logging.MustGetLogger("dmsgpty:sftp")
		if h.dmsgC != nil {
			if ml := h.dmsgC.MasterLogger(); ml != nil {
				log = ml.PackageLogger("dmsgpty:sftp")
			}
		}

		pk := remotePKFromCtx(ctx)
		user, err := h.keyRunAs(pk, subsystemURIUser(uri))
		if err != nil {
			_ = conn.Close() //nolint:errcheck
			return err
		}
		entry, _ := h.keyAccessOf(pk)
		if user != nil {
			return h.sftpChildServe(ctx, log, conn, entry.Root, user)
		}
		if err := SftpServe(ctx, conn, entry.Root); err != nil {
			log.WithError(err).Debug("sftp: session ended with error.")
			return err
		}
		return nil
	}
}

// SftpServe serves one sftp session on rw until close or ctx end. A non-empty root is all
// the client sees, as "/". `skywire cli pty sftp-server` runs it.
func SftpServe(ctx context.Context, rw io.ReadWriteCloser, root string) error {
	var serve, stop func() error
	if root == "" {
		srv, err := sftp.NewServer(rw)
		if err != nil {
			_ = rw.Close() //nolint:errcheck
			return err
		}
		serve, stop = srv.Serve, srv.Close
	} else {
		folder, err := os.OpenRoot(root)
		if err != nil {
			_ = rw.Close() //nolint:errcheck
			return errors.Join(errSftpRootMissing, err)
		}
		defer folder.Close() //nolint:errcheck
		srv := sftp.NewRequestServer(rw, newSftpRootHandlers(folder))
		serve, stop = srv.Serve, srv.Close
	}

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = stop() //nolint:errcheck
		case <-done:
		}
	}()
	defer close(done)

	// Serve returns io.EOF when the client closes, which is a normal end.
	if err := serve(); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}
