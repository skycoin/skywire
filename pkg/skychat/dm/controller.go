// Package dm pkg/skychat/dm/controller.go c3-app-chat
//
// Package dm is the 1:1 skychat core shared by the native app and the wasm visor. It owns
// the conns, envelopes, send path and history, and reports messages through OnEvent.
package dm

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skychat/history"
	"github.com/skycoin/skywire/pkg/skychat/message"
)

// chatPort is skychat's well-known routing port. Peers dial each other here.
const chatPort = routing.Port(1)

// writeTimeout bounds one WriteFrame so a stalled peer cannot pin the caller while it
// holds the conn's write mutex. It is above send latency and below the ack budget.
const writeTimeout = 5 * time.Second

// Client is the transport seam — the subset of *app.Client the controller
// needs. Both the native and the wasm visor supply an *app.Client.
type Client interface {
	Dial(appnet.Addr) (net.Conn, error)
	Listen(appnet.Type, routing.Port) (net.Listener, error)
}

// Event is one surfaced direct message — an inbound message or the mirror of a
// local send. The consumer maps it into its own UI/SSE shape.
type Event struct {
	ID      string    // message envelope id ("" for a plain, pre-envelope message)
	Dir     string    // "in" | "out"
	Peer    string    // the OTHER end's PK hex (sender for in, recipient for out)
	Network string    // "dmsg" | "skynet" | ...
	Text    string    // message body
	ReplyTo string    // quoted-reply target id ("" if not a reply)
	TS      time.Time // receive (in) or send (out) time, UTC
}

// SendOpts tunes one send.
type SendOpts struct {
	// ReplyTo, when set, quotes the message with this id (threaded reply).
	ReplyTo string
	// WaitAck > 0 makes Send block up to that long for the peer's chat-ack.
	// Zero is fire-and-forget.
	WaitAck time.Duration
	// RequestAck asks for a chat-ack without blocking, and the ack arrives through OnReceipt.
	// It is ignored when WaitAck is set.
	RequestAck bool
	// Auto ignores netType. It reuses a warm conn, else sends over dmsg at once and warms a
	// skynet route in the background for later messages.
	Auto bool
}

// SendResult reports the outcome of a send.
type SendResult struct {
	ID      string        // the envelope id assigned to this message ("" for a plain send)
	Acked   bool          // true if a WaitAck send received its ack in time
	Elapsed time.Duration // time from write to ack (only meaningful when Acked)
	Network appnet.Type   // the network the message actually went out on (may differ via fallback)
	// Parked is set when no network reached the peer and the message was
	// left on its dmsg-async inbox host ParkHost instead.
	Parked   bool
	ParkHost cipher.PubKey
}

// Config configures a Controller.
type Config struct {
	// Client is the transport (dial/listen). Required.
	Client Client
	// Store persists messages (nil = ephemeral; delivery is never blocked).
	Store history.Store
	// Networks the controller listens + sends on (e.g. dmsg, skynet).
	Networks []appnet.Type
	// Port the controller listens on / dials. Zero = the well-known chat port (1).
	Port routing.Port
	// OnEvent is called for every surfaced message (inbound + outbound mirror).
	// Never nil in practice; a nil callback simply drops surfacing.
	OnEvent func(Event)
	// OnReceipt is called for a chat-ack or chat-read about a message we sent, where id is its
	// envelope id. Receipts never show as chat lines. Nil means no status tracking.
	OnReceipt func(peer, id, kind string)
	// OnDelete is called when the peer asks us to tombstone a message they sent, by envelope
	// id. It never shows as a chat line. Nil ignores deletes.
	OnDelete func(peer, id string)
	// StaleAckWindow is how long a RequestAck send waits for the chat-ack before evicting the
	// cached conn as half-open. Zero disables the check.
	StaleAckWindow time.Duration
	// DialRetry, if set, wraps each dial attempt (e.g. a netutil.Retrier's Do)
	// to preserve the native app's retry behavior. Nil = single attempt.
	DialRetry func(context.Context, func() error) error
	// PreHandleFrame is offered every inbound frame before chat decoding, and returning true
	// consumes it. The native app uses it for pair control. Nil means none.
	PreHandleFrame func(peer cipher.PubKey, payload []byte) bool
	// RawText sends a plain message as bare text with no envelope id, only for wire parity
	// with older peers. Inbound bare text is always accepted.
	RawText bool
	// Parker, if set, leaves a message no network delivers on the peer's
	// dmsg-async inbox, and RunParked files what waits for this visor.
	Parker Parker
	// Log is an optional structured logger sink.
	Log func(format string, args ...any)
}

