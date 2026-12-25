// Package pty pkg/pty/cli.go c3-vis-pty
package pty

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/logging"
)

// CLI connects with and has ownership over a pty.Host.
type CLI struct {
	Log  logging.FieldLogger `json:"-"`
	Net  string              `json:"cli_network"`
	Addr string              `json:"cli_address"`
	// Dial, when set, replaces dialing Net and Addr, so the same protocol
	// can run over another connection such as the visor RPC port.
	Dial func() (net.Conn, error) `json:"-"`
	// RemoteUser, when set, asks a remote reached over direct TCP to run the
	// shell or exec as that account (--remote-user).
	RemoteUser string `json:"-"`
}

// DefaultCLI returns a CLI with default values.
func DefaultCLI() CLI {
	return CLI{
		Log:  logging.MustGetLogger("pty-cli"),
		Net:  DefaultCLINet,
		Addr: DefaultCLIAddr(),
	}
}

// WhitelistClient returns a client that interacts with the Host's whitelist.
func (cli *CLI) WhitelistClient() (*WhitelistClient, error) {
	conn, err := cli.prepareConn()
	if err != nil {
		return nil, err
	}
	return NewWhitelistClient(conn)
}

// StartLocalPty starts a pty on the host.
func (cli *CLI) StartLocalPty(ctx context.Context, cmd string, args ...string) error {
	conn, err := cli.prepareConn()
	if err != nil {
		return err
	}

	ptyC, err := NewPtyClient(conn)
	if err != nil {
		return err
	}

	restore, err := cli.prepareStdin()
	if err != nil {
		return err
	}
	defer restore()

	return cli.servePty(ctx, ptyC, cmd, args)
}

// StartRemotePty starts a pty on a remote host, proxied via the local pty.
func (cli *CLI) StartRemotePty(ctx context.Context, rPK cipher.PubKey, rPort uint16, cmd string, args ...string) error {
	conn, err := cli.prepareConn()
	if err != nil {
		return err
	}

	ptyC, err := NewProxyClient(conn, rPK, rPort)
	if err != nil {
		return err
	}

	restore, err := cli.prepareStdin()
	if err != nil {
		return err
	}
	defer restore()

	return cli.servePty(ctx, ptyC, cmd, args)
}

