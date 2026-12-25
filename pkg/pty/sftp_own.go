// Package pty pkg/pty/sftp_own.go c3-vis-pty
package pty

import (
	"context"
	"net"

	"github.com/skycoin/skywire/pkg/logging"
)

// SftpServeOwn serves the files of this machine to its own dashboard, which
// also has a shell here. A non-empty user serves them as that account.
func (h *Host) SftpServeOwn(ctx context.Context, conn net.Conn, user string) error {
	if user == "" {
		return SftpServe(ctx, conn, "")
	}
	if !RemoteUserNameValid(user) {
		_ = conn.Close() //nolint:errcheck
		return remoteUserRefusal(user)
	}
	account, err := runAsResolve(user)
	if err != nil {
		_ = conn.Close() //nolint:errcheck
		return err
	}
	if account == nil {
		return SftpServe(ctx, conn, "")
	}
	return h.sftpChildServe(ctx, logging.MustGetLogger("dmsgpty:sftp"), conn, "", account)
}