// Controller is the shared DM core. Create with New; bring listeners up with
// Start; send with Send; tear down with Close.
type Controller struct {
	cfg  Config
	port routing.Port

	mu    sync.Mutex
	conns map[cipher.PubKey]*message.Conn

	// warming guards the auto-mode background skynet upgrade so at most one
	// warm-dial runs per peer at a time.
	warmMu  sync.Mutex
	warming map[cipher.PubKey]bool

	ackMu      sync.Mutex
	ackWaiters map[string]chan struct{}

	statsMu sync.Mutex
	stats   Stats

	closeOnce sync.Once
	done      chan struct{}
	wg        sync.WaitGroup
}

// Stats is a snapshot of the controller's message counters, for a status probe.
type Stats struct {
	InboundMsgs    int64
	OutboundMsgs   int64
	InboundDrops   int64 // conn read errors (peer/transport dropped)
	OutboundFails  int64 // sends that failed even after retry + fallback
	OutboundRetry  int64 // stale-cached-conn writes rescued by a redial+retry
	OutboundFallbk int64 // sends rescued by the alternate network
	OutboundParked int64 // sends left on the peer's dmsg-async inbox
	InboundParked  int64 // parked messages filed
	LastRxAt       time.Time
	LastTxAt       time.Time
}

// Stats returns a snapshot of the message counters.
func (c *Controller) Stats() Stats {
	c.statsMu.Lock()
	defer c.statsMu.Unlock()
	return c.stats
}

func (c *Controller) bump(f func(*Stats)) {
	c.statsMu.Lock()
	f(&c.stats)
	c.statsMu.Unlock()
}

// New builds a Controller. It does not open any connection until Start.
func New(cfg Config) *Controller {
	port := cfg.Port
	if port == 0 {
		port = chatPort
	}
	return &Controller{
		cfg:        cfg,
		port:       port,
		conns:      make(map[cipher.PubKey]*message.Conn),
		warming:    make(map[cipher.PubKey]bool),
		ackWaiters: make(map[string]chan struct{}),
		done:       make(chan struct{}),
	}
}

func (c *Controller) log(format string, args ...any) {
	if c.cfg.Log != nil {
		c.cfg.Log(format, args...)
	}
}

// Start listens on each configured network until ctx is canceled or Close. It errors only
// if no listener could be started.
func (c *Controller) Start(ctx context.Context) error {
	started := 0
	for _, n := range c.cfg.Networks {
		lis, err := c.cfg.Client.Listen(n, c.port)
		if err != nil {
			c.log("skychat/dm: listen %s:%d: %v", n, c.port, err)
			continue
		}
		started++
		c.log("skychat/dm: listening on %s:%d", n, c.port)
		c.wg.Add(1)
		go func(l net.Listener) {
			defer c.wg.Done()
			<-doneOrCtx(ctx, c.done)
			_ = l.Close() //nolint:errcheck
		}(lis)
		c.wg.Add(1)
		go func(l net.Listener) {
			defer c.wg.Done()
			c.acceptLoop(l)
		}(lis)
	}
	if started == 0 {
		return errors.New("skychat/dm: no listeners started")
	}
	return nil
}

// acceptLoop runs each inbound conn through Serve, which caches it. Connected must count
// accepted peers too, or their file offers are declined (isEstablishedPeer).
func (c *Controller) acceptLoop(lis net.Listener) {
	for {
		conn, err := lis.Accept()
		if err != nil {
			return
		}
		c.wg.Go(func() {
			c.Serve(conn)
		})
	}
}

// Serve caches and reads a conn whose RemoteAddr is an appnet.Addr, including TCP-direct
// ones from the native app. It blocks until the conn closes.
func (c *Controller) Serve(conn net.Conn) {
	fc := message.NewConn(conn)
	if raddr, ok := conn.RemoteAddr().(appnet.Addr); ok {
		c.mu.Lock()
		c.conns[raddr.PubKey] = fc
		c.mu.Unlock()
	}
	c.readConn(fc)
}

