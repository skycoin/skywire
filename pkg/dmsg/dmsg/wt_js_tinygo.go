//go:build js && wasm

// Package dmsg pkg/dmsg/dmsg/wt_js_tinygo.go c1-net-dmsg
//
// for TinyGo browsers. It uses the native WebTransport API via syscall/js, and the server is
// pinned by cert hash, so no CA is needed.
package dmsg

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"syscall/js"
	"time"

	"github.com/0magnet/yamux"

	"github.com/skycoin/skywire/pkg/dmsg/disc"
)

// dialSessionWT dials Server.AddressWT with the browser WebTransport API and builds a
// yamux+Noise session over one stream.
func (ce *Client) dialSessionWT(ctx context.Context, entry *disc.Entry) (ClientSession, error) {
	conn, err := dialWebTransportJS(ctx, entry.Server.AddressWT, entry.Server.CertHashWT, entry.Server.CertHashWTNext)
	if err != nil {
		return ClientSession{}, fmt.Errorf("wt(js): dial %q: %w", entry.Server.AddressWT, err)
	}

	dSes, err := makeClientSession(&ce.EntityCommon, ce.porter, conn, entry.Static)
	if err != nil {
		conn.Close() //nolint:errcheck,gosec
		return ClientSession{}, err
	}
	dSes.sm.yamux, err = yamux.Client(conn, YamuxConfig())
	if err != nil {
		conn.Close() //nolint:errcheck,gosec
		return ClientSession{}, err
	}
	ce.log.Infof("wt stream session initial for %s", dSes.RemotePK().String())
	return dSes, nil
}

// awaitJS parks the goroutine until the promise p settles, returning its value or the
// rejection as an error.
func awaitJS(p js.Value) (js.Value, error) {
	ch := make(chan struct{})
	var res js.Value
	var rejErr error
	onOK := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) > 0 {
			res = args[0]
		}
		close(ch)
		return nil
	})
	onErr := js.FuncOf(func(_ js.Value, args []js.Value) any {
		msg := "promise rejected"
		if len(args) > 0 {
			msg = jsReason(args[0])
		}
		rejErr = errors.New(msg)
		close(ch)
		return nil
	})
	p.Call("then", onOK).Call("catch", onErr)
	<-ch
	onOK.Release()
	onErr.Release()
	return res, rejErr
}

// dialWebTransportJS opens a WebTransport to url pinning every hash in certHashHex (any may
// match) and returns one bidirectional stream.
func dialWebTransportJS(ctx context.Context, url string, certHashHex ...string) (*wtConnJS, error) {
	ctor := js.Global().Get("WebTransport")
	if !ctor.Truthy() {
		return nil, errors.New("no WebTransport constructor in this JS environment")
	}

	// serverCertificateHashes: [{ algorithm: "sha-256", value: Uint8Array }, ...]
	hashes := js.Global().Get("Array").New()
	for _, h := range certHashHex {
		if h == "" {
			continue // an older server advertises no next hash
		}
		wantHash, err := hex.DecodeString(h)
		if err != nil || len(wantHash) != 32 {
			return nil, fmt.Errorf("invalid cert hash %q", h)
		}
		hashU8 := js.Global().Get("Uint8Array").New(len(wantHash))
		js.CopyBytesToJS(hashU8, wantHash)
		hashEntry := js.Global().Get("Object").New()
		hashEntry.Set("algorithm", "sha-256")
		hashEntry.Set("value", hashU8)
		hashes.Call("push", hashEntry)
	}
	if hashes.Length() == 0 {
		return nil, errors.New("no cert hash to pin")
	}
	opts := js.Global().Get("Object").New()
	opts.Set("serverCertificateHashes", hashes)

	wt := ctor.New(url, opts)

	// Honor ctx during the ready/open handshakes by racing a watcher that
	// closes the transport on cancellation (which rejects the pending promises).
	watchDone := make(chan struct{})
	defer close(watchDone)
	if ctx.Done() != nil {
		go func() {
			select {
			case <-ctx.Done():
				wt.Call("close")
			case <-watchDone:
			}
		}()
	}

	if _, err := awaitJS(wt.Get("ready")); err != nil {
		return nil, fmt.Errorf("ready: %w", err)
	}
	streamV, err := awaitJS(wt.Call("createBidirectionalStream"))
	if err != nil {
		wt.Call("close")
		return nil, fmt.Errorf("open stream: %w", err)
	}
	if err := ctx.Err(); err != nil {
		wt.Call("close")
		return nil, err
	}

	c := &wtConnJS{
		wt:     wt,
		reader: streamV.Get("readable").Call("getReader"),
		writer: streamV.Get("writable").Call("getWriter"),
		addr:   wsAddr(url),
		notify: make(chan struct{}),
	}
	go c.readPump()
	return c, nil
}

