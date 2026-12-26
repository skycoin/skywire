// Package pty pkg/pty/cli_tcp.go c3-vis-pty
// TCP client for dmsgpty, using an XK noise handshake that pins the remote PK. The remote
// whitelist checks the local PK, so pass a pinned --sk for repeat access.
package pty

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/noise"
)

// tcpDialTimeout bounds the TCP dial. With tcpHandshakeTimeout it bounds the time spent on a
// wedged peer.
const tcpDialTimeout = 10 * time.Second

// ExecRemoteTCP runs a one-shot command over the direct TCP entry point (Dmsgpty.SshListen),
// pinning rPK. An err is a dial, handshake or RPC failure, not a non-zero exit.
func (cli *CLI) ExecRemoteTCP(
	ctx context.Context,
	rPK cipher.PubKey,
	addr string,
	localPK cipher.PubKey,
	localSK cipher.SecKey,
	name string,
	args []string,
	env []string,
	stdin []byte,
	timeout time.Duration,
) (*CommandExecResult, error) {
	conn, err := dialNoiseTCP(ctx, addr, localPK, localSK, rPK)
	if err != nil {
		return nil, err
	}
	defer conn.Close() //nolint:errcheck

	ptyC, err := NewPtyClientAs(conn, cli.RemoteUser)
	if err != nil {
		return nil, fmt.Errorf("dmsgpty-tcp: NewPtyClient: %w", err)
	}
	defer ptyC.Close() //nolint:errcheck

	req := &CommandExecReq{
		Name:      name,
		Arg:       args,
		Env:       env,
		Stdin:     stdin,
		TimeoutMS: timeout.Milliseconds(),
	}
	return ptyC.Exec(req)
}

// StartRemotePtyTCP opens an interactive pty on a remote host over the direct TCP entry
// point.
func (cli *CLI) StartRemotePtyTCP(
	ctx context.Context,
	rPK cipher.PubKey,
	addr string,
	localPK cipher.PubKey,
	localSK cipher.SecKey,
	cmd string,
	args ...string,
) error {
	conn, err := dialNoiseTCP(ctx, addr, localPK, localSK, rPK)
	if err != nil {
		return err
	}

	ptyC, err := NewPtyClientAs(conn, cli.RemoteUser)
	if err != nil {
		_ = conn.Close() //nolint:errcheck,gosec
		return fmt.Errorf("dmsgpty-tcp: NewPtyClient: %w", err)
	}

	restore, err := cli.prepareStdin()
	if err != nil {
		_ = ptyC.Close() //nolint:errcheck,gosec
		return err
	}
	defer restore()

	return cli.servePty(ctx, ptyC, cmd, args)
}

// dialNoiseTCP dials addr, runs an XK noise handshake pinning rPK and returns the wrapped
// conn. The handshake fails on a wrong PK or a peer that does not speak noise.
func dialNoiseTCP(
	ctx context.Context,
	addr string,
	localPK cipher.PubKey,
	localSK cipher.SecKey,
	rPK cipher.PubKey,
) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: tcpDialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("dmsgpty-tcp: dial %s: %w", addr, err)
	}

	ns, err := noise.New(noise.HandshakeXK, noise.Config{
		LocalPK:   localPK,
		LocalSK:   localSK,
		RemotePK:  rPK,
		Initiator: true,
	})
	if err != nil {
		_ = conn.Close() //nolint:errcheck,gosec
		return nil, fmt.Errorf("dmsgpty-tcp: noise init: %w", err)
	}
	rw := noise.NewReadWriter(conn, ns)
	if err := rw.Handshake(tcpHandshakeTimeout); err != nil {
		_ = conn.Close() //nolint:errcheck,gosec
		return nil, fmt.Errorf("dmsgpty-tcp: noise handshake (server-pk pinned to %s): %w", rPK, err)
	}
	return &noiseNetConn{Conn: conn, rw: rw, rPK: rPK}, nil
}
