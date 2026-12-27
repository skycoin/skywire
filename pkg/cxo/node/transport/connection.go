// Package transport pkg/cxo/node/transport/connection.go c2-net-cxo
package transport

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// Frame is an outbound message as a per-conn Head plus a Body shared by all subscribers
// of a broadcast. The wire format is [4-byte length][Head][Body].
type Frame struct {
	Head []byte
	Body []byte
}

// maxFrameSize bounds an inbound frame.
const maxFrameSize = 64 * 1024 * 1024

// ErrInterrupted is returned by ReadFrame after Interrupt or Close.
var ErrInterrupted = errors.New("cxo transport: read interrupted")

// interruptDrainTimeout bounds how long Interrupt waits for queued frames.
const interruptDrainTimeout = 10 * time.Second

// sendQueueLen is how many frames a connection queues before a send waits.
const sendQueueLen = 256

// ErrSendTimeout is returned by SendFrame when the queue stays full.
var ErrSendTimeout = errors.New("cxo transport: send queue full")

// ErrSendStopped is returned by SendFrame when its stop channel closes.
var ErrSendStopped = errors.New("cxo transport: send stopped")

// Connection does 4-byte big-endian length-prefixed I/O over a net.Conn. A writer
// goroutine runs only while the send queue is non-empty.
type Connection struct {
	conn net.Conn
	tcp  bool

	remotePK cipher.PubKey // see RemotePK

	mu          sync.RWMutex
	closed      bool
	interrupted bool

	rmu sync.Mutex // one ReadFrame at a time keeps frames whole

	// The send queue grows on demand and is dropped once drained, so an
	// idle connection holds no frame buffer. qmu guards q, qhead and writing.
	qmu     sync.Mutex
	q       []Frame
	qhead   int
	writing atomic.Bool
	space   chan struct{} // the writer took a frame
	done    chan struct{}
}

func newConnection(conn net.Conn, tcp bool) *Connection {
	return &Connection{
		conn:  conn,
		tcp:   tcp,
		space: make(chan struct{}, 1),
		done:  make(chan struct{}),
	}
}

// RemotePK returns the public key the transport has authenticated for the peer,
// blank when it has none. For a dialed connection it is the key that was dialed.
func (c *Connection) RemotePK() cipher.PubKey { return c.remotePK }

func (c *Connection) remotePKSet(pk cipher.PubKey) *Connection {
	c.remotePK = pk
	return c
}

// GetRemoteAddr returns the remote address of the connection.
func (c *Connection) GetRemoteAddr() net.Addr {
	return c.conn.RemoteAddr()
}

// TCP returns true if this is a TCP connection.
func (c *Connection) TCP() bool {
	return c.tcp
}

// Closed returns true if the connection has been closed.
func (c *Connection) Closed() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.closed
}

// Close closes the connection.
func (c *Connection) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	// Set a read deadline before Close, since Close alone does not wake a Read on a half-dead
	// dmsg stream. Under mu so a ReadFrame timeout cannot clear it.
	c.conn.SetReadDeadline(time.Now()) //nolint:errcheck,gosec
	c.mu.Unlock()
	c.conn.Close() //nolint:errcheck,gosec
	close(c.done)
	c.qmu.Lock()
	clear(c.q)
	c.q, c.qhead = nil, 0
	c.qmu.Unlock()
}

// Interrupt makes ReadFrame return ErrInterrupted. Queued frames are written before the
// close, since some carriers ignore read deadlines.
func (c *Connection) Interrupt() {
	c.mu.Lock()
	if c.closed || c.interrupted {
		c.mu.Unlock()
		return
	}
	c.interrupted = true
	c.conn.SetReadDeadline(time.Now()) //nolint:errcheck,gosec
	c.mu.Unlock()
	if !c.writing.Load() {
		c.Close()
		return
	}
	// A writer stuck on a dead stream must not keep the reader parked.
	time.AfterFunc(interruptDrainTimeout, c.Close)
}

func (c *Connection) isInterrupted() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.interrupted
}

func (c *Connection) setReadDeadline(t time.Time) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.closed || c.interrupted {
		return ErrInterrupted
	}
	return c.conn.SetReadDeadline(t)
}

