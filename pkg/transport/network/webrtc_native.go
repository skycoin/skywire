//go:build !(js && wasm) && (!tinygo || linux)

// Package network pkg/transport/network/webrtc_native.go c2-net-transport
//
// Native WebRTC carrier via pion, signaled over dmsg. It interoperates with the browser
// carrier.
package network

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/0magnet/webrtc/v4"
	"github.com/0magnet/webrtc/v4/pkg/datachannel"
	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"

	"github.com/skycoin/skywire/pkg/logging"
)

// wrtcLog logs signaling milestones and ICE candidates, as a failed dial otherwise only times
// out.
var wrtcLog = logging.MustGetLogger("webrtc")

// dcLabel is the DataChannel label both peers agree on (matches the browser).
const dcLabel = "skywire"

// dcReadBuf bounds one SCTP message. pion returns ErrShortBuffer for larger ones, so it must
// exceed the largest frame (64 KiB).
const dcReadBuf = 96 * 1024

// dcReadHighWater is how much unread data makes readPump wait for the reader.
const dcReadHighWater = 4 << 20

// sctpReceiveBufferBytes raises the SCTP receive window from pion's 1 MiB, which capped
// throughput to about 1 MB/s at high RTT and stalled transfers.
const sctpReceiveBufferBytes = 16 * 1024 * 1024

// newWebRTCAPI builds a pion API with detached DataChannels (so we get an
// io.ReadWriteCloser to adapt to net.Conn instead of pion's callback model).
func newWebRTCAPI(mux ice.UDPMux) *webrtc.API {
	se := webrtc.SettingEngine{}
	se.DetachDataChannels()
	// Block writes until SCTP takes the previous one, or the queue grows without bound and the
	// write deadline is useless.
	se.EnableDataChannelBlockWrite(true)
	// Raise the SCTP receive window off its 1 MiB default so a high-BDP mesh path
	// isn't flow-control throttled/stalled — see sctpReceiveBufferBytes.
	se.SetSCTPMaxReceiveBufferSize(sctpReceiveBufferBytes)
	// Take a loss for congestion only when a queue or heavy loss shows it, or a mobile network
	// with a little random loss holds the channel near an empty window.
	se.SetSCTPLossTolerance(true)
	// Disable mDNS, about 14 goroutines per PeerConnection, as peers are found by key. This loses
	// same-LAN browser ".local" candidates.
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	// Without these every PeerConnection bound a socket, and a reader, on each
	// docker, veth and tunnel address. 46 transports held ~1000 UDP sockets.
	se.SetInterfaceFilter(keepICEInterface)
	se.SetIPFilter(keepICEIP)
	if mux != nil {
		se.SetICEUDPMux(mux)
	}
	// Data channels only, so no codecs. The empty interceptor registry is needed too, or pion
	// adds defaults that spawn goroutines per PeerConnection.
	return webrtc.NewAPI(
		webrtc.WithSettingEngine(se),
		webrtc.WithMediaEngine(&webrtc.MediaEngine{}),
		webrtc.WithInterceptorRegistry(&interceptor.Registry{}),
	)
}

func webrtcConfig(iceURLs []string) webrtc.Configuration {
	cfg := webrtc.Configuration{}
	if len(iceURLs) > 0 {
		cfg.ICEServers = []webrtc.ICEServer{{URLs: iceURLs}}
	}
	return cfg
}

// wireLocalCandidates forwards locally-gathered ICE candidates to the peer over
// the signaling channel (trickle ICE).
func wireLocalCandidates(pc *webrtc.PeerConnection, sc *signalConn) {
	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return // nil candidate = gathering complete
		}
		init := c.ToJSON()
		mid := ""
		if init.SDPMid != nil {
			mid = *init.SDPMid
		}
		line := 0
		if init.SDPMLineIndex != nil {
			line = int(*init.SDPMLineIndex)
		}
		wrtcLog.Debugf("webrtc: gathered local candidate: %s", init.Candidate)
		_ = sc.send(signalMsg{Type: "candidate", Candidate: init.Candidate, SDPMid: mid, SDPMLine: line}) //nolint:errcheck
	})
}

