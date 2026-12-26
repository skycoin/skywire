//go:build js && wasm

// Package network pkg/transport/network/webrtc_browser.go c2-net-transport
//
// Browser WebRTC carrier over syscall/js, for all js/wasm builds, as pion needs `window`,
// which workers lack. Wire format matches the native carrier.
package network

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"syscall/js"
	"time"
)

// awaitJS blocks until the JS promise p settles, returning its resolved value or
// an error built from the rejection reason.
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
			if m := args[0].Get("message"); m.Type() == js.TypeString {
				msg = m.String()
			} else {
				msg = args[0].Call("toString").String()
			}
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

// iceServersJS builds the RTCPeerConnection iceServers array from URLs (or a
// falsy value for none).
func iceServersJS(iceURLs []string) js.Value {
	if len(iceURLs) == 0 {
		return js.Undefined()
	}
	arr := js.Global().Get("Array").New()
	for _, u := range iceURLs {
		s := js.Global().Get("Object").New()
		s.Set("urls", u)
		arr.Call("push", s)
	}
	return arr
}

// newPeerConnection prefers the main-thread proxy (globalThis.__skywireRTC), else
// RTCPeerConnection. With neither it errors so other types are tried.
func newPeerConnection(iceServers js.Value) (js.Value, error) {
	if b := js.Global().Get("__skywireRTC"); b.Truthy() {
		return b.Call("newPC", iceServers), nil
	}
	rtcPC := js.Global().Get("RTCPeerConnection")
	if !rtcPC.Truthy() {
		return js.Value{}, errors.New("webrtc: RTCPeerConnection unavailable in this runtime")
	}
	cfg := js.Global().Get("Object").New()
	if iceServers.Truthy() {
		cfg.Set("iceServers", iceServers)
	}
	// syscall/js panics when a constructor throws, such as at Chrome's PeerConnection cap, so
	// recover rather than kill the runtime.
	var pc js.Value
	err := func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("webrtc: new RTCPeerConnection: %v", r)
			}
		}()
		pc = rtcPC.New(cfg)
		return nil
	}()
	if err != nil {
		return js.Value{}, err
	}
	return pc, nil
}

// wireLocalCandidates trickles local ICE candidates to the peer. Call unwire, or the handler
// keeps sc and its stream alive.
func wireLocalCandidates(pc js.Value, sc *signalConn) (unwire func()) {
	onCand := js.FuncOf(func(_ js.Value, args []js.Value) any {
		cand := args[0].Get("candidate")
		if !cand.Truthy() {
			return nil // null candidate = gathering complete
		}
		mid := ""
		if v := cand.Get("sdpMid"); v.Truthy() {
			mid = v.String()
		}
		line := 0
		if v := cand.Get("sdpMLineIndex"); v.Truthy() {
			line = v.Int()
		}
		msg := signalMsg{Type: "candidate", Candidate: cand.Get("candidate").String(), SDPMid: mid, SDPMLine: line}
		// A JS callback that blocks freezes the whole worker until it returns,
		// and this write can wait on the network, so it runs on its own goroutine.
		go sc.send(msg) //nolint:errcheck
		return nil
	})
	pc.Set("onicecandidate", onCand)
	return func() {
		pc.Set("onicecandidate", js.Null())
		onCand.Release()
	}
}

