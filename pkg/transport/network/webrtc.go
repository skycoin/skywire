// Package network pkg/transport/network/webrtc.go c2-net-transport
//
// WEBRTC is a direct peer-to-peer DataChannel transport, signaled over dmsg with a format
// shared by native and browser carriers. Both can dial and accept.
package network

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/skyenv"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// webrtcSignalPort is the dmsg signaling port, from skyenv to avoid port collisions and
// shared by native and browser carriers.
const webrtcSignalPort = skyenv.DmsgWebRTCSignalPort

// ErrWebRTCUnavailable is returned by MakeClient when no peer connection can be made. It is
// expected, and WEBRTC is just left out.
var ErrWebRTCUnavailable = errors.New("webrtc: no peer connection available in this runtime")

// signalMsg is one signaling message exchanged over the dmsg signaling stream.
// The JSON field set + names match the browser carrier exactly (interop).
type signalMsg struct {
	Type      string `json:"type"`                // "offer" | "answer" | "candidate"
	SDP       string `json:"sdp,omitempty"`       // for offer/answer
	Candidate string `json:"candidate,omitempty"` // for an ICE candidate
	SDPMid    string `json:"sdpMid,omitempty"`
	SDPMLine  int    `json:"sdpMLineIndex,omitempty"`
}

// signalConn frames signalMsgs as 4-byte big-endian length-prefixed JSON. send is safe for
// concurrent use, as two goroutines send.
type signalConn struct {
	rwc      io.ReadWriteCloser
	announce func(addr string)
	wmu      sync.Mutex
	hdr      [4]byte
	rdHdr    [4]byte
}

func (c *signalConn) send(m signalMsg) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	binary.BigEndian.PutUint32(c.hdr[:], uint32(len(b))) //nolint:gosec // len(b) of a marshaled signalMsg is far below 2^32
	if _, err := c.rwc.Write(c.hdr[:]); err != nil {
		return err
	}
	_, err = c.rwc.Write(b)
	return err
}

func (c *signalConn) recv() (signalMsg, error) {
	if _, err := io.ReadFull(c.rwc, c.rdHdr[:]); err != nil {
		return signalMsg{}, err
	}
	n := binary.BigEndian.Uint32(c.rdHdr[:])
	if n > 1<<20 {
		return signalMsg{}, fmt.Errorf("signal frame too large: %d", n)
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(c.rwc, b); err != nil {
		return signalMsg{}, err
	}
	var m signalMsg
	err := json.Unmarshal(b, &m)
	if err == nil && c.announce != nil {
		for _, a := range peerAddrs(m) {
			c.announce(a)
		}
	}
	return m, err
}

func (c *signalConn) Close() error { return c.rwc.Close() }

// newSignalConn frames signaling over rwc. announce, when set, is told each
// ICE server and each peer candidate before the first packet goes to it.
func newSignalConn(rwc io.ReadWriteCloser, iceURLs []string, announce func(string)) *signalConn {
	if announce != nil {
		for _, u := range iceURLs {
			if a, ok := iceServerAddr(u); ok {
				announce(a)
			}
		}
	}
	return &signalConn{rwc: rwc, announce: announce}
}

// peerAddrs are the addresses of the ICE candidates a signaling message
// carries, trickled or in an offer or answer.
func peerAddrs(m signalMsg) []string {
	var cands []string
	switch m.Type {
	case "candidate":
		cands = []string{m.Candidate}
	case "offer", "answer":
		for l := range strings.SplitSeq(m.SDP, "\n") {
			if strings.HasPrefix(l, "a=candidate:") {
				cands = append(cands, strings.TrimPrefix(l, "a="))
			}
		}
	}
	var addrs []string
	for _, c := range cands {
		if a, ok := candidateAddr(c); ok {
			addrs = append(addrs, a)
		}
	}
	return addrs
}

// candidateAddr returns an ICE candidate's host:port (RFC 8839 section 5.1), skipping mDNS
// and local addresses.
func candidateAddr(c string) (string, bool) {
	f := strings.Fields(c)
	if len(f) < 6 || !strings.HasPrefix(f[0], "candidate:") {
		return "", false
	}
	ip := net.ParseIP(f[4])
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
		return "", false
	}
	return net.JoinHostPort(f[4], f[5]), true
}