// pumpRemoteSignals applies signaling messages to pc (onOffer is nil for the offerer). Early
// ICE candidates are buffered until the remote description is set.
func pumpRemoteSignals(ctx context.Context, pc *webrtc.PeerConnection, sc *signalConn, onOffer func(sdp string) error) {
	remoteSet := false
	var queued []signalMsg
	addCand := func(m signalMsg) {
		mid := m.SDPMid
		line := uint16(m.SDPMLine)                                                                                  //nolint:gosec
		_ = pc.AddICECandidate(webrtc.ICECandidateInit{Candidate: m.Candidate, SDPMid: &mid, SDPMLineIndex: &line}) //nolint:errcheck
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
			wrtcLog.Info("webrtc[answerer]: received offer")
			if onOffer != nil {
				if err := onOffer(m.SDP); err != nil {
					wrtcLog.WithError(err).Warn("webrtc[answerer]: onOffer failed")
				} else {
					flush()
				}
			}
		case "answer":
			wrtcLog.Info("webrtc[offerer]: received answer")
			if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: m.SDP}); err != nil {
				wrtcLog.WithError(err).Warn("webrtc[offerer]: set remote (answer) failed")
			} else {
				flush()
			}
		case "candidate":
			wrtcLog.Debugf("webrtc: received remote candidate (remoteSet=%t): %s", remoteSet, m.Candidate)
			if remoteSet {
				addCand(m)
			} else {
				queued = append(queued, m)
			}
		}
	}
}

// webrtcDial is the offerer. It exchanges offer, answer and candidates over sc and returns
// once the channel is open and detached.
func webrtcDial(ctx context.Context, signal io.ReadWriteCloser, iceURLs []string, announce func(string)) (net.Conn, error) {
	sc := newSignalConn(signal, iceURLs, announce)
	pc, err := newWebRTCAPI(iceDialMux.get()).NewPeerConnection(webrtcConfig(iceURLs))
	if err != nil {
		return nil, fmt.Errorf("webrtc: new peer connection: %w", err)
	}
	connCh := make(chan net.Conn, 1)
	errCh := make(chan error, 1)

	ordered := true
	dc, err := pc.CreateDataChannel(dcLabel, &webrtc.DataChannelInit{Ordered: &ordered})
	if err != nil {
		pc.Close() //nolint:errcheck,gosec
		return nil, fmt.Errorf("webrtc: create data channel: %w", err)
	}
	dc.OnOpen(func() {
		raw, derr := dc.Detach()
		if derr != nil {
			errCh <- derr
			return
		}
		releaseSignaling(signal)
		connCh <- newDCConn(raw, pc, nil)
	})

	wireLocalCandidates(pc, sc)
	go pumpRemoteSignals(ctx, pc, sc, nil)

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		pc.Close() //nolint:errcheck,gosec
		return nil, fmt.Errorf("webrtc: create offer: %w", err)
	}
	if err := pc.SetLocalDescription(offer); err != nil {
		pc.Close() //nolint:errcheck,gosec
		return nil, fmt.Errorf("webrtc: set local description: %w", err)
	}
	if err := sc.send(signalMsg{Type: "offer", SDP: offer.SDP}); err != nil {
		pc.Close() //nolint:errcheck,gosec
		return nil, fmt.Errorf("webrtc: send offer: %w", err)
	}
	return awaitConn(ctx, pc, connCh, errCh)
}

// webrtcAccept is the ANSWERER: wait for the offer on sc, answer it, and return
// the DataChannel (delivered via pc.OnDataChannel) once open and detached.
func webrtcAccept(ctx context.Context, signal io.ReadWriteCloser, iceURLs []string, announce func(string)) (net.Conn, error) {
	sc := newSignalConn(signal, iceURLs, announce)
	pc, err := newWebRTCAPI(iceAcceptMux.get()).NewPeerConnection(webrtcConfig(iceURLs))
	if err != nil {
		return nil, fmt.Errorf("webrtc: new peer connection: %w", err)
	}
	connCh := make(chan net.Conn, 1)
	errCh := make(chan error, 1)

	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		dc.OnOpen(func() {
			raw, derr := dc.Detach()
			if derr != nil {
				errCh <- derr
				return
			}
			releaseSignaling(signal)
			connCh <- newDCConn(raw, pc, nil)
		})
	})

	wireLocalCandidates(pc, sc)
	go pumpRemoteSignals(ctx, pc, sc, func(offerSDP string) error {
		if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offerSDP}); err != nil {
			return err
		}
		answer, err := pc.CreateAnswer(nil)
		if err != nil {
			return err
		}
		if err := pc.SetLocalDescription(answer); err != nil {
			return err
		}
		return sc.send(signalMsg{Type: "answer", SDP: answer.SDP})
	})

	return awaitConn(ctx, pc, connCh, errCh)
}