// pumpRemoteSignals applies signaling messages to pc (onOffer is nil for the offerer).
// Candidates before the remote description are buffered.
func pumpRemoteSignals(ctx context.Context, pc js.Value, sc *signalConn, onOffer func(sdp string) error) {
	remoteSet := false
	var queued []signalMsg
	addCand := func(m signalMsg) {
		cand := js.Global().Get("Object").New()
		cand.Set("candidate", m.Candidate)
		cand.Set("sdpMid", m.SDPMid)
		cand.Set("sdpMLineIndex", m.SDPMLine)
		_, _ = awaitJS(pc.Call("addIceCandidate", cand)) //nolint:errcheck
	}
	flush := func() {
		remoteSet = true
		for _, c := range queued {
			addCand(c)
		}
		queued = nil
	}
	for {
		if ctx.Err() != nil {
			return
		}
		m, err := sc.recv()
		if err != nil {
			return
		}
		switch m.Type {
		case "offer":
			if onOffer != nil {
				if err := onOffer(m.SDP); err == nil {
					flush()
				}
			}
		case "answer":
			desc := map[string]any{"type": "answer", "sdp": m.SDP}
			if _, err := awaitJS(pc.Call("setRemoteDescription", desc)); err == nil {
				flush()
			}
		case "candidate":
			if remoteSet {
				addCand(m)
			} else {
				queued = append(queued, m)
			}
		}
	}
}

// webrtcDial is the offerer. It creates the DataChannel, exchanges offer and answer and
// returns once the channel is open.
func webrtcDial(ctx context.Context, signal io.ReadWriteCloser, iceURLs []string, announce func(string)) (net.Conn, error) {
	sc := newSignalConn(signal, iceURLs, announce)
	pc, err := newPeerConnection(iceServersJS(iceURLs))
	if err != nil {
		return nil, err
	}
	dc := pc.Call("createDataChannel", "skywire", map[string]any{"ordered": true})
	conn := newWebRTCConn(dc, pc, signal)
	// Every failure must release the peer connection, as the page has a hard budget of them.
	established := false
	defer func() {
		if !established {
			conn.Close() //nolint:errcheck,gosec // closes dc + pc + signal
		}
	}()

	defer wireLocalCandidates(pc, sc)()
	go pumpRemoteSignals(ctx, pc, sc, nil)

	offer, err := awaitJS(pc.Call("createOffer"))
	if err != nil {
		return nil, fmt.Errorf("webrtc: createOffer: %w", err)
	}
	if _, err := awaitJS(pc.Call("setLocalDescription", offer)); err != nil {
		return nil, fmt.Errorf("webrtc: setLocalDescription: %w", err)
	}
	if err := sc.send(signalMsg{Type: "offer", SDP: offer.Get("sdp").String()}); err != nil {
		return nil, fmt.Errorf("webrtc: send offer: %w", err)
	}
	if err := conn.waitOpen(ctx); err != nil {
		return nil, err
	}
	established = true
	conn.releaseSignaling()
	return conn, nil
}