// dialAndCache dials pk (through DialRetry if set), frames and caches the conn, and starts
// its read loop, which lives as long as the connection and not the request.
func (c *Controller) dialAndCache(ctx context.Context, pk cipher.PubKey, addr appnet.Addr) (*message.Conn, error) {
	if c.cfg.Client == nil {
		return nil, errors.New("skychat/dm: no transport configured (dial unavailable)")
	}
	var raw net.Conn
	dial := func() error {
		cc, err := c.cfg.Client.Dial(addr)
		if err != nil {
			return err
		}
		raw = cc
		return nil
	}
	var err error
	if c.cfg.DialRetry != nil {
		err = c.cfg.DialRetry(ctx, dial)
	} else {
		err = dial()
	}
	if err != nil {
		return nil, err
	}
	fc := message.NewConn(raw)
	c.mu.Lock()
	c.conns[pk] = fc
	c.mu.Unlock()
	c.wg.Go(func() {
		c.readConn(fc)
	})
	return fc, nil
}

// tryNetworkFallback dials the OTHER configured network once and caches it.
// Returns (nil, _) when there's no alternate enabled network or the dial fails.
func (c *Controller) tryNetworkFallback(ctx context.Context, pk cipher.PubKey, current appnet.Type) (*message.Conn, appnet.Type) {
	var alt appnet.Type
	switch current {
	case appnet.TypeSkynet:
		alt = appnet.TypeDmsg
	case appnet.TypeDmsg:
		alt = appnet.TypeSkynet
	default:
		return nil, ""
	}
	if !c.hasNetwork(alt) {
		return nil, ""
	}
	fc, err := c.dialAndCache(ctx, pk, appnet.Addr{Net: alt, PubKey: pk, Port: c.port})
	if err != nil {
		c.log("skychat/dm: fallback dial %s→%s failed: %v", current, alt, err)
		return nil, alt
	}
	return fc, alt
}

func (c *Controller) hasNetwork(n appnet.Type) bool {
	return slices.Contains(c.cfg.Networks, n)
}

// warmDialTimeout bounds the auto-mode background skynet dial (route setup can
// take a few seconds; give up rather than hang a warm-goroutine indefinitely).
const warmDialTimeout = 25 * time.Second

// warmNetwork dials in the background so the next auto send can upgrade from dmsg. A
// per-peer guard stops dials from stacking.
func (c *Controller) warmNetwork(pk cipher.PubKey, net appnet.Type) {
	if c.cfg.Client == nil || !c.hasNetwork(net) {
		return
	}
	select {
	case <-c.done:
		return
	default:
	}
	c.warmMu.Lock()
	if c.warming[pk] {
		c.warmMu.Unlock()
		return
	}
	c.warming[pk] = true
	c.warmMu.Unlock()
	defer func() {
		c.warmMu.Lock()
		delete(c.warming, pk)
		c.warmMu.Unlock()
	}()

	// Already on the target network? nothing to do.
	c.mu.Lock()
	old := c.conns[pk]
	c.mu.Unlock()
	if old != nil {
		if ra, ok := old.RemoteAddr().(appnet.Addr); ok && ra.Net == net {
			return
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), warmDialTimeout)
	defer cancel()
	newConn, err := c.dialAndCache(ctx, pk, appnet.Addr{Net: net, PubKey: pk, Port: c.port})
	if err != nil {
		c.log("skychat/dm: auto warm %s dial to %s failed: %v", net, short(pk.Hex()), err)
		return
	}
	// Close the superseded conn so its read goroutine exits, or it would block Close.
	// A send racing on it fails and redials.
	if old != nil && old != newConn {
		_ = old.Close() //nolint
	}
}

// readConn reads framed messages from one peer conn until it errors or closes, handling
// the pre-handler, envelopes, acks, persistence and surfacing.
func (c *Controller) readConn(conn *message.Conn) {
	raddr, _ := conn.RemoteAddr().(appnet.Addr)
	peer := raddr.PubKey
	defer func() {
		c.mu.Lock()
		if c.conns[peer] == conn {
			delete(c.conns, peer)
		}
		c.mu.Unlock()
		_ = conn.Close() //nolint:errcheck
	}()
	// Without a deadline a peer that stops reading holds the write lock, and
	// every later send to it waits.
	ack := func(b []byte) error { return conn.WriteFrameDeadline(b, writeTimeout) }
	for {
		payload, err := conn.ReadFrame()
		if err != nil {
			c.bump(func(s *Stats) { s.InboundDrops++ })
			return
		}
		c.handleFrame(peer, string(raddr.Net), payload, time.Now().UTC(), ack)
	}
}

