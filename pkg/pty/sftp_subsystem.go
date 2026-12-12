// Package pty pkg/pty/sftp_subsystem.go c3-vis-pty
// that rides the same noise-protected stream and whitelist auth as the
// pty subsystem, dispatched by SftpURI.
//
// Trust model: the conn arriving here has ALREADY been authorized by
// h.authorize() in the listening loop (ListenAndServe / ListenAndServeNet
// / ListenAndServeTCP). The remote PK is on the dmsgpty whitelist; that
// is the same gate as the interactive-pty path. There is no separate
// sftp ACL by design — operators who trust a peer for shell access
// implicitly trust them for filesystem access, mirroring OpenSSH's
// default where sshd grants both unless explicitly subsystem-restricted.
//
// A key with a KeyAccess root is served only that folder (serveSftpRoot,
// key_access.go). Every other whitelisted key gets the host process's
// filesystem view, as it would over ssh.
package pty

import (
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"os"

	"github.com/pkg/sftp"

	"github.com/skycoin/skywire/pkg/logging"
)

// handleSftp returns the connHandleFunc registered against SftpURI. Each
// accepted conn gets its own sftp session, which runs until the client
// closes or the stream breaks. A key with a KeyAccess user is served by a
// child process running as that user.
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

// SftpServe serves one sftp session on rw until the client closes it or
// ctx ends. A non-empty root limits the session to that folder, which the
// client sees as "/". `skywire cli pty sftp-server` runs it in a child.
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
