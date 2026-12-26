// Package pty pkg/pty/pty_client.go c3-vis-pty
package pty

import (
	"fmt"
	"io"
	"sync"

	rpc "github.com/0magnet/gobrpc"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

// PtyClient represents the client end of a dmsgpty session.
type PtyClient struct {
	log  logging.FieldLogger
	rpcC *rpc.Client
	done chan struct{}
	once sync.Once
}

// NewPtyClient creates a new pty client that interacts with a local pty.
func NewPtyClient(conn io.ReadWriteCloser) (*PtyClient, error) {
	return NewPtyClientAs(conn, "")
}

// NewPtyClientAs is NewPtyClient that asks the remote to run the shell and
// exec as user. A remote that does not allow it, or predates it, refuses.
func NewPtyClientAs(conn io.ReadWriteCloser, user string) (*PtyClient, error) {
	if err := writeRequest(conn, SubsystemURIForUser(PtyURI, user)); err != nil {
		return nil, err
	}
	if err := readResponse(conn); err != nil {
		if user != "" {
			return nil, RemoteUserRefused(user, err)
		}
		return nil, err
	}
	return &PtyClient{
		log:  logging.MustGetLogger("pty:pty-client"),
		rpcC: rpc.NewClient(conn),
		done: make(chan struct{}),
	}, nil
}

// NewProxyClient creates a new pty client that interacts with a remote pty hosted on the given dmsg pk and port.
// Interactions are proxied via the local pty.Host
func NewProxyClient(conn io.ReadWriteCloser, rPK cipher.PubKey, rPort uint16) (*PtyClient, error) {
	uri := fmt.Sprintf("%s?pk=%s&port=%d", PtyProxyURI, rPK, rPort)
	if err := writeRequest(conn, uri); err != nil {
		return nil, err
	}
	if err := readResponse(conn); err != nil {
		return nil, err
	}
	return &PtyClient{
		log:  logging.MustGetLogger("pty:proxy-client"),
		rpcC: rpc.NewClient(conn),
		done: make(chan struct{}),
	}, nil
}

// Close closes the pty and closes the connection to the remote.
func (sc *PtyClient) Close() error {
	if closed := sc.close(); !closed {
		return nil
	}
	// No need to wait for reply.
	_ = sc.Stop() //nolint:errcheck
	return sc.rpcC.Close()
}

// Detach closes the connection without stopping the pty. A persistent session keeps its
// shell for Attach until the host reaps it.
func (sc *PtyClient) Detach() error {
	if closed := sc.close(); !closed {
		return nil
	}
	return sc.rpcC.Close()
}

func (sc *PtyClient) close() (closed bool) {
	sc.once.Do(func() {
		close(sc.done)
		closed = true
	})
	return closed
}

// Stop stops the pty.
func (sc *PtyClient) Stop() error {
	return sc.call("Stop", &empty, &empty)
}

// Read reads from the pty.
func (sc *PtyClient) Read(b []byte) (int, error) {
	reqN := len(b)
	var respB []byte
	if err := sc.call("Read", &reqN, &respB); err != nil {
		return 0, processRPCError(err)
	}
	return copy(b, respB), nil
}

// Write writes to the pty.
func (sc *PtyClient) Write(b []byte) (int, error) {
	var n int
	if err := sc.call("Write", &b, &n); err != nil {
		return 0, processRPCError(err)
	}
	return n, nil
}

func (*PtyClient) rpcMethod(m string) string {
	return PtyRPCName + "." + m
}

// call returns io.ErrClosedPipe as soon as the client closes, while the RPC
// client may still decode a late reply into reply. Callers read reply only on nil.
func (sc *PtyClient) call(method string, args, reply any) error {
	// A call after close never starts, or a quick reply could win the select below.
	select {
	case <-sc.done:
		return io.ErrClosedPipe
	default:
	}
	call := sc.rpcC.Go(sc.rpcMethod(method), args, reply, nil)
	select {
	case <-sc.done:
		return io.ErrClosedPipe
	case <-call.Done:
		return call.Error
	}
}

// Start starts the pty with optional environment variables.
func (sc *PtyClient) Start(name string, env []string, arg ...string) error {
	return sc.call("Start", &CommandReq{
		Name: name,
		Arg:  arg,
		Size: nil,
		Env:  env,
	}, &empty)
}

// StartSession is StartWithSize that returns a session id for Attach. Older hosts return
// "method not found", and the caller should then use StartWithSize.
func (sc *PtyClient) StartSession(name string, arg []string, size *WinSize, env []string) (string, error) {
	var sid string
	if err := sc.call("StartSession", &CommandReq{Name: name, Arg: arg, Size: size, Env: env}, &sid); err != nil {
		return "", processRPCError(err)
	}
	return sid, nil
}

// Attach rebinds to a persistent session and replays missed output. It errors if the session
// was reaped or belongs to another key.
func (sc *PtyClient) Attach(sid string) error {
	return processRPCError(sc.call("Attach", &sid, &empty))
}

// Exec runs a one-shot command without a PTY. An error means the RPC failed, so check
// resp.ExitCode and resp.TimedOut for the command.
func (sc *PtyClient) Exec(req *CommandExecReq) (*CommandExecResult, error) {
	var resp CommandExecResult
	if err := sc.call("Exec", req, &resp); err != nil {
		return nil, processRPCError(err)
	}
	return &resp, nil
}

// execCall is the proxy-side hop used by ProxiedPtyGateway.Exec —
// forwards the request through this client's RPC connection.
func (sc *PtyClient) execCall(req *CommandExecReq, resp *CommandExecResult) error {
	return sc.call("Exec", req, resp)
}

// StartWithSize starts the pty with a specified size and optional environment variables.
func (sc *PtyClient) StartWithSize(name string, arg []string, c *WinSize, env []string) error {
	return sc.call("Start", &CommandReq{Name: name, Arg: arg, Size: c, Env: env}, &empty)
}

// SetPtySize sets the pty size.
func (sc *PtyClient) SetPtySize(size *WinSize) error {
	return sc.call("SetPtySize", size, &empty)
}

// Ping is a keepalive whose response read refreshes the dmsg idle read deadline, so an idle
// terminal is not dropped after StreamIdleTimeout (2m).
func (sc *PtyClient) Ping() error {
	return sc.call("Ping", &empty, &empty)
}
