// Package skysocks client liveness-probe tests.
package skysocks

import (
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/0magnet/yamux"
)

// blackholeConn discards writes and blocks reads until Close, like a route group torn down
// without EOF.
type blackholeConn struct {
	closed chan struct{}
	once   sync.Once
}

func newBlackholeConn() *blackholeConn { return &blackholeConn{closed: make(chan struct{})} }

func (b *blackholeConn) Read(_ []byte) (int, error) {
	<-b.closed
	return 0, io.EOF
}
func (b *blackholeConn) Write(p []byte) (int, error) { return len(p), nil }
func (b *blackholeConn) Close() error {
	b.once.Do(func() { close(b.closed) })
	return nil
}
func (b *blackholeConn) LocalAddr() net.Addr                { return testAddr{} }
func (b *blackholeConn) RemoteAddr() net.Addr               { return testAddr{} }
func (b *blackholeConn) SetDeadline(_ time.Time) error      { return nil }
func (b *blackholeConn) SetReadDeadline(_ time.Time) error  { return nil }
func (b *blackholeConn) SetWriteDeadline(_ time.Time) error { return nil }

type testAddr struct{}

func (testAddr) Network() string { return "test" }
func (testAddr) String() string  { return "test" }

// TestSessionAlive_Healthy: a live yamux session (peer pongs) reports alive.
func TestSessionAlive_Healthy(t *testing.T) {
	p1, p2 := net.Pipe()
	defer p1.Close() //nolint:errcheck
	defer p2.Close() //nolint:errcheck

	server, err := yamux.Server(p2, yamux.DefaultConfig())
	if err != nil {
		t.Fatalf("yamux server: %v", err)
	}
	defer server.Close() //nolint:errcheck

	c, err := NewClient(p1, nil)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer c.Close() //nolint:errcheck

	if !c.sessionAlive(2 * time.Second) {
		t.Fatal("expected a healthy session to report alive")
	}
}

// TestSessionAlive_SilentCollapse checks that a conn that never pongs reads as not alive,
// so --reconnect fires.
func TestSessionAlive_SilentCollapse(t *testing.T) {
	c, err := NewClient(newBlackholeConn(), nil)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer c.Close() //nolint:errcheck

	if c.sessionAlive(500 * time.Millisecond) {
		t.Fatal("expected a silently-dead session to report not-alive")
	}
}

// gatedConn can pause Read, modeling a reorder wedge that dams the pong. Writes pass
// through.
type gatedConn struct {
	net.Conn
	mu     sync.Mutex
	open   chan struct{} // closed == reads allowed
	closed chan struct{} // closed on Close so a parked Read unblocks (mirrors a real RouteGroup)
	once   sync.Once
}

func newGatedConn(c net.Conn) *gatedConn {
	g := &gatedConn{Conn: c, open: make(chan struct{}), closed: make(chan struct{})}
	close(g.open) // start open
	return g
}

func (g *gatedConn) Close() error {
	g.once.Do(func() { close(g.closed) })
	return g.Conn.Close()
}

func (g *gatedConn) pause() {
	g.mu.Lock()
	select {
	case <-g.open: // currently open — install a fresh closed gate
		g.open = make(chan struct{})
	default: // already paused
	}
	g.mu.Unlock()
}

func (g *gatedConn) resume() {
	g.mu.Lock()
	select {
	case <-g.open: // already open
	default:
		close(g.open)
	}
	g.mu.Unlock()
}

func (g *gatedConn) Read(p []byte) (int, error) {
	g.mu.Lock()
	ch := g.open
	g.mu.Unlock()
	select {
	case <-ch: // gate open — pong flows
		return g.Conn.Read(p)
	case <-g.closed: // conn closed while parked — unblock like a real RouteGroup
		return 0, io.EOF
	}
}

// clientClosed reports whether the keepalive loop tore the whole client down.
func clientClosed(c *Client) bool {
	select {
	case <-c.closeC:
		return true
	default:
		return false
	}
}

