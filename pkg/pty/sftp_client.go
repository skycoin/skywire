// Package pty pkg/pty/sftp_client.go c3-vis-pty
// Client for the dmsgpty sftp subsystem over direct TCP or dmsg. The mux handshake is
// already done on the returned conn, which *sftp.Client.Close closes.
package pty

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
)

// sftpHandshakeTimeout bounds the wait for the remote's answer to the sftp
// subsystem request.
var sftpHandshakeTimeout = 30 * time.Second

// DialSftpTCP opens an sftp stream over direct TCP, pinning rPK, ready for
// sftp.NewClientPipe. "invalid request" means an older host without SftpURI.
func DialSftpTCP(
	ctx context.Context,
	addr string,
	localPK cipher.PubKey,
	localSK cipher.SecKey,
	rPK cipher.PubKey,
	user string,
) (io.ReadWriteCloser, error) {
	conn, err := dialNoiseTCP(ctx, addr, localPK, localSK, rPK)
	if err != nil {
		return nil, err
	}
	if err := openSftpSubsystem(conn, user); err != nil {
		_ = conn.Close() //nolint:errcheck,gosec
		return nil, err
	}
	return conn, nil
}

// DialSftpDmsg opens an sftp stream to (rPK, rPort) over dmsg, with rPort 0 meaning
// DefaultPort (22).
func DialSftpDmsg(
	ctx context.Context,
	c *dmsg.Client,
	rPK cipher.PubKey,
	rPort uint16,
	user string,
) (io.ReadWriteCloser, error) {
	if c == nil {
		return nil, fmt.Errorf("dmsgpty-sftp: nil dmsg client")
	}
	if rPort == 0 {
		rPort = DefaultPort
	}
	stream, err := c.DialStream(ctx, dmsg.Addr{PK: rPK, Port: rPort})
	if err != nil {
		return nil, fmt.Errorf("dmsgpty-sftp: dial %s:%d: %w", rPK, rPort, err)
	}
	if err := openSftpSubsystem(stream, user); err != nil {
		_ = stream.Close() //nolint:errcheck,gosec
		return nil, err
	}
	return stream, nil
}

// OpenSftpConn does the sftp handshake on an already connected and authorized conn, for use
// with sftp.NewClientPipe. The caller owns conn.
func OpenSftpConn(conn net.Conn) (io.ReadWriteCloser, error) {
	return OpenSftpConnAs(conn, "")
}

// OpenSftpConnAs is OpenSftpConn that asks the remote to serve the files as
// user. A remote that does not allow it, or predates it, refuses.
func OpenSftpConnAs(conn net.Conn, user string) (io.ReadWriteCloser, error) {
	if conn == nil {
		return nil, fmt.Errorf("dmsgpty-sftp: nil conn")
	}
	if err := openSftpSubsystem(conn, user); err != nil {
		return nil, err
	}
	return conn, nil
}

// openSftpSubsystem does the mux handshake that selects sftp, leaving conn ready for sftp
// bytes.
func openSftpSubsystem(conn net.Conn, user string) error {
	// A peer that accepts the stream and never answers would hold the caller forever.
	if conn.SetDeadline(time.Now().Add(sftpHandshakeTimeout)) == nil {
		defer conn.SetDeadline(time.Time{}) //nolint:errcheck
	}
	if err := writeRequest(conn, SubsystemURIForUser(SftpURI, user)); err != nil {
		return fmt.Errorf("dmsgpty-sftp: write request: %w", err)
	}
	if err := readResponse(conn); err != nil {
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return fmt.Errorf("dmsgpty-sftp: the peer did not answer the sftp request in %s: %w", sftpHandshakeTimeout, err)
		}
		if user != "" {
			return RemoteUserRefused(user, err)
		}
		// The host answers one reject byte, for a key outside its whitelist or a
		// subsystem it lacks, so both causes are named.
		return fmt.Errorf("dmsgpty-sftp: the peer refused sftp; its pty whitelist may lack this visor's key, or it is too old to serve sftp: %w", err)
	}
	return nil
}