// webrtcAccept is the ANSWERER: wait for the offer on the signaling stream, answer
// it, and return the DataChannel (delivered via pc.ondatachannel) once open.
func webrtcAccept(ctx context.Context, signal io.ReadWriteCloser, iceURLs []string, announce func(string)) (net.Conn, error) {
	sc := newSignalConn(signal, iceURLs, announce)
	pc, err := newPeerConnection(iceServersJS(iceURLs))
	if err != nil {
		return nil, err
	}
	// An accept that never completes must release its peer connection too.
	established := false
	defer func() {
		if !established {
			pc.Call("close")
		}
	}()
	dcCh := make(chan js.Value, 1)
	onDC := js.FuncOf(func(_ js.Value, args []js.Value) any {
		select {
		case dcCh <- args[0].Get("channel"):
		default:
		}
		return nil
	})
	pc.Set("ondatachannel", onDC)
	defer func() {
		pc.Set("ondatachannel", js.Null())
		onDC.Release()
	}()

	defer wireLocalCandidates(pc, sc)()
	go pumpRemoteSignals(ctx, pc, sc, func(offerSDP string) error {
		desc := map[string]any{"type": "offer", "sdp": offerSDP}
		if _, err := awaitJS(pc.Call("setRemoteDescription", desc)); err != nil {
			return fmt.Errorf("setRemoteDescription(offer): %w", err)
		}
		answer, err := awaitJS(pc.Call("createAnswer"))
		if err != nil {
			return fmt.Errorf("createAnswer: %w", err)
		}
		if _, err := awaitJS(pc.Call("setLocalDescription", answer)); err != nil {
			return fmt.Errorf("setLocalDescription(answer): %w", err)
		}
		return sc.send(signalMsg{Type: "answer", SDP: answer.Get("sdp").String()})
	})

	select {
	case dc := <-dcCh:
		conn := newWebRTCConn(dc, pc, signal)
		if err := conn.waitOpen(ctx); err != nil {
			conn.Close() //nolint:errcheck,gosec // closes pc too; the defer's second close is a no-op
			return nil, err
		}
		established = true
		conn.releaseSignaling()
		return conn, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// webRTCConn adapts an RTCDataChannel to net.Conn. Close tears down the channel, peer
// connection and signaling stream.
type webRTCConn struct {
	dc     js.Value
	pc     js.Value
	signal io.Closer

	mu        sync.Mutex
	buf       []byte
	notify    chan struct{}
	openCh    chan struct{}
	openOnce  sync.Once
	openErr   error
	closed    bool
	released  bool
	closeErr  error
	rDeadline time.Time
	wDeadline time.Time

	handlers []js.Func
}

// Write waits above dcHighWater until the queue drains below dcLowWater, as an unbounded
// queue adds delay and browsers close the channel.
const (
	dcHighWater = 1 << 20
	dcLowWater  = 256 << 10
	// dcReadHighWater is how much unread data a channel may hold.
	dcReadHighWater = 16 << 20
)

// sendQueueFull reports a queue above dcHighWater. The worker's proxy channel reports
// bufferedHigh instead (exec-worker.js).
func (c *webRTCConn) sendQueueFull() bool {
	if c.dc.Get("bufferedHigh").Truthy() {
		return true
	}
	n := c.dc.Get("bufferedAmount")
	return n.Type() == js.TypeNumber && n.Int() > dcHighWater
}

func newWebRTCConn(dc, pc js.Value, signal io.Closer) *webRTCConn {
	dc.Set("binaryType", "arraybuffer")
	c := &webRTCConn{dc: dc, pc: pc, signal: signal, notify: make(chan struct{}), openCh: make(chan struct{})}

	onOpen := js.FuncOf(func(js.Value, []js.Value) any {
		c.openOnce.Do(func() { close(c.openCh) })
		return nil
	})
	onMsg := js.FuncOf(func(_ js.Value, args []js.Value) any {
		u8 := js.Global().Get("Uint8Array").New(args[0].Get("data"))
		b := make([]byte, u8.Length())
		js.CopyBytesToGo(b, u8)
		c.mu.Lock()
		c.buf = append(c.buf, b...)
		full := len(c.buf) > dcReadHighWater
		c.wake()
		c.mu.Unlock()
		if full {
			// A callback cannot wait for the reader, as the native build does.
			c.fail(errors.New("datachannel: received data is not being read"))
		}
		return nil
	})
	onClose := js.FuncOf(func(js.Value, []js.Value) any {
		c.fail(io.EOF)
		c.openOnce.Do(func() { c.openErr = errors.New("datachannel closed before open"); close(c.openCh) })
		return nil
	})
	onErr := js.FuncOf(func(js.Value, []js.Value) any {
		c.fail(errors.New("datachannel error"))
		c.openOnce.Do(func() { c.openErr = errors.New("datachannel error before open"); close(c.openCh) })
		return nil
	})
	// Wakes a Write waiting for the send queue to drain. It only signals:
	// a callback that blocks would stall the whole worker.
	onLow := js.FuncOf(func(js.Value, []js.Value) any {
		c.mu.Lock()
		c.wake()
		c.mu.Unlock()
		return nil
	})
	c.handlers = []js.Func{onOpen, onMsg, onClose, onErr, onLow}
	dc.Set("onopen", onOpen)
	dc.Set("onmessage", onMsg)
	dc.Set("onclose", onClose)
	dc.Set("onerror", onErr)
	dc.Set("bufferedAmountLowThreshold", dcLowWater)
	dc.Set("onbufferedamountlow", onLow)

	if dc.Get("readyState").String() == "open" {
		c.openOnce.Do(func() { close(c.openCh) })
	}
	return c
}

func (c *webRTCConn) waitOpen(ctx context.Context) error {
	select {
	case <-c.openCh:
		return c.openErr
	case <-ctx.Done():
		c.Close() //nolint:errcheck,gosec
		return ctx.Err()
	}
}

func (c *webRTCConn) wake() { close(c.notify); c.notify = make(chan struct{}) }

func (c *webRTCConn) fail(err error) {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		c.closeErr = err
		c.wake()
	}
	c.mu.Unlock()
}

func (c *webRTCConn) Read(p []byte) (int, error) {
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
				return 0, wrtcTimeout{}
			}
			t := time.NewTimer(d)
			defer t.Stop()
			timeout = t.C
		}
		select {
		case <-notify:
		case <-timeout:
			return 0, wrtcTimeout{}
		}
	}
}