// newLoopHarness wires a one-tunnel client to a yamux server through a gatedConn with a
// shrunk loop cadence.
func newLoopHarness(t *testing.T, probeFail ...time.Duration) (*Client, *gatedConn) {
	t.Helper()
	oldInterval, oldWindow, oldFail := livenessProbeInterval, sessionHardDeadWindow, sessionProbeFailWindow
	livenessProbeInterval = 15 * time.Millisecond
	sessionHardDeadWindow = 90 * time.Millisecond
	// A retire needs a failed probe too, so shrink its window to let an unending wedge age out.
	sessionProbeFailWindow = 90 * time.Millisecond
	if len(probeFail) > 0 {
		sessionProbeFailWindow = probeFail[0]
	}
	t.Cleanup(func() {
		livenessProbeInterval, sessionHardDeadWindow, sessionProbeFailWindow = oldInterval, oldWindow, oldFail
	})

	p1, p2 := net.Pipe()
	server, err := yamux.Server(p2, yamux.DefaultConfig())
	if err != nil {
		t.Fatalf("yamux server: %v", err)
	}
	t.Cleanup(func() {
		server.Close() //nolint:errcheck,gosec
	})

	gate := newGatedConn(p1)
	c, err := NewClient(gate, nil)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	t.Cleanup(func() {
		c.Close() //nolint:errcheck,gosec
		// Join the keepalive loop so the goroutine does not outlive the test.
		<-c.keepAliveDone
	})
	return c, gate
}

// TestKeepAlive_HealthySurvives: with pongs always flowing, the loop never
// retires the tunnel across many probe windows.
func TestKeepAlive_HealthySurvives(t *testing.T) {
	c, _ := newLoopHarness(t)
	time.Sleep(6 * sessionHardDeadWindow)
	if clientClosed(c) {
		t.Fatal("healthy tunnel was wrongly torn down")
	}
}

// TestKeepAlive_WedgeSurvives checks that stalls shorter than the hard-dead window do not
// retire the tunnel.
func TestKeepAlive_WedgeSurvives(t *testing.T) {
	c, gate := newLoopHarness(t)
	// Each pause stalls several probes but is shorter than the hard-dead window.
	for i := range 4 {
		gate.pause()
		time.Sleep(sessionHardDeadWindow * 3 / 4)
		gate.resume()
		time.Sleep(sessionHardDeadWindow * 3 / 4)
		if clientClosed(c) {
			t.Fatalf("wedged-but-live tunnel wrongly torn down on cycle %d", i)
		}
	}
}

// TestKeepAlive_TrueSilenceRetires checks that a conn that never pongs is retired after the
// hard-dead window.
func TestKeepAlive_TrueSilenceRetires(t *testing.T) {
	c, gate := newLoopHarness(t)
	gate.pause() // never resume — no pong ever arrives
	deadline := time.Now().Add(8 * sessionHardDeadWindow)
	for time.Now().Before(deadline) {
		if clientClosed(c) {
			return // retired as expected
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("silently-dead tunnel was never retired")
}

// TestKeepAlive_DataFlowSurvivesPongStarvation checks that inbound bytes keep a tunnel
// alive with no pongs, and that it retires once silent.
func TestKeepAlive_DataFlowSurvivesPongStarvation(t *testing.T) {
	oldInterval, oldWindow, oldFail := livenessProbeInterval, sessionHardDeadWindow, sessionProbeFailWindow
	livenessProbeInterval = 15 * time.Millisecond
	sessionHardDeadWindow = 90 * time.Millisecond
	// A retire needs a failed probe too, so shrink its window to let an unending wedge age out.
	sessionProbeFailWindow = 90 * time.Millisecond
	t.Cleanup(func() {
		livenessProbeInterval, sessionHardDeadWindow, sessionProbeFailWindow = oldInterval, oldWindow, oldFail
	})

	p1, p2 := net.Pipe()
	c, err := NewClient(p1, nil)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	t.Cleanup(func() {
		c.Close() //nolint:errcheck,gosec
	})

	// Drain everything the client writes (its pings, its PING-ACK replies) so
	// the synchronous pipe never blocks — and never answer any of it.
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := p2.Read(buf); err != nil {
				return
			}
		}
	}()

	// Send a valid yamux PING(SYN) frame every 10ms (version 0, type 2, flags 1, stream 0).
	stopSend := make(chan struct{})
	go func() {
		frame := []byte{0, 2, 0, 1, 0, 0, 0, 0, 0, 0, 0, 7}
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stopSend:
				return
			case <-tick.C:
				if _, err := p2.Write(frame); err != nil {
					return
				}
			}
		}
	}()

	// Phase 1: frames flowing, pongs starved — must survive several windows.
	time.Sleep(4 * sessionHardDeadWindow)
	if clientClosed(c) {
		t.Fatal("tunnel with flowing inbound data was retired despite pong starvation")
	}

	// Phase 2: total silence — must now retire within the window.
	close(stopSend)
	deadline := time.Now().Add(8 * sessionHardDeadWindow)
	for time.Now().Before(deadline) {
		if clientClosed(c) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("fully-silent tunnel was never retired after data stopped")
}