// handleFrame takes one inbound frame from peer, received at `at`, and
// reports whether it surfaced as a chat line. ack sends a chat-ack back.
func (c *Controller) handleFrame(peer cipher.PubKey, network string, payload []byte, at time.Time, ack func([]byte) error) bool {
	if c.cfg.PreHandleFrame != nil && c.cfg.PreHandleFrame(peer, payload) {
		return false
	}
	// Report receipts about our own messages before decoding, so the app sees acks too.
	if kind, id := receiptKind(payload); kind != "" && c.cfg.OnReceipt != nil {
		c.cfg.OnReceipt(peer.Hex(), id, kind)
	}
	// A chat-delete asks us to tombstone a message. It is reported here and never surfaced.
	if id := deleteID(payload); id != "" && c.cfg.OnDelete != nil {
		c.cfg.OnDelete(peer.Hex(), id)
		// Tell the deleter it landed, so it stops resending.
		if b, mErr := (message.Envelope{Type: message.TypeAck, ID: DeleteAckID(id)}).Marshal(); mErr == nil {
			if wErr := ack(b); wErr != nil {
				c.log("skychat/dm: delete ack to %s failed: %v", peer.Hex(), wErr)
			}
		}
	}
	text, ackID, replyTo, msgID := c.decodeInbound(payload)
	if ackID != "" {
		if b, mErr := (message.Envelope{Type: message.TypeAck, ID: ackID}).Marshal(); mErr == nil {
			if wErr := ack(b); wErr != nil {
				c.log("skychat/dm: ack to %s failed: %v", peer.Hex(), wErr)
			}
		}
	}
	if text == "" {
		return false // ack-only / empty — nothing to surface
	}
	peerHex := peer.Hex()
	c.bump(func(s *Stats) { s.InboundMsgs++; s.LastRxAt = time.Now().UTC() })
	c.persist(history.Message{
		Peer: peerHex, From: peerHex, Outgoing: false,
		Text: text, Timestamp: at, ID: msgID, ReplyTo: replyTo,
	})
	if c.cfg.Store != nil && msgID != "" {
		if _, err := c.cfg.Store.MarkSeen(peerHex, msgID); err != nil {
			c.log("skychat/dm: note message %s of %s: %v", msgID, peerHex, err)
		}
	}
	c.emit(Event{
		ID: msgID, Dir: "in", Peer: peerHex, Network: network,
		Text: text, ReplyTo: replyTo, TS: at,
	})
	return true
}