// wtWriteQueueMax is how many bytes may wait for the browser before Write blocks.
const wtWriteQueueMax = 256 << 10

// wtCloseFlush bounds how long Close waits for queued bytes.
const wtCloseFlush = 2 * time.Second

// wtConnJS adapts a WebTransport stream to net.Conn. One pump goroutine buffers reads, and
// another writes what Write queued, since a promise per packet is slow.
type wtConnJS struct {
	wt     js.Value
	reader js.Value
	writer js.Value
	addr   wsAddr

	released sync.Once // the browser's object was told to close

	mu        sync.Mutex
	buf       []byte
	notify    chan struct{}
	closed    bool
	closeErr  error
	rDeadline time.Time
	wDeadline time.Time
	out       []byte // queued by Write, not yet given to the browser
	writing   bool   // writePump runs
}

// readPump loops reader.read() and appends inbound bytes until done/error/close.
func (c *wtConnJS) readPump() {
	for {
		v, err := awaitJS(c.reader.Call("read"))
		if err != nil {
			c.fail(err)
			return
		}
		if v.Get("done").Bool() {
			c.fail(io.EOF)
			return
		}
		val := v.Get("value") // Uint8Array
		b := make([]byte, val.Get("length").Int())
		js.CopyBytesToGo(b, val)
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return
		}
		c.buf = append(c.buf, b...)
		c.wake()
		c.mu.Unlock()
	}
}

// wake broadcasts to blocked readers. Caller must hold c.mu.
func (c *wtConnJS) wake() {
	close(c.notify)
	c.notify = make(chan struct{})
}

func (c *wtConnJS) fail(err error) {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		c.closeErr = err
		c.wake()
	}
	c.mu.Unlock()
}

func (c *wtConnJS) Read(p []byte) (int, error) {
	for {
		c.mu.Lock()
		if len(c.buf) > 0 {
			n := copy(p, c.buf)
			c.buf = c.buf[n:]
			c.mu.Unlock()
			return n, nil
		}
		if c.closed {
			err := c.closeErr
			c.mu.Unlock()
			if err == nil {
				err = io.EOF
			}
			return 0, err
		}
		notify := c.notify
		deadline := c.rDeadline
		c.mu.Unlock()

		var timeout <-chan time.Time
		if !deadline.IsZero() {
			d := time.Until(deadline)
			if d <= 0 {
				return 0, wsTimeoutError{}
			}
			t := time.NewTimer(d)
			defer t.Stop()
			timeout = t.C
		}
		select {
		case <-notify:
		case <-timeout:
			return 0, wsTimeoutError{}
		}
	}
}

// Write queues p. It blocks while the queue is full, up to the write deadline. A write that
// stalls in the browser past the deadline fails the connection.
func (c *wtConnJS) Write(p []byte) (int, error) {
	for {
		c.mu.Lock()
		if c.closed {
			err := c.closeErr
			c.mu.Unlock()
			if err == nil {
				err = net.ErrClosed
			}
			return 0, err
		}
		deadline := c.wDeadline
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			c.mu.Unlock()
			return 0, wsTimeoutError{}
		}
		if len(c.out) < wtWriteQueueMax {
			c.out = append(c.out, p...)
			if !c.writing {
				c.writing = true
				go c.writePump()
			}
			c.mu.Unlock()
			return len(p), nil
		}
		notify := c.notify
		c.mu.Unlock()

		if deadline.IsZero() {
			<-notify
			continue
		}
		t := time.NewTimer(time.Until(deadline))
		select {
		case <-notify:
		case <-t.C:
		}
		t.Stop()
	}
}

