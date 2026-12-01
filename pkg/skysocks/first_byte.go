// Package skysocks pkg/skysocks/first_byte.go c4-app-proxy
package skysocks

import (
	"net"
	"sync/atomic"
	"time"
)

// ExitFailures counts the streams this client's exit failed outright: exit
// opens that timed out and :443 streams whose first reply byte never came.
// The app compares it over time to tell a failing exit from a working one.
func (c *Client) ExitFailures() uint64 {
	return c.exitOpenTimeouts.Load() + c.firstByteStalls.Load()
}

// StreamCount is the number of streams open across the client's live tunnels.
func (c *Client) StreamCount() int {
	return c.totalStreams()
}

// firstByteWatch wraps a :443 exit stream so that an exit which takes the
// browser's first bytes and returns nothing is cut after tunnel.first_byte_timeout
// instead of when the browser gives up. The clock starts at the browser's first
// write, since a TLS client always speaks first and a pre-connected socket may
// sit idle. The reply only counts past the SOCKS5 CONNECT reply.
func (c *Client) firstByteWatch(stream net.Conn) net.Conn {
	win := setFirstByteTimeout()
	if win <= 0 {
		return stream
	}
	if m, _ := c.tunnelOf(stream); m != nil {
		if rtt, ok := m.rtt(); ok {
			floor := time.Duration(float64(setExitOpenRTTFactor()) * rtt * float64(time.Millisecond))
			if floor > win {
				win = floor
			}
		}
	}
	return &firstByteConn{Conn: stream, client: c, tunnel: stream, window: win}
}

// firstByteConn is the stream firstByteWatch returns. Reads run on one
// goroutine and writes on another, so the shared state is atomic.
type firstByteConn struct {
	net.Conn
	client  *Client
	tunnel  net.Conn
	window  time.Duration
	armed   atomic.Bool
	replied atomic.Bool
	counted atomic.Bool
	// armedAt is when the browser first spoke, in Unix nanoseconds.
	armedAt atomic.Int64
	// seen and head belong to the reading goroutine: bytes read so far and the
	// start of the CONNECT reply, which says how long that reply is.
	seen int
	head [5]byte
}

func (f *firstByteConn) Write(p []byte) (int, error) {
	n, err := f.Conn.Write(p)
	if n > 0 && !f.replied.Load() && f.armed.CompareAndSwap(false, true) {
		f.armedAt.Store(time.Now().UnixNano())
		_ = f.Conn.SetReadDeadline(time.Now().Add(f.window)) //nolint:errcheck
		// The reply may have landed between the check and the deadline.
		if f.replied.Load() {
			_ = f.Conn.SetReadDeadline(time.Time{}) //nolint:errcheck
		}
	}
	return n, err
}

func (f *firstByteConn) Read(p []byte) (int, error) {
	n, err := f.Conn.Read(p)
	if f.replied.Load() {
		return n, err
	}
	if f.seen < len(f.head) {
		copy(f.head[f.seen:], p[:n])
	}
	f.seen += n
	if f.seen >= len(f.head) && f.seen > socks5ReplyLen(f.head) {
		f.replied.Store(true)
		if f.armed.Load() {
			_ = f.Conn.SetReadDeadline(time.Time{}) //nolint:errcheck
		}
		return n, err
	}
	if err != nil && f.armed.Load() && isTimeout(err) {
		f.stall()
	}
	return n, err
}

// Close also counts a stall when the browser gives up first: its own TLS
// timeout is often shorter than the watch, so the deadline never fires.
func (f *firstByteConn) Close() error {
	if at := f.armedAt.Load(); at != 0 && !f.replied.Load() && time.Since(time.Unix(0, at)) >= f.window/2 {
		f.stall()
	}
	return f.Conn.Close()
}

func (f *firstByteConn) stall() {
	if f.counted.CompareAndSwap(false, true) {
		f.client.noteFirstByteStall(f.tunnel, f.window)
	}
}

// socks5ReplyLen is the length of a SOCKS5 reply whose first five bytes are
// head (RFC 1928 section 6).
func socks5ReplyLen(head [5]byte) int {
	switch head[3] {
	case 0x04:
		return 4 + 16 + 2
	case 0x03:
		return 4 + 1 + int(head[4]) + 2
	default:
		return 4 + 4 + 2
	}
}

// noteFirstByteStall counts a stalled :443 stream and benches its tunnel, as an
// exit-open timeout does.
func (c *Client) noteFirstByteStall(stream net.Conn, window time.Duration) {
	n := c.firstByteStalls.Add(1)
	if m, _ := c.tunnelOf(stream); m != nil {
		m.bench(time.Now())
	}
	if c.appCl != nil {
		c.appCl.Log().Warnf("Exit sent no reply byte after the browser's first write (watch %s); counted against the exit (%d first-byte stall(s) so far)", window, n)
	}
}

// Live reports whether any of the client's tunnels is still open.
func (c *Client) Live() bool {
	return c.anySessionLive()
}