// TestKeepAlive_UploadSurvivesPongStarvation checks that send progress keeps a tunnel alive
// with no replies, and that it retires once the upload stops.
func TestKeepAlive_UploadSurvivesPongStarvation(t *testing.T) {
	oldInterval, oldWindow, oldFail := livenessProbeInterval, sessionHardDeadWindow, sessionProbeFailWindow
	livenessProbeInterval = 15 * time.Millisecond
	sessionHardDeadWindow = 300 * time.Millisecond // a busy machine pauses the upload for longer than 100 ms
	// A retire needs a failed probe too, so shrink its window to let an unending wedge age out.
	sessionProbeFailWindow = 300 * time.Millisecond
	t.Cleanup(func() {
		livenessProbeInterval, sessionHardDeadWindow, sessionProbeFailWindow = oldInterval, oldWindow, oldFail
	})

	p1, p2 := net.Pipe()
	c, err := NewClient(p1, nil)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	t.Cleanup(func() {
		c.Close() //nolint:errcheck,gosec
	})

	// The peer: drain and discard everything the client writes, send nothing.
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := p2.Read(buf); err != nil {
				return
			}
		}
	}()

	// The upload: a stream writing a chunk every ~10ms. OpenStream's SYN needs
	// no reply, and every accepted Write stamps the conn as alive.
	sess := c.snapshotSessions()[0]
	stream, err := sess.OpenStream()
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	stopSend := make(chan struct{})
	go func() {
		chunk := make([]byte, 1024)
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stopSend:
				return
			case <-tick.C:
				if _, err := stream.Write(chunk); err != nil {
					return
				}
			}
		}
	}()

	// Phase 1: upload flowing, nothing inbound — must survive several windows.
	time.Sleep(4 * sessionHardDeadWindow)
	if clientClosed(c) {
		t.Fatal("tunnel with flowing outbound data was retired despite pong starvation")
	}

	// Phase 2: upload stops, peer stays silent — must now retire.
	close(stopSend)
	deadline := time.Now().Add(8 * sessionHardDeadWindow)
	for time.Now().Before(deadline) {
		if clientClosed(c) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("fully-silent tunnel was never retired after the upload stopped")
}

// TestKeepAlive_LocalStallDoesNotRetire checks that silence alone retires nothing while the
// ping has not failed, as after a local stall.
func TestKeepAlive_LocalStallDoesNotRetire(t *testing.T) {
	c, gate := newLoopHarness(t, 10*time.Second) // a probe-fail window no stall here will reach
	gate.pause()                                 // nothing moves in either direction: the local dataplane is stalled
	time.Sleep(4 * sessionHardDeadWindow)        // well past the silence window the old rule retired on
	if clientClosed(c) {
		t.Fatal("a tunnel silent only because the local dataplane stalled was retired")
	}
	// It comes back, and the tunnel is still there to use.
	gate.resume()
	time.Sleep(2 * sessionHardDeadWindow)
	if clientClosed(c) {
		t.Fatal("the tunnel was retired after the stall cleared")
	}
}
