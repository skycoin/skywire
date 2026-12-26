// Regression tests for #2731. forwardRawTCP must half-close with CloseWrite, because
// closing both sides at the first io.Copy return drops buffered bytes.
package visor

import (
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
)

// bufferedConn simulates a transport whose Write returns at once but delivers bytes to the
// peer after a delay, as smux and yamux do.
type bufferedConn struct {
	net.Conn
	closeWriteCalled atomic.Bool
}

func (c *bufferedConn) CloseWrite() error {
	c.closeWriteCalled.Store(true)
	if tc, ok := c.Conn.(*net.TCPConn); ok {
		return tc.CloseWrite()
	}
	return c.Conn.Close()
}

// newPipedConns returns two connected TCP loopback conns, which support CloseWrite.
func newPipedConns(t *testing.T) (client, server net.Conn) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = l.Close() }() //nolint:errcheck

	type result struct {
		c   net.Conn
		err error
	}
	acceptCh := make(chan result, 1)
	go func() {
		c, err := l.Accept()
		acceptCh <- result{c: c, err: err}
	}()

	client, err = net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	r := <-acceptCh
	if r.err != nil {
		t.Fatalf("accept: %v", r.err)
	}
	return client, r.c
}

// TestHalfCloseWriteOrClose_PrefersCloseWriteWhenSupported checks that the helper uses
// CloseWrite and not a full Close.
func TestHalfCloseWriteOrClose_PrefersCloseWriteWhenSupported(t *testing.T) {
	a, _ := newPipedConns(t)
	defer func() { _ = a.Close() }() //nolint:errcheck

	bc := &bufferedConn{Conn: a}
	log := logging.MustGetLogger("forward-test")
	halfCloseWriteOrClose(log, bc, "remote")

	if !bc.closeWriteCalled.Load() {
		t.Fatal("expected CloseWrite to be called on a conn that implements it")
	}
}

// plainConn is a conn without CloseWrite, which the helper must still close.
type plainConn struct {
	closed atomic.Bool
}

func (p *plainConn) Read(_ []byte) (int, error)         { return 0, io.EOF }
func (p *plainConn) Write(_ []byte) (int, error)        { return 0, io.ErrClosedPipe }
func (p *plainConn) LocalAddr() net.Addr                { return nil }
func (p *plainConn) RemoteAddr() net.Addr               { return nil }
func (p *plainConn) SetDeadline(_ time.Time) error      { return nil }
func (p *plainConn) SetReadDeadline(_ time.Time) error  { return nil }
func (p *plainConn) SetWriteDeadline(_ time.Time) error { return nil }
func (p *plainConn) Close() error                       { p.closed.Store(true); return nil }

func TestHalfCloseWriteOrClose_FallsBackToCloseOnPlainConn(t *testing.T) {
	pc := &plainConn{}
	log := logging.MustGetLogger("forward-test")
	halfCloseWriteOrClose(log, pc, "remote")

	if !pc.closed.Load() {
		t.Fatal("plain conn (no CloseWrite) must still get Close on fallback")
	}
}

// TestForwardRawTCP_DrainsBufferedBytesAfterLocalEOF is the #2731 regression test. The
// peer must get every byte after the local app finishes a large fast send.
func TestForwardRawTCP_DrainsBufferedBytesAfterLocalEOF(t *testing.T) {
	// Set up a fake "local app" listener — when forwardRawTCP dials
	// lHost, this serves a 1 MB payload, then closes its side.
	lLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("local listen: %v", err)
	}
	defer func() { _ = lLn.Close() }() //nolint:errcheck

	const payloadSize = 1 << 20 // 1 MB
	payload := make([]byte, payloadSize)
	for i := range payload {
		payload[i] = byte(i * 7) // deterministic
	}

	go func() {
		c, err := lLn.Accept()
		if err != nil {
			return
		}
		_, _ = c.Write(payload) //nolint:errcheck
		_ = c.Close()           //nolint:errcheck
	}()

	// remoteConn stands in for the route-group conn.
	remoteForFwd, remoteForPeer := newPipedConns(t)

	// Run forwardRawTCP. It dials lLn for the "local app" and
	// bridges remoteForFwd↔localApp.
	log := logging.MustGetLogger("forward-test")
	done := make(chan struct{})
	go func() {
		forwardRawTCP(log, remoteForFwd, lLn.Addr().String())
		close(done)
	}()

	// The peer reads the other end and must receive all 1 MB.
	got := make([]byte, 0, payloadSize)
	_ = remoteForPeer.SetReadDeadline(time.Now().Add(10 * time.Second)) //nolint:errcheck
	buf := make([]byte, 32*1024)
	for len(got) < payloadSize {
		n, rerr := remoteForPeer.Read(buf)
		if n > 0 {
			got = append(got, buf[:n]...)
		}
		if rerr != nil {
			break
		}
	}
	_ = remoteForPeer.Close() //nolint:errcheck

	select {
	case <-done:
	case <-time.After(forwardRawTCPDrainTimeout + 2*time.Second):
		t.Fatal("forwardRawTCP did not return within drain timeout + slack")
	}

	if len(got) != payloadSize {
		t.Fatalf("received %d bytes; want %d (tail bytes likely dropped — half-close fix not effective)", len(got), payloadSize)
	}
	for i, b := range got {
		if b != payload[i] {
			t.Fatalf("byte mismatch at offset %d: got %#x want %#x", i, b, payload[i])
		}
	}
}