// iceServerAddr is the host:port of a STUN or TURN URL, RFC 7064 and 7065,
// e.g. "stun:host:3478" or "turn:host?transport=udp".
func iceServerAddr(u string) (string, bool) {
	scheme, rest, ok := strings.Cut(u, ":")
	if !ok || !strings.HasPrefix(scheme, "stun") && !strings.HasPrefix(scheme, "turn") {
		return "", false
	}
	rest, _, _ = strings.Cut(rest, "?")
	if _, _, err := net.SplitHostPort(rest); err == nil {
		return rest, true
	}
	if rest == "" {
		return "", false
	}
	port := "3478"
	if scheme == "stuns" || scheme == "turns" {
		port = "5349"
	}
	return net.JoinHostPort(strings.Trim(rest, "[]"), port), true
}

// announcePeer routes a WebRTC peer or ICE server around a VPN tunnel, as
// the IP carriers do for the address they dial.
func (c *webrtcClient) announcePeer(addr string) { c.announceDial(types.WEBRTC, addr) }

// webrtcClient is the WEBRTC Client. It signals over dmsg and negotiates a DataChannel per
// peer.
type webrtcClient struct {
	*genericClient
	dmsgC   *dmsg.Client
	iceURLs []string // STUN/TURN URLs for ICE (skywire's own STUN; may be empty)
}

func newWebRTC(generic *genericClient, dmsgC *dmsg.Client, iceURLs []string) Client {
	client := &webrtcClient{genericClient: generic, dmsgC: dmsgC, iceURLs: iceURLs}
	client.netType = types.WEBRTC
	return client
}

// ErrWebRTCNoDmsg is returned when the WebRTC client has no dmsg client to signal
// over (signaling rides dmsg).
var ErrWebRTCNoDmsg = errors.New("webrtc: no dmsg client for signaling")

// Dial implements Client by signaling over dmsg, offering a DataChannel and wrapping it in a
// skywire transport.
func (c *webrtcClient) Dial(ctx context.Context, rPK cipher.PubKey, rPort uint16) (Transport, error) {
	if c.isClosed() {
		return nil, io.ErrClosedPipe
	}
	if c.dmsgC == nil {
		return nil, ErrWebRTCNoDmsg
	}
	c.log.Debugf("Dialing WebRTC %v (signaling over dmsg:%d)", rPK, webrtcSignalPort)

	str, err := c.dialSignaling(ctx, rPK)
	if err != nil {
		return nil, err
	}
	c.log.Debugf("WebRTC signaling stream to %v established; starting offerer", rPK)
	conn, err := webrtcDial(ctx, str, c.iceURLs, c.announcePeer)
	if err != nil {
		str.Close() //nolint:errcheck,gosec
		return nil, err
	}

	tp, err := c.initTransport(ctx, conn, rPK, rPort)
	if err != nil {
		conn.Close() //nolint:errcheck,gosec
		return nil, err
	}
	return tp, nil
}

// webrtcSignalDialAttempts and webrtcSignalDialRetryDelay bound signaling dial retries, as a
// fresh dmsg session can return error 202 at first.
const (
	webrtcSignalDialAttempts   = 4
	webrtcSignalDialRetryDelay = 400 * time.Millisecond
)