func (c *webRTCConn) Write(p []byte) (int, error) {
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
		if !c.sendQueueFull() {
			c.mu.Unlock()
			break
		}
		notify := c.notify
		deadline := c.wDeadline
		c.mu.Unlock()

		var timer *time.Timer
		var timeout <-chan time.Time
		if !deadline.IsZero() {
			d := time.Until(deadline)
			if d <= 0 {
				return 0, wrtcTimeout{}
			}
			timer = time.NewTimer(d)
			timeout = timer.C
		}
		select {
		case <-notify:
		case <-timeout:
			return 0, wrtcTimeout{}
		}
		if timer != nil {
			timer.Stop()
		}
	}
	u8 := js.Global().Get("Uint8Array").New(len(p))
	js.CopyBytesToJS(u8, p)
	c.dc.Call("send", u8)
	return len(p), nil
}

func (c *webRTCConn) Close() error {
	c.mu.Lock()
	// The peer may have ended the channel before, which frees nothing here.
	if c.released {
		c.mu.Unlock()
		return nil
	}
	c.released = true
	if !c.closed {
		c.closed = true
		c.closeErr = net.ErrClosed
		c.wake()
	}
	signal := c.signal
	c.signal = nil
	c.mu.Unlock()
	c.dc.Call("close")
	c.pc.Call("close")
	if signal != nil {
		signal.Close() //nolint:errcheck,gosec
	}
	// An unreleased js.Func keeps this conn in memory for good.
	for _, ev := range []string{"onopen", "onmessage", "onclose", "onerror", "onbufferedamountlow"} {
		c.dc.Set(ev, js.Null())
	}
	for _, h := range c.handlers {
		h.Release()
	}
	c.handlers = nil
	return nil
}

// releaseSignaling closes the dmsg signaling stream once the DataChannel is
// open, as the native build does: nothing reads it after that.
func (c *webRTCConn) releaseSignaling() {
	c.mu.Lock()
	signal := c.signal
	c.signal = nil
	c.mu.Unlock()
	if signal != nil {
		signal.Close() //nolint:errcheck,gosec
	}
}

func (c *webRTCConn) LocalAddr() net.Addr  { return webrtcAddr{} }
func (c *webRTCConn) RemoteAddr() net.Addr { return webrtcAddr{} }

func (c *webRTCConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.rDeadline = t
	c.wake()
	c.mu.Unlock()
	return nil
}
func (c *webRTCConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.wDeadline = t
	c.wake()
	c.mu.Unlock()
	return nil
}

func (c *webRTCConn) SetDeadline(t time.Time) error {
	_ = c.SetWriteDeadline(t) //nolint:errcheck // never fails
	return c.SetReadDeadline(t)
}

type wrtcTimeout struct{}

func (wrtcTimeout) Error() string   { return "webrtc: i/o timeout" }
func (wrtcTimeout) Timeout() bool   { return true }
func (wrtcTimeout) Temporary() bool { return true }