// awaitConn blocks until the DataChannel opens (connCh), errors (errCh), or ctx
// is done, cleaning up the peer connection on failure.
func awaitConn(ctx context.Context, pc *webrtc.PeerConnection, connCh chan net.Conn, errCh chan error) (net.Conn, error) {
	select {
	case conn := <-connCh:
		return conn, nil
	case err := <-errCh:
		pc.Close() //nolint:errcheck,gosec
		return nil, fmt.Errorf("webrtc: data channel: %w", err)
	case <-ctx.Done():
		pc.Close() //nolint:errcheck,gosec
		return nil, ctx.Err()
	}
}

// dcConn adapts a detached pion DataChannel to net.Conn. A pump goroutine buffers messages
// for deadline-aware Read.
type dcConn struct {
	raw    datachannel.ReadWriteCloser
	pc     *webrtc.PeerConnection
	signal io.Closer

	mu        sync.Mutex
	buf       []byte
	notify    chan struct{}
	closed    bool
	closeErr  error
	rDeadline time.Time
	// readRoom wakes readPump once a reader took something from a full buf.
	readRoom sync.Cond
	// pushFn is the PushSource notify, run on every wake.
	pushFn func()

	// relOnce guards the teardown of raw/pc/signal, which is NOT the same
	// event as closed. See release.
	relOnce sync.Once
}

// release frees the DataChannel, PeerConnection and signaling once. It has its own Once, as
// fail() ends the conn without freeing and Close must still free.
func (c *dcConn) release() {
	c.relOnce.Do(func() {
		c.raw.Close() //nolint:errcheck,gosec
		c.pc.Close()  //nolint:errcheck,gosec
		if c.signal != nil {
			c.signal.Close() //nolint:errcheck,gosec
		}
	})
}

func newDCConn(raw datachannel.ReadWriteCloser, pc *webrtc.PeerConnection, signal io.Closer) *dcConn {
	c := &dcConn{raw: raw, pc: pc, signal: signal, notify: make(chan struct{})}
	c.readRoom.L = &c.mu
	// Fail the conn when the PeerConnection is Failed or Closed, or Read blocks forever on a dead
	// path.
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateClosed {
			c.fail(fmt.Errorf("webrtc: peer connection %s", s))
			// Release here too, as Close may never come. Use a goroutine, since pc.Close() inside a pion
			// callback can deadlock.
			go c.release()
		}
	})
	go c.readPump()
	return c
}

func (c *dcConn) readPump() {
	buf := make([]byte, dcReadBuf)
	for {
		n, err := c.raw.Read(buf)
		if n > 0 {
			b := make([]byte, n)
			copy(b, buf[:n])
			if !c.waitReadRoom() {
				return
			}
			c.mu.Lock()
			c.buf = append(c.buf, b...)
			c.wake()
			c.mu.Unlock()
		}
		if err != nil {
			c.fail(err)
			return
		}
	}
}

// waitReadRoom waits until less than dcReadHighWater is unread, which slows the
// peer down through the channel's own window. It reports false once c is closed.
func (c *dcConn) waitReadRoom() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.buf) >= dcReadHighWater && !c.closed {
		c.readRoom.Wait()
	}
	return !c.closed
}

func (c *dcConn) wake() {
	close(c.notify)
	c.notify = make(chan struct{})
	if c.pushFn != nil {
		c.pushFn()
	}
}

// SetReadNotify implements PushSource. fn runs with c.mu held and must not
// call into c.
func (c *dcConn) SetReadNotify(fn func()) {
	c.mu.Lock()
	c.pushFn = fn
	c.mu.Unlock()
}

// TryRead implements PushSource: Read without waiting.
func (c *dcConn) TryRead(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.buf) > 0 {
		n := copy(p, c.buf)
		c.buf = c.buf[n:]
		c.readRoom.Signal()
		return n, nil
	}
	if c.closed {
		if c.closeErr != nil {
			return 0, c.closeErr
		}
		return 0, io.EOF
	}
	return 0, nil
}

func (c *dcConn) fail(err error) {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		c.closeErr = err
		c.wake()
		c.readRoom.Signal()
	}
	c.mu.Unlock()
}