// dialSignaling opens the signaling stream, retrying only dmsg error 202
// (ErrCannotConnectToDelegated). It honors ctx.
func (c *webrtcClient) dialSignaling(ctx context.Context, rPK cipher.PubKey) (*dmsg.Stream, error) {
	var lastErr error
	for attempt := 1; attempt <= webrtcSignalDialAttempts; attempt++ {
		str, err := c.dmsgC.DialStream(ctx, dmsg.Addr{PK: rPK, Port: webrtcSignalPort})
		if err == nil {
			return str, nil
		}
		lastErr = err
		if !errors.Is(err, dmsg.ErrCannotConnectToDelegated) {
			break // not the transient 202 — don't burn retries on a real failure
		}
		c.log.Debugf("WebRTC signaling dial to %v: %v (attempt %d/%d, retrying)", rPK, err, attempt, webrtcSignalDialAttempts)
		if attempt < webrtcSignalDialAttempts {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(webrtcSignalDialRetryDelay):
			}
		}
	}
	return nil, fmt.Errorf("webrtc: dial signaling: %w", lastErr)
}

// Start implements Client, answering signaling streams and passing DataChannels to
// acceptTransports. Browsers can accept too.
func (c *webrtcClient) Start() error {
	if c.connListener != nil {
		return ErrAlreadyListening
	}
	if c.dmsgC == nil {
		return ErrWebRTCNoDmsg
	}
	go c.serve()
	return nil
}

func (c *webrtcClient) serve() {
	lis, err := newWebRTCListener(c.dmsgC, c.iceURLs, c.announcePeer)
	if err != nil {
		c.log.Errorf("Failed to start WebRTC signaling listener: %v", err)
		return
	}
	c.acceptTransports(lis)
}

// webrtcListener fronts the signaling listener as a net.Listener returning DataChannel conns.
type webrtcListener struct {
	dmsgLis  *dmsg.Listener
	iceURLs  []string
	announce func(string)
	conns    chan net.Conn
	slots    chan struct{}
	done     chan struct{}
	once     sync.Once
}

// maxConcurrentWebRTCAnswers caps answers in progress or not yet accepted. Each is a
// PeerConnection, and browsers hold few.
const maxConcurrentWebRTCAnswers = 16

// webrtcAnswer is the answerer the listener runs per signaling stream.
var webrtcAnswer = webrtcAccept

func newWebRTCListener(dmsgC *dmsg.Client, iceURLs []string, announce func(string)) (*webrtcListener, error) {
	dl, err := dmsgC.Listen(webrtcSignalPort)
	if err != nil {
		return nil, err
	}
	l := &webrtcListener{
		dmsgLis:  dl,
		iceURLs:  iceURLs,
		announce: announce,
		conns:    make(chan net.Conn),
		slots:    make(chan struct{}, maxConcurrentWebRTCAnswers),
		done:     make(chan struct{}),
	}
	go l.acceptLoop()
	return l, nil
}

func (l *webrtcListener) acceptLoop() {
	for {
		// Take the slot before accepting, so a flood of signaling streams
		// waits in the dmsg listener instead of each starting a PeerConnection.
		select {
		case l.slots <- struct{}{}:
		case <-l.done:
			return
		}
		str, err := l.dmsgLis.AcceptStream()
		if err != nil {
			<-l.slots
			return
		}
		go func(s *dmsg.Stream) {
			defer func() { <-l.slots }()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			conn, err := webrtcAnswer(ctx, s, l.iceURLs, l.announce)
			if err != nil {
				s.Close() //nolint:errcheck,gosec
				return
			}
			select {
			case l.conns <- conn:
			case <-l.done:
				conn.Close() //nolint:errcheck,gosec
			}
		}(str)
	}
}

// Accept implements net.Listener.
func (l *webrtcListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

// Close implements net.Listener.
func (l *webrtcListener) Close() error {
	l.once.Do(func() {
		close(l.done)
		l.dmsgLis.Close() //nolint:errcheck,gosec
	})
	return nil
}

// Addr implements net.Listener.
func (l *webrtcListener) Addr() net.Addr { return webrtcAddr{} }

// webrtcAddr is the net.Addr for a WebRTC DataChannel conn (both carriers).
type webrtcAddr struct{}

func (webrtcAddr) Network() string { return "webrtc" }
func (webrtcAddr) String() string  { return "webrtc-datachannel" }