// Send delivers text to pk, redialing once on a stale cached conn and falling back to the
// other network once. It persists, emits the outbound event and waits for WaitAck.
func (c *Controller) Send(ctx context.Context, pk cipher.PubKey, netType appnet.Type, text string, opt SendOpts) (SendResult, error) {
	if text == "" {
		return SendResult{}, errors.New("skychat/dm: empty message")
	}
	var res SendResult
	res.Network = netType

	// Auto reuses a warm conn, so replies follow the peer's path. Otherwise it sends over
	// dmsg and warms skynet for the next message.
	autoWarm := false
	if opt.Auto {
		c.mu.Lock()
		cached := c.conns[pk]
		c.mu.Unlock()
		switch {
		case cached != nil:
			if ra, ok := cached.RemoteAddr().(appnet.Addr); ok && ra.Net != "" {
				netType = ra.Net
			}
		case c.hasNetwork(appnet.TypeDmsg):
			netType = appnet.TypeDmsg
			autoWarm = c.hasNetwork(appnet.TypeSkynet)
		default:
			netType = appnet.TypeSkynet // dmsg not enabled; skynet is all we have
		}
		res.Network = netType
	}

	wire := []byte(text)
	// Both ack modes set ack=true on the wire. Only WaitAck blocks, and RequestAck gets the
	// ack later through OnReceipt.
	wantAck := opt.WaitAck > 0 || opt.RequestAck
	var ackID string
	var ackCh <-chan struct{}
	var unreg func()
	if wantAck || opt.ReplyTo != "" || !c.cfg.RawText {
		ackID = newID()
		res.ID = ackID
		env := message.Envelope{Type: message.TypeMsg, ID: ackID, Body: text, Ack: wantAck, ReplyTo: opt.ReplyTo}
		b, err := env.Marshal()
		if err != nil {
			return res, fmt.Errorf("skychat/dm: encode: %w", err)
		}
		wire = b
		if opt.WaitAck > 0 || (opt.RequestAck && c.cfg.StaleAckWindow > 0) {
			// Register before the write so a fast ack is not missed. The deferred cleanup releases it
			// except when the RequestAck watcher takes ownership.
			ackCh, unreg = c.registerAck(ackID)
		}
	}
	handedOff := false
	defer func() {
		if unreg != nil && !handedOff {
			unreg()
		}
	}()

	addr := appnet.Addr{Net: netType, PubKey: pk, Port: c.port}
	c.mu.Lock()
	conn := c.conns[pk]
	c.mu.Unlock()
	cached := conn != nil
	if !cached {
		var err error
		conn, err = c.dialAndCache(ctx, pk, addr)
		if err != nil {
			err = fmt.Errorf("dial %s over %s: %w", short(pk.Hex()), netType, err)
			err = c.parkSend(ctx, pk, wire, text, opt.ReplyTo, &res, err)
			return res, err
		}
	}

	writeStart := time.Now()
	err := conn.WriteFrameDeadline(wire, writeTimeout)
	if err != nil && cached {
		// Stale cached-conn write: evict (pointer-guarded), redial, retry once.
		c.evict(pk, conn)
		if newConn, derr := c.dialAndCache(ctx, pk, addr); derr == nil {
			if werr := newConn.WriteFrameDeadline(wire, writeTimeout); werr == nil {
				conn, err = newConn, nil
				c.bump(func(s *Stats) { s.OutboundRetry++ })
			} else {
				c.evict(pk, newConn)
				err = werr
			}
		} else {
			err = fmt.Errorf("redial after write %v: %w", err, derr)
		}
	}
	if err != nil {
		c.evict(pk, conn)
		// Last resort: the alternate network.
		if fbConn, alt := c.tryNetworkFallback(ctx, pk, netType); fbConn != nil {
			if werr := fbConn.WriteFrameDeadline(wire, writeTimeout); werr == nil {
				conn, res.Network, err = fbConn, alt, nil
				c.bump(func(s *Stats) { s.OutboundFallbk++ })
			} else {
				c.evict(pk, fbConn)
			}
		}
		if err != nil {
			c.bump(func(s *Stats) { s.OutboundFails++ })
			err = c.parkSend(ctx, pk, wire, text, opt.ReplyTo, &res, err)
			return res, err
		}
	}

	// Report the network the frame actually left on, since a cached conn the peer opened
	// (such as tcp-direct) may differ from netType.
	if ra, ok := conn.RemoteAddr().(appnet.Addr); ok && ra.Net != "" {
		res.Network = ra.Net
	}

	c.bump(func(s *Stats) { s.OutboundMsgs++; s.LastTxAt = time.Now().UTC() })

	// auto mode: the message went out over dmsg (fast first contact); warm a
	// skynet route in the background so the next message upgrades to it.
	if autoWarm && res.Network == appnet.TypeDmsg {
		go c.warmNetwork(pk, appnet.TypeSkynet) //nolint
	}

	c.recordOut(pk, text, ackID, opt.ReplyTo, res.Network)

	switch {
	case opt.WaitAck > 0 && ackCh != nil:
		timer := time.NewTimer(opt.WaitAck)
		defer timer.Stop()
		select {
		case <-ackCh:
			res.Acked = true
			res.Elapsed = time.Since(writeStart)
		case <-timer.C:
			// A write into a dead conn succeeds, so no ack is how an offline
			// peer shows. Park the message for it.
			res.ParkHost, res.Parked = c.park(ctx, pk, wire, res.ID)
		case <-ctx.Done():
			return res, ctx.Err()
		}
	case opt.RequestAck && ackCh != nil:
		// Watch without waiting. A half-open conn accepts the write but no ack returns, so evict
		// it and the next send redials.
		handedOff = true
		go c.watchAck(pk, conn, wire, res.ID, ackCh, unreg, c.cfg.StaleAckWindow) //nolint:gosec // outlives the request by design
	}
	return res, nil
}