func (c *dcConn) Read(p []byte) (int, error) {
	for {
		c.mu.Lock()
		if len(c.buf) > 0 {
			n := copy(p, c.buf)
			c.buf = c.buf[n:]
			c.readRoom.Signal()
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
				return 0, dcTimeout{}
			}
			t := time.NewTimer(d)
			defer t.Stop()
			timeout = t.C
		}
		select {
		case <-notify:
		case <-timeout:
			return 0, dcTimeout{}
		}
	}
}

func (c *dcConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	if c.closed {
		err := c.closeErr
		c.mu.Unlock()
		if err == nil {
			err = net.ErrClosed
		}
		return 0, err
	}
	c.mu.Unlock()
	return c.raw.Write(p)
}

func (c *dcConn) Close() error {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		if c.closeErr == nil {
			c.closeErr = net.ErrClosed
		}
		c.wake()
		c.readRoom.Signal()
	}
	c.mu.Unlock()
	// Unconditionally, even when fail() already marked the conn closed: that
	// is the path that used to return here holding a live PeerConnection.
	c.release()
	return nil
}

// LocalAddr and RemoteAddr are the selected ICE pair, for same-network checks, or webrtcAddr
// before selection.
func (c *dcConn) LocalAddr() net.Addr {
	if p := c.selectedPair(); p != nil && p.Local != nil {
		return candidateUDPAddr(p.Local)
	}
	return webrtcAddr{}
}

func (c *dcConn) RemoteAddr() net.Addr {
	if p := c.selectedPair(); p != nil && p.Remote != nil {
		return candidateUDPAddr(p.Remote)
	}
	return webrtcAddr{}
}

func candidateUDPAddr(cand *webrtc.ICECandidate) net.Addr {
	ip := net.ParseIP(cand.Address)
	if ip == nil {
		return webrtcAddr{}
	}
	return &net.UDPAddr{IP: ip, Port: int(cand.Port)}
}

func (c *dcConn) selectedPair() *webrtc.ICECandidatePair {
	if c.pc == nil {
		return nil
	}
	sctp := c.pc.SCTP()
	if sctp == nil {
		return nil
	}
	dtls := sctp.Transport()
	if dtls == nil {
		return nil
	}
	ice := dtls.ICETransport()
	if ice == nil {
		return nil
	}
	pair, err := ice.GetSelectedCandidatePair()
	if err != nil {
		return nil
	}
	return pair
}

// rawConnDetails contributes the selected ICE candidate pair's endpoints to a
// ConnDetails. The DTLS fingerprint is not exposed by pion's public API.
func (c *dcConn) rawConnDetails(d *ConnDetails) {
	if c.pc != nil {
		if sctp := c.pc.SCTP(); sctp != nil {
			s := sctp.Stats()
			d.Link = &LinkStats{SRTTMs: s.SmoothedRoundTripTime * 1000, CwndBytes: uint64(s.CongestionWindow)}
		}
	}
	pair := c.selectedPair()
	if pair == nil {
		return
	}
	if pair.Remote != nil {
		d.RemoteAddr = net.JoinHostPort(pair.Remote.Address, strconv.Itoa(int(pair.Remote.Port)))
	}
	if pair.Local != nil {
		d.LocalAddr = net.JoinHostPort(pair.Local.Address, strconv.Itoa(int(pair.Local.Port)))
	}
}

func (c *dcConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.rDeadline = t
	c.wake()
	c.mu.Unlock()
	return nil
}

// SetWriteDeadline forwards to SCTP, or a stalled channel blocks writers forever. Read
// deadlines stay in dcConn.
func (c *dcConn) SetWriteDeadline(t time.Time) error {
	if d, ok := c.raw.(datachannel.ReadWriteCloserDeadliner); ok {
		return d.SetWriteDeadline(t)
	}
	return nil
}
func (c *dcConn) SetDeadline(t time.Time) error {
	werr := c.SetWriteDeadline(t)
	rerr := c.SetReadDeadline(t)
	if rerr != nil {
		return rerr
	}
	return werr
}

type dcTimeout struct{}

func (dcTimeout) Error() string   { return "webrtc: i/o timeout" }
func (dcTimeout) Timeout() bool   { return true }
func (dcTimeout) Temporary() bool { return true }

// releaseSignaling closes the signaling stream once the DataChannel is open, or each
// transport holds an unread stream and dmsg port.
func releaseSignaling(signal io.Closer) {
	if signal != nil {
		signal.Close() //nolint:errcheck,gosec
	}
}

var _ PushSource = (*dcConn)(nil)