// ReadFrame reads one frame, with a timeout if above zero (os.IsTimeout). A failed read
// closes the conn, except after Interrupt, which leaves writes to the owner.
func (c *Connection) ReadFrame(timeout time.Duration) ([]byte, error) {
	c.rmu.Lock()
	defer c.rmu.Unlock()
	b, err := c.readFrame(timeout)
	if err != nil {
		c.mu.RLock()
		stopped := c.closed || c.interrupted
		c.mu.RUnlock()
		if stopped {
			return nil, ErrInterrupted
		}
		c.Close()
	}
	return b, err
}

func (c *Connection) readFrame(timeout time.Duration) ([]byte, error) {
	if timeout > 0 {
		if err := c.setReadDeadline(time.Now().Add(timeout)); err != nil {
			return nil, err
		}
		defer c.setReadDeadline(time.Time{}) //nolint:errcheck
	}
	var header [4]byte
	if _, err := io.ReadFull(c.conn, header[:]); err != nil {
		return nil, err
	}
	length := binary.BigEndian.Uint32(header[:])
	if length == 0 || length > maxFrameSize {
		return nil, errors.New("cxo transport: invalid frame length")
	}
	return readGrowing(c.conn, int(length))
}

// readGrowing reads size bytes. The buffer grows with what arrives, so that a
// header alone does not make us allocate the whole frame.
func readGrowing(r io.Reader, size int) ([]byte, error) {
	payload := make([]byte, min(size, 1<<20))
	for done := 0; ; {
		if _, err := io.ReadFull(r, payload[done:]); err != nil {
			return nil, err
		}
		if done = len(payload); done == size {
			return payload, nil
		}
		grown := make([]byte, min(size, 4*done))
		copy(grown, payload)
		payload = grown
	}
}

// QueueFrame queues f unless sendQueueLen frames are already waiting, and
// starts the writer unless one is running. It never blocks.
func (c *Connection) QueueFrame(f Frame) bool {
	c.qmu.Lock()
	if len(c.q)-c.qhead >= sendQueueLen {
		c.qmu.Unlock()
		return false
	}
	if c.qhead > 0 && len(c.q) == cap(c.q) {
		n := copy(c.q, c.q[c.qhead:])
		clear(c.q[n:])
		c.q, c.qhead = c.q[:n], 0
	}
	c.q = append(c.q, f)
	start := !c.writing.Load()
	if start {
		c.writing.Store(true)
	}
	c.qmu.Unlock()
	if start {
		go c.writeLoop()
	}
	return true
}

// SendFrame queues f, waiting up to timeout while full. It returns ErrSendTimeout, or
// ErrSendStopped if stop closes first.
func (c *Connection) SendFrame(f Frame, stop <-chan struct{}, timeout time.Duration) error {
	if c.QueueFrame(f) {
		return nil
	}
	t := time.NewTimer(timeout)
	defer t.Stop()
	for {
		select {
		case <-c.space:
			if c.QueueFrame(f) {
				c.signalSpace() // another sender may be waiting too
				return nil
			}
		case <-stop:
			return ErrSendStopped
		case <-t.C:
			return ErrSendTimeout
		}
	}
}

func (c *Connection) signalSpace() {
	select {
	case c.space <- struct{}{}:
	default:
	}
}

func (c *Connection) queued() int {
	c.qmu.Lock()
	defer c.qmu.Unlock()
	return len(c.q) - c.qhead
}

func (c *Connection) writeLoop() {
	for {
		select {
		case <-c.done:
			return
		default:
		}
		c.qmu.Lock()
		if c.qhead == len(c.q) {
			c.q, c.qhead = nil, 0
			c.writing.Store(false)
			c.qmu.Unlock()
			if c.isInterrupted() {
				c.Close()
			}
			return
		}
		f := c.q[c.qhead]
		c.q[c.qhead] = Frame{}
		c.qhead++
		c.qmu.Unlock()
		c.signalSpace()
		if err := c.writeFrame(f); err != nil {
			// writing stays set, so no new writer starts on a dead conn.
			c.Close()
			return
		}
	}
}

// writeFrame writes the length and Head, then the possibly shared Body without copying.
func (c *Connection) writeFrame(f Frame) error {
	prefix := make([]byte, 4+len(f.Head))
	binary.BigEndian.PutUint32(prefix, uint32(len(f.Head)+len(f.Body))) //nolint:gosec
	copy(prefix[4:], f.Head)
	if _, err := c.conn.Write(prefix); err != nil {
		return err
	}
	if len(f.Body) > 0 {
		if _, err := c.conn.Write(f.Body); err != nil {
			return err
		}
	}
	return nil
}