// watchAck waits for the chat-ack and, if none arrives within window, evicts the conn the
// message was written to.
func (c *Controller) watchAck(pk cipher.PubKey, conn *message.Conn, wire []byte, id string, ackCh <-chan struct{}, unreg func(), window time.Duration) {
	if unreg != nil {
		defer unreg()
	}
	timer := time.NewTimer(window)
	defer timer.Stop()
	select {
	case <-ackCh:
		// Acked — the conn is alive, keep it cached.
	case <-timer.C:
		c.evict(pk, conn)
		c.log("skychat/dm: no receipt from %s within %v — dropped stale conn; next send will redial", short(pk.Hex()), window)
		ctx, cancel := context.WithTimeout(context.Background(), parkedAckTimeout)
		c.park(ctx, pk, wire, id)
		cancel()
	case <-c.done:
		// Controller shutting down.
	}
}

// SendRaw writes a raw control frame (such as pair-invite), trying each network in order,
// with no envelope, persistence or event. PreHandleFrame consumes it on the other side.
func (c *Controller) SendRaw(ctx context.Context, pk cipher.PubKey, payload []byte) error {
	c.mu.Lock()
	conn := c.conns[pk]
	c.mu.Unlock()
	if conn != nil {
		if err := conn.WriteFrameDeadline(payload, writeTimeout); err == nil {
			return nil
		}
		c.evict(pk, conn)
	}
	var lastErr error
	for _, n := range c.cfg.Networks {
		fc, err := c.dialAndCache(ctx, pk, appnet.Addr{Net: n, PubKey: pk, Port: c.port})
		if err != nil {
			lastErr = err
			continue
		}
		if werr := fc.WriteFrameDeadline(payload, writeTimeout); werr == nil {
			return nil
		} else { //nolint:revive
			c.evict(pk, fc)
			lastErr = werr
		}
	}
	if lastErr == nil {
		lastErr = errors.New("skychat/dm: no network to send raw frame")
	}
	return lastErr
}

// SendDelete sends a delete-for-everyone for id to pk. It is best-effort, so an offline
// peer never applies it, and the caller deletes the local copy.
func (c *Controller) SendDelete(ctx context.Context, pk cipher.PubKey, id string) error {
	b, err := (message.Envelope{Type: message.TypeDelete, ID: id}).Marshal()
	if err != nil {
		return err
	}
	return c.SendRaw(ctx, pk, b)
}

// SendRead sends a best-effort read receipt for id to the message's sender, whose
// OnReceipt fires with kind "read".
func (c *Controller) SendRead(ctx context.Context, pk cipher.PubKey, id string) error {
	b, err := (message.Envelope{Type: message.TypeRead, ID: id}).Marshal()
	if err != nil {
		return err
	}
	return c.SendRaw(ctx, pk, b)
}

// evict closes conn and forgets it.
func (c *Controller) evict(pk cipher.PubKey, conn *message.Conn) {
	c.mu.Lock()
	if c.conns[pk] == conn {
		delete(c.conns, pk)
	}
	c.mu.Unlock()
	_ = conn.Close() //nolint:errcheck // the failed write may have left half a frame
}

// Conns returns the number of cached peer connections (for status probes).
func (c *Controller) Conns() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.conns)
}

// Connected reports whether a live cached connection to pk exists.
func (c *Controller) Connected(pk cipher.PubKey) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.conns[pk]
	return ok
}

// Connect ensures a conn to pk, accepting a cached one on any network. Exported so a UI
// can run a slow route handshake up front and say it is running.
func (c *Controller) Connect(ctx context.Context, pk cipher.PubKey, netType appnet.Type) error {
	c.mu.Lock()
	conn := c.conns[pk]
	c.mu.Unlock()
	if conn != nil {
		return nil
	}
	_, err := c.dialAndCache(ctx, pk, appnet.Addr{Net: netType, PubKey: pk, Port: c.port})
	if err != nil {
		return fmt.Errorf("dial %s over %s: %w", short(pk.Hex()), netType, err)
	}
	return nil
}

// NoteInbound counts a message that arrived outside the framed read loop (such as the CXO
// feed), so /status stays accurate.
func (c *Controller) NoteInbound() {
	c.bump(func(s *Stats) { s.InboundMsgs++; s.LastRxAt = time.Now().UTC() })
}