// ExecRemote runs a one-shot command on a remote host (no PTY).
// Whitelist gating is identical to StartRemotePty — the same dmsgpty
// host trust check applies. Returns the captured result; a non-nil
// error here is an RPC-layer failure, not a remote command exit-non-
// zero (callers must inspect resp.ExitCode and resp.TimedOut).
//
// rPort = 0 falls back to the host's default dmsgpty port (22).
// stdin may be nil for commands that don't read it.
func (cli *CLI) ExecRemote(ctx context.Context, rPK cipher.PubKey, rPort uint16, name string, args []string, env []string, stdin []byte, timeout time.Duration) (*CommandExecResult, error) {
	_ = ctx // currently unused; the underlying call has its own server-side timeout
	conn, err := cli.prepareConn()
	if err != nil {
		return nil, err
	}
	defer conn.Close() //nolint:errcheck

	ptyC, err := NewProxyClient(conn, rPK, rPort)
	if err != nil {
		return nil, err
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

// ExecLocal runs a one-shot command on the local host (no PTY) via
// the same dmsgpty client surface. Useful for self-checks where the
// caller wants the same cap + timeout semantics as the remote path.
func (cli *CLI) ExecLocal(ctx context.Context, name string, args []string, env []string, stdin []byte, timeout time.Duration) (*CommandExecResult, error) {
	_ = ctx
	conn, err := cli.prepareConn()
	if err != nil {
		return nil, err
	}
	defer conn.Close() //nolint:errcheck

	ptyC, err := NewPtyClient(conn)
	if err != nil {
		return nil, err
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

// prepareConn prepares a connection with the dmsgpty-host.
func (cli *CLI) prepareConn() (net.Conn, error) {

	// Set defaults.
	if cli.Log == nil {
		cli.Log = logging.MustGetLogger("pty-cli")
	}
	if cli.Dial != nil {
		return cli.Dial()
	}
	if cli.Net == "" {
		cli.Net = DefaultCLINet
	}
	if cli.Addr == "" {
		cli.Addr = DefaultCLIAddr()
	}

	cli.Log.
		WithField("address", fmt.Sprintf("%s://%s", cli.Net, cli.Addr)).
		Debugf("Requesting...")

	conn, err := net.Dial(cli.Net, cli.Addr)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to dmsgpty-host: %w", err)
	}
	return conn, nil
}

// servePty serves a pty connection via the dmsgpty-host.
func (cli *CLI) servePty(ctx context.Context, ptyC *PtyClient, cmd string, args []string) error {
	// The end of the calling command ends the session.
	defer context.AfterFunc(ctx, func() { _ = ptyC.Close() })() //nolint:errcheck
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	cli.Log.
		WithField("cmd", fmt.Sprint(append([]string{cmd}, args...))).
		Debugf("Executing...")

	// The streams of the calling command: a shell tab when run in-process.
	stdin, stdout := cmdutil.Stdin(), cmdutil.Stdout()

	// Capture essential environment variables from the client to pass to the remote PTY
	env := cli.captureEnv()

	streams := []any{stdout, stdin, cmdutil.Stderr()}
	size := terminalSize(streams...)
	if err := ptyC.StartWithSize(cmd, args, size, env); err != nil {
		return fmt.Errorf("failed to start command on pty: %w", err)
	}

	// Window resize loop.
	go func() {
		if err := ptyResizeLoop(ctx, ptyC, size, streams); err != nil {
			cli.Log.
				WithError(err).
				Warn("Window resize loop closed with error.")
		}
	}()

	// dmsg-stream keepalive. An idle interactive session rides a dmsg
	// stream whose 2-minute idle read deadline (StreamIdleTimeout) is
	// refreshed only on a successful read; with no typing or output it
	// would be torn down every ~2 minutes. A periodic no-op Ping RPC
	// forces a response read well within that window — the dmsg analog of
	// SSH's ServerAliveInterval.
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := ptyC.Ping(); err != nil {
					return
				}
			}
		}
	}()

	// Write loop. It is stopped before the command returns, or it would take keys
	// typed at whatever runs next on this terminal.
	inputEnded := make(chan struct{})
	go func() {
		defer close(inputEnded)
		inputCopy(ctx, ptyC, stdin)
	}()
	defer func() {
		cancel()
		_ = ptyC.Close() //nolint:errcheck
		if _, terminal := stdin.(*os.File); terminal && inputStops {
			select {
			case <-inputEnded:
			case <-time.After(time.Second): // a terminal that cannot be polled
			}
		}
	}()

	EioPtyErr := os.PathError{
		Op:   "read",
		Path: filepath.FromSlash("/dev/ptmx"),
		Err:  syscall.Errno(0x5),
	}

	// Read loop.
	if _, err := io.Copy(stdout, ptyC); err != nil && strings.Compare(err.Error(), EioPtyErr.Error()) != 0 {
		cli.Log.
			WithError(err).
			Error("Read loop closed with error.")
	}

	return nil
}

// ptyResizeInterval is how often the local terminal is asked for its size. A tab
// of the app gets no SIGWINCH, and Windows has none.
const ptyResizeInterval = 250 * time.Millisecond

// ptyResizeLoop tells the remote when the local terminal is no longer of size.
func ptyResizeLoop(ctx context.Context, ptyC *PtyClient, size *WinSize, streams []any) error {
	tick := time.NewTicker(ptyResizeInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		now := terminalSize(streams...)
		if now == nil || (size != nil && *now == *size) {
			continue
		}
		if err := ptyC.SetPtySize(now); err != nil {
			return fmt.Errorf("failed to set remote window size: %w", err)
		}
		size = now
	}
}

// terminalSizeOf is a terminal of cols by rows. X and Y repeat them, as a
// Windows host reads those.
func terminalSizeOf(cols, rows uint16) *WinSize {
	return &WinSize{Cols: cols, Rows: rows, X: cols, Y: rows}
}

// captureEnv captures essential environment variables from the client to pass to the remote PTY.
// This ensures the remote shell has proper terminal settings.
func (cli *CLI) captureEnv() []string {
	// List of environment variables to pass from client to remote PTY
	envVars := []string{"TERM", "COLORTERM", "LANG", "LC_ALL"}
	var env []string

	for _, name := range envVars {
		if val := os.Getenv(name); val != "" {
			env = append(env, name+"="+val)
		}
	}

	// If TERM is not set, default to a sensible value
	withTerm := false
	for _, e := range env {
		if strings.HasPrefix(e, "TERM=") {
			withTerm = true
			break
		}
	}
	if !withTerm {
		env = append(env, "TERM=xterm-256color")
	}

	return env
}
