// Package pty pkg/pty/cli_conn.go c3-vis-pty
package pty

import (
	"context"
	"fmt"
	"net"
)

// ExecRemoteConn runs req, as cli.RemoteUser, over conn, a stream to the remote host that is
// already connected and authorized.
func (cli *CLI) ExecRemoteConn(conn net.Conn, req *CommandExecReq) (*CommandExecResult, error) {
	defer conn.Close() //nolint:errcheck
	ptyC, err := NewPtyClientAs(conn, cli.RemoteUser)
	if err != nil {
		return nil, fmt.Errorf("dmsgpty: NewPtyClient: %w", err)
	}
	return ptyC.Exec(req)
}

// StartRemotePtyConn opens an interactive pty session over conn, as
// ExecRemoteConn does for one command.
func (cli *CLI) StartRemotePtyConn(ctx context.Context, conn net.Conn, cmd string, args ...string) error {
	ptyC, err := NewPtyClientAs(conn, cli.RemoteUser)
	if err != nil {
		_ = conn.Close() //nolint:errcheck
		return fmt.Errorf("dmsgpty: NewPtyClient: %w", err)
	}
	restore, err := cli.prepareStdin()
	if err != nil {
		_ = ptyC.Close() //nolint:errcheck
		return err
	}
	defer restore()
	return cli.servePty(ctx, ptyC, cmd, args)
}