// Peers returns the PK hexes of every cached peer connection (for /status).
func (c *Controller) Peers() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.conns))
	for pk := range c.conns {
		out = append(out, pk.Hex())
	}
	return out
}

// Close stops accept/read loops and closes every cached conn. Idempotent.
func (c *Controller) Close() error {
	c.closeOnce.Do(func() {
		close(c.done)
		c.mu.Lock()
		for pk, conn := range c.conns {
			_ = conn.Close() //nolint:errcheck
			delete(c.conns, pk)
		}
		c.mu.Unlock()
	})
	return nil
}

func (c *Controller) persist(m history.Message) {
	if c.cfg.Store == nil {
		return
	}
	if err := c.cfg.Store.Append(m); err != nil {
		// Rate-limit / cap / whitelist rejections are expected and non-fatal:
		// the message is still surfaced, only durable storage is skipped.
		c.log("skychat/dm: history append %s: %v", m.Peer, err)
	}
}

func (c *Controller) emit(ev Event) {
	if c.cfg.OnEvent != nil {
		c.cfg.OnEvent(ev)
	}
}

// --- ack routing ------------------------------------------------------------

func (c *Controller) registerAck(id string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	c.ackMu.Lock()
	c.ackWaiters[id] = ch
	c.ackMu.Unlock()
	return ch, func() {
		c.ackMu.Lock()
		delete(c.ackWaiters, id)
		c.ackMu.Unlock()
	}
}

func (c *Controller) deliverAck(id string) {
	c.ackMu.Lock()
	ch, ok := c.ackWaiters[id]
	c.ackMu.Unlock()
	if !ok {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

// --- helpers ----------------------------------------------------------------

// decodeInbound returns text, ack id (only if requested), reply target and message id.
// A chat-ack is consumed with empty text, and a plain frame is returned as text.
func (c *Controller) decodeInbound(payload []byte) (text, ackID, replyTo, msgID string) {
	if env, ok := message.ParseEnvelope(payload); ok {
		switch env.Type {
		case message.TypeAck:
			if env.ID != "" {
				c.deliverAck(env.ID)
			}
			return "", "", "", ""
		case message.TypeRead:
			// A read receipt is consumed like an ack, or the raw JSON would show as a chat line.
			return "", "", "", ""
		case message.TypeDelete:
			// A delete-for-everyone command. Consumed here (reported via OnDelete
			// in readConn); never surfaced as a chat line.
			return "", "", "", ""
		case message.TypeMsg:
			ack := ""
			if env.Ack && env.ID != "" {
				ack = env.ID
			}
			return env.Body, ack, env.ReplyTo, env.ID
		}
	}
	return string(payload), "", "", ""
}

// receiptKind returns the receipt type (message.TypeAck or TypeRead) and id a frame
// carries, or "" if it is not a receipt.
func receiptKind(payload []byte) (kind, id string) {
	env, ok := message.ParseEnvelope(payload)
	if !ok || env.ID == "" {
		return "", ""
	}
	switch env.Type {
	case message.TypeAck, message.TypeRead:
		return env.Type, env.ID
	}
	return "", ""
}

// deleteAckPrefix marks a chat-ack answering a chat-delete. It is not a new type because
// an older peer shows unknown types as text but ignores an ack for an unsent id.
const deleteAckPrefix = "delete:"

// DeleteAckID is the chat-ack id that confirms the delete of message id.
func DeleteAckID(id string) string { return deleteAckPrefix + id }

// DeletedID reports the message a chat-ack id confirms the delete of.
func DeletedID(ackID string) (string, bool) {
	id, ok := strings.CutPrefix(ackID, deleteAckPrefix)
	return id, ok && id != ""
}

// deleteID reports the target id of an inbound chat-delete frame, or "".
func deleteID(payload []byte) string {
	env, ok := message.ParseEnvelope(payload)
	if !ok || env.Type != message.TypeDelete || env.ID == "" {
		return ""
	}
	return env.ID
}

func newID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%x", time.Now().UTC().UnixNano())
	}
	return fmt.Sprintf("%x", b[:])
}

func short(pk string) string {
	if len(pk) > 8 {
		return pk[:8]
	}
	return pk
}

// doneOrCtx returns a channel that fires when either ctx is done or done closes.
func doneOrCtx(ctx context.Context, done chan struct{}) <-chan struct{} {
	out := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
		case <-done:
		}
		close(out)
	}()
	return out
}