// writePump hands the queued bytes to the browser until none are left.
func (c *wtConnJS) writePump() {
	for {
		c.mu.Lock()
		b := c.out
		if len(b) == 0 {
			c.writing = false
			c.wake()
			c.mu.Unlock()
			return
		}
		c.out = nil
		deadline := c.wDeadline
		c.wake()
		c.mu.Unlock()

		if err := c.writeAwait(b, deadline); err != nil {
			c.mu.Lock()
			c.out, c.writing = nil, false
			c.wake()
			c.mu.Unlock()
			c.fail(err)
			return
		}
	}
}

// writeAwait writes b and waits until the browser took it.
func (c *wtConnJS) writeAwait(b []byte, deadline time.Time) error {
	stop, timedOut, err := c.armWriteDeadline(deadline)
	if err != nil {
		return err
	}
	defer stop()
	u8 := js.Global().Get("Uint8Array").New(len(b))
	js.CopyBytesToJS(u8, b)
	if _, err := awaitJS(c.writer.Call("write", u8)); err != nil {
		if timedOut() {
			return wsTimeoutError{}
		}
		return err
	}
	return nil
}

// armWriteDeadline aborts the writer once deadline passes, which rejects a write
// still waiting on the peer, as WebTransport has no per-write cancel.
func (c *wtConnJS) armWriteDeadline(deadline time.Time) (stop func(), timedOut func() bool, err error) {
	if deadline.IsZero() {
		return func() {}, func() bool { return false }, nil
	}
	d := time.Until(deadline)
	if d <= 0 {
		return nil, nil, wsTimeoutError{}
	}
	var fired atomic.Bool
	t := time.NewTimer(d)
	done := make(chan struct{})
	go func() {
		select {
		case <-t.C:
			fired.Store(true)
			c.writer.Call("abort")
		case <-done:
		}
	}()
	return func() { t.Stop(); close(done) }, fired.Load, nil
}

func (c *wtConnJS) Close() error {
	defer c.released.Do(func() { go c.closeFlushed() })
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	if c.closeErr == nil {
		c.closeErr = net.ErrClosed
	}
	c.wake()
	c.mu.Unlock()
	return nil
}

// closeFlushed closes the browser's object after the queued bytes went out.
func (c *wtConnJS) closeFlushed() {
	t := time.NewTimer(wtCloseFlush)
	defer t.Stop()
	for expired := false; !expired; {
		c.mu.Lock()
		writing, notify := c.writing, c.notify
		c.mu.Unlock()
		if !writing {
			break
		}
		select {
		case <-notify:
		case <-t.C:
			expired = true
		}
	}
	c.wt.Call("close")
}

func (c *wtConnJS) LocalAddr() net.Addr  { return c.addr }
func (c *wtConnJS) RemoteAddr() net.Addr { return c.addr }

func (c *wtConnJS) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.rDeadline = t
	c.wake()
	c.mu.Unlock()
	return nil
}
func (c *wtConnJS) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.wDeadline = t
	c.mu.Unlock()
	return nil
}
func (c *wtConnJS) SetDeadline(t time.Time) error {
	if err := c.SetWriteDeadline(t); err != nil {
		return err
	}
	return c.SetReadDeadline(t)
}

// DialWebTransportJS dials url pinning any of certHashHex (lowercase SHA-256 hex) and
// returns one stream. Exported for the WT transport carrier.
func DialWebTransportJS(ctx context.Context, url string, certHashHex ...string) (net.Conn, error) {
	return dialWebTransportJS(ctx, url, certHashHex...)
}

// jsReason is the text of a promise rejection reason. A reason can be any
// value, undefined included, and Get on undefined panics.
func jsReason(v js.Value) string {
	if v.Type() == js.TypeObject {
		if m := v.Get("message"); m.Type() == js.TypeString {
			return m.String()
		}
	}
	return js.Global().Call("String", v).String()
}
