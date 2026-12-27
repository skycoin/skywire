// Package call pkg/skychat/call/manager.go c3-app-chat
package call

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

// RingTimeout is how long an unanswered inbound call rings. Callers must derive their own
// budget from it, or they give up while the callee still rings.
const RingTimeout = ringTimeout

// ringTimeout bounds how long an unanswered inbound call rings before it's
// auto-declined (in ManualAnswer mode).
const ringTimeout = 45 * time.Second

// Config wires a Manager. The runtime supplies Dial and listeners, dmsg or skynet, with
// voice on the same port over both.
type Config struct {
	LocalPK cipher.PubKey
	// Dial opens a stream to peer:port over an available skywire network.
	Dial DialFunc
	// ConnPeer is the key of a connection that has no RemotePK method. Optional.
	ConnPeer func(net.Conn) (cipher.PubKey, bool)
	// SignalPort / MediaPort default to the skyenv voice ports when zero.
	SignalPort uint16
	// Codec is the template codec, used for the codec NAME in signaling. Defaults
	// to the PCM passthrough.
	Codec Codec
	// NewCodec builds a codec per session, since stateful codecs like Opus must not be shared.
	// It defaults to returning Codec.
	NewCodec func() Codec
	// NewSource and NewSink build a call's mic and speaker, defaulting to SilentSource and
	// NullSink.
	NewSource func() Source
	NewSink   func() Sink
	// OnIncoming decides at once whether to accept an invite, nil declining all. It is ignored
	// with ManualAnswer.
	OnIncoming func(inv Sig) bool
	// ManualAnswer makes invites ring until Answer or Decline, so the mic never streams without
	// an explicit answer. Ring, if set, is notified.
	ManualAnswer bool
	Ring         func(inv Sig)
	// Visualize, when true, taps each call's sent/received PCM into a small ring
	// so CallAudio can serve it for a live spectrogram. The audio is unaffected.
	Visualize bool
	Logger    *logging.Logger
}

// ringingCall is an inbound invite parked awaiting an explicit answer/decline.
type ringingCall struct {
	inv     Sig
	decided chan bool // buffered(1): true=answer, false=decline
	// toneFetches counts the caller's requests for our ringback tone.
	toneFetches int
}

// Manager owns the local voice endpoint: it accepts inbound calls via the
// Signaler and places outbound calls, holding one Session per active call.
type Manager struct {
	cfg Config
	sig *Signaler
	log *logging.Logger

	mu      sync.Mutex
	calls   map[string]*Session
	ringing map[string]*ringingCall
	taps    map[string]*callTap
	// devices records whether each live call opened a real mic and speaker.
	devices map[string]DeviceStatus
	// dialing holds calls this visor is placing until answered or failed, since they are in
	// neither Incoming nor Active.
	dialing map[string]*dialingCall
	// ownTone is the ringback tone this endpoint plays to its callers; nil
	// for none. tones holds the ones peers we called play, by peer.
	ownTone *tone
	tones   map[cipher.PubKey]*tone
	// blocked are the callers whose calls ring out unseen, see SetBlocked.
	blocked map[cipher.PubKey]bool
	// approval, when on, keeps every caller not in accepted from ringing,
	// see SetApproval.
	approval bool
	accepted map[cipher.PubKey]bool
	// refused are the recent calls turned away without ringing, see Refused.
	refused []Refused
}

// Refused is an incoming call turned away without ringing.
type Refused struct {
	CallID string
	Peer   cipher.PubKey
	// Reason is RefusedBusy or RefusedNotAccepted.
	Reason string
	At     time.Time
}

const (
	// RefusedBusy is a call that came while another was in progress.
	RefusedBusy = "busy"
	// RefusedNotAccepted is a call from a caller approval has not let in.
	RefusedNotAccepted = "not_accepted"
)

// refusedLinger is how long a refused call stays listed for a poller to see.
const refusedLinger = time.Minute

// refusedMax bounds the refused list against a caller redialing in a loop.
const refusedMax = 64

// dialingCall is an outbound invite in flight, or — for DialOutcomeLinger
// after it ended unanswered — the outcome of one.
type dialingCall struct {
	peer cipher.PubKey
	// cancel aborts the invite. It is what makes hanging up DURING the ring
	// possible — there is no session to close yet.
	cancel context.CancelFunc
	state  DialState
	reason string
	// tone is the hash of the ringback tone the peer announced; toneReady,
	// whether its bytes are here to play.
	tone      string
	toneReady bool
}

// Dial is one call this visor is placing, for a UI to show how it is going:
// still connecting, ringing, or — briefly, once over — why it did not connect.
type Dial struct {
	CallID string
	Peer   cipher.PubKey
	State  DialState
	// Reason is the detail behind an outcome, for a UI that wants more than
	// the state ("dmsg error 100 - entry is not found in discovery").
	Reason string
	// Ringback is true once the peer's own ringback tone is here to play
	// (DialRingback). False means play an ordinary ring.
	Ringback bool
}

// NewManager constructs a Manager. Call Serve to start accepting.
func NewManager(cfg Config) *Manager {
	if cfg.Logger == nil {
		cfg.Logger = logging.MustGetLogger("voice")
	}
	if cfg.NewCodec == nil {
		if cfg.Codec == nil {
			cfg.Codec = NewPCMCodec()
		}
		tmpl := cfg.Codec
		cfg.NewCodec = func() Codec { return tmpl } // stateless PCM: share the instance
	} else if cfg.Codec == nil {
		cfg.Codec = cfg.NewCodec() // derive the template for the signaling name
	}
	if cfg.NewSource == nil {
		cfg.NewSource = func() Source { return SilentSource{} }
	}
	if cfg.NewSink == nil {
		cfg.NewSink = func() Sink { return NullSink{} }
	}
	m := &Manager{cfg: cfg, log: cfg.Logger, calls: make(map[string]*Session), ringing: make(map[string]*ringingCall), taps: make(map[string]*callTap), dialing: make(map[string]*dialingCall), tones: make(map[cipher.PubKey]*tone)}
	m.sig = NewSignaler(cfg.LocalPK, cfg.SignalPort, cfg.Dial, cfg.Logger)
	m.sig.SetInviteHandler(m.handleInvite)
	m.sig.SetResumeHandler(m.handleResume)
	m.sig.SetToneHandler(m.handleTone)
	return m
}

// Serve accepts call signaling on the listeners, so pass both dmsg and skynet ones on
// SignalPort. It blocks until ctx is done.
func (m *Manager) Serve(ctx context.Context, listeners ...net.Listener) {
	m.sig.Serve(ctx, listeners...)
}

// AddListener joins an additional signaling listener after Serve has started
// (used for the skynet listener, which comes up after the dmsg one).
func (m *Manager) AddListener(ctx context.Context, lis net.Listener) {
	m.sig.AddListener(ctx, lis)
}

// beginDial registers an outbound call before the invite so it can be canceled. It returns
// the id, dial context and cleanup, which keeps an ended outcome (see endDial).
func (m *Manager) beginDial(ctx context.Context, peer cipher.PubKey) (string, context.Context, func()) {
	callID := newCallID()
	dctx, cancel := context.WithCancel(ctx) //nolint:gosec // cancel is called by the returned func
	m.mu.Lock()
	m.dialing[callID] = &dialingCall{peer: peer, cancel: cancel, state: DialConnecting}
	m.mu.Unlock()
	return callID, dctx, func() {
		m.mu.Lock()
		if d := m.dialing[callID]; d != nil && !d.state.Ended() {
			delete(m.dialing, callID)
		}
		m.mu.Unlock()
		cancel()
	}
}

// Call places a call to peer and blocks until answered, declined or out of ring budget, for
// callers such as the CLI. HTTP handlers should use Dial.
func (m *Manager) Call(ctx context.Context, peer cipher.PubKey) (*Session, error) {
	callID, dctx, done := m.beginDial(ctx, peer)
	defer done()
	return m.dial(dctx, callID, peer)
}

// Dial returns the call id at once, so a ringing call can be canceled. It takes a budget,
// not a request context, as HTTP write timeouts are shorter than the ring.
func (m *Manager) Dial(peer cipher.PubKey, budget time.Duration) string {
	ctx, cancel := context.WithTimeout(context.Background(), budget) //nolint:gosec // canceled by the goroutine below
	callID, dctx, done := m.beginDial(ctx, peer)
	go func() {
		defer cancel()
		defer done()
		if _, err := m.dial(dctx, callID, peer); err != nil {
			m.log.WithError(err).WithField("call", callID).
				Info("voice: outbound call ended before it connected")
		}
	}()
	return callID
}

// dial sends the invite and, on accept, starts the media session. Along the
// way it keeps the call's DialState current, and on a failure records why.
func (m *Manager) dial(ctx context.Context, callID string, peer cipher.PubKey) (*Session, error) {
	conn, reply, err := m.sig.Invite(ctx, peer, callID, m.cfg.Codec.Name(), m.cfg.SignalPort, inviteHooks{
		sent:    func() { m.setDialState(callID, DialCalling) },
		ringing: func(r Sig) { m.noteRinging(callID, peer, r) },
	})
	if err != nil {
		if state, why, ok := dialErrOutcome(ctx, m.dialState(callID), err); ok {
			m.endDial(callID, state, why)
		}
		return nil, err
	}
	if reply.Type != SigAccept {
		state, why := replyOutcome(reply)
		m.endDial(callID, state, why)
		reason := reply.Reason
		if reason == "" {
			reason = sigTypeName(reply.Type)
		}
		return nil, fmt.Errorf("voice: call not accepted: %s", reason)
	}
	sess := m.startSession(callID, peer, conn, ssrcFromPK(m.cfg.LocalPK))
	// The caller re-dials a broken transport, only with a peer that takes it. See Sig.Resume.
	if reply.Resume {
		sess.SetResume(func(rctx context.Context, id string) (net.Conn, error) {
			return m.resumeOutbound(rctx, id, peer)
		})
	} else {
		m.log.WithField("call", callID).Debug("voice: the peer predates call resumption; a broken transport ends the call")
	}
	// The session outlives the short invite ctx and ends when the conn closes.
	go func() { sess.Run(context.Background()); m.dropCall(callID) }() //nolint:gosec // session outlives the invite/request ctx by design
	return sess, nil
}

// handleInvite is the callee side. It decides by OnIncoming, or rings with ManualAnswer, and
// on accept runs a media Session on the same conn.
func (m *Manager) handleInvite(inv Sig, conn net.Conn) {
	if !m.isFromPeer(inv.FromPK, inv, conn) {
		m.log.WithField("claimed", inv.FromPK.Hex()).WithField("call", inv.CallID).Warn("voice: refused a call under another key")
		_ = writeSig(conn, Sig{Type: SigDecline, CallID: inv.CallID, FromPK: m.cfg.LocalPK, Reason: "declined"}) //nolint:errcheck
		_ = conn.Close()                                                                                         //nolint:errcheck
		return
	}
	if m.isBlocked(inv.FromPK) {
		m.ringUnseen(inv, conn)
		return
	}
	if !m.callerAccepted(inv.FromPK) {
		m.log.WithField("from", inv.FromPK.Hex()).WithField("call", inv.CallID).Info("voice: call from a caller not accepted yet, not ringing")
		m.noteRefused(inv, RefusedNotAccepted)
		_ = writeSig(conn, Sig{Type: SigDecline, CallID: inv.CallID, FromPK: m.cfg.LocalPK, Reason: "declined"}) //nolint:errcheck
		_ = conn.Close()                                                                                         //nolint:errcheck
		return
	}
	if m.busyWithOtherPeer(inv.FromPK) {
		m.log.WithField("from", inv.FromPK.Hex()).WithField("call", inv.CallID).Info("voice: already on a call, answering busy")
		m.noteRefused(inv, RefusedBusy)
		_ = writeSig(conn, Sig{Type: SigBusy, CallID: inv.CallID, FromPK: m.cfg.LocalPK, Reason: "busy"}) //nolint:errcheck
		_ = conn.Close()                                                                                  //nolint:errcheck
		return
	}
	if m.cfg.ManualAnswer {
		// Watch the conn so a caller hanging up mid ring stops the ring. Read through the watch.
		w := watchRing(conn)
		// Send ringing only after the call is registered, so the ringback tone can be served.
		var ringSent <-chan struct{}
		announce := func() {}
		if inv.Progress {
			announce = func() { ringSent = m.announceRinging(w, inv) }
		}
		out := m.ringAndWait(inv, w.gone, announce)
		if !announced(ringSent) {
			_ = w.Close() //nolint:errcheck // wedged mid-frame; an answer behind it would be garbled
			return
		}
		switch out {
		case ringAnswered:
			w.answer()
			m.accept(inv, w)
		case ringAbandoned:
			// Nobody to decline to: the caller has already hung up, and the
			// write would only block on a conn that is on its way out.
			_ = w.Close() //nolint:errcheck
		case ringTimedOut:
			_ = writeSig(w, Sig{Type: SigDecline, CallID: inv.CallID, FromPK: m.cfg.LocalPK, Reason: "no answer"}) //nolint:errcheck
			_ = w.Close()                                                                                          //nolint:errcheck
		default:
			// Said apart from the ring running out, so the caller can be
			// told which: this used to say "no answer" for both.
			_ = writeSig(w, Sig{Type: SigDecline, CallID: inv.CallID, FromPK: m.cfg.LocalPK, Reason: "declined"}) //nolint:errcheck
			_ = w.Close()                                                                                         //nolint:errcheck
		}
		return
	}
	if m.cfg.OnIncoming == nil || !m.cfg.OnIncoming(inv) {
		_ = writeSig(conn, Sig{Type: SigDecline, CallID: inv.CallID, FromPK: m.cfg.LocalPK, Reason: "declined"}) //nolint:errcheck
		_ = conn.Close()                                                                                         //nolint:errcheck
		return
	}
	m.accept(inv, conn)
}

// busyWithOtherPeer reports a call with anyone but peer. The same peer is let through, as
// its new invite is a redial or glare.
func (m *Manager) busyWithOtherPeer(peer cipher.PubKey) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, sess := range m.calls {
		if sess.Peer() != peer {
			return true
		}
	}
	for _, rc := range m.ringing {
		if rc.inv.FromPK != peer {
			return true
		}
	}
	for _, d := range m.dialing {
		if !d.state.Ended() && d.peer != peer {
			return true
		}
	}
	return false
}

// SetApproval sets approval and the accepted callers, and with it on others are declined
// without ringing. Skychat owns the setting.
func (m *Manager) SetApproval(on bool, accepted []cipher.PubKey) {
	set := make(map[cipher.PubKey]bool, len(accepted))
	for _, pk := range accepted {
		set[pk] = true
	}
	m.mu.Lock()
	m.approval, m.accepted = on, set
	m.mu.Unlock()
}

func (m *Manager) callerAccepted(pk cipher.PubKey) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.approval || m.accepted[pk]
}

func (m *Manager) noteRefused(inv Sig, reason string) {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.refused = append(m.pruneRefusedLocked(now), Refused{CallID: inv.CallID, Peer: inv.FromPK, Reason: reason, At: now})
	if len(m.refused) > refusedMax {
		m.refused = m.refused[len(m.refused)-refusedMax:]
	}
}

func (m *Manager) pruneRefusedLocked(now time.Time) []Refused {
	kept := m.refused[:0]
	for _, r := range m.refused {
		if now.Sub(r.At) < refusedLinger {
			kept = append(kept, r)
		}
	}
	return kept
}

// Refused returns the calls turned away without ringing in the last
// minute, oldest first, so a call log can record who tried.
func (m *Manager) Refused() []Refused {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.refused = m.pruneRefusedLocked(time.Now())
	return append([]Refused(nil), m.refused...)
}

// SetBlocked replaces the callers whose calls never ring here. The owner of
// the block list (skychat) hands it over, since this side has none of its own.
func (m *Manager) SetBlocked(pks []cipher.PubKey) {
	blocked := make(map[cipher.PubKey]bool, len(pks))
	for _, pk := range pks {
		blocked[pk] = true
	}
	m.mu.Lock()
	m.blocked = blocked
	m.mu.Unlock()
}

func (m *Manager) isBlocked(pk cipher.PubKey) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.blocked[pk]
}

// A blocked caller hears a short ring, then the decline a person pressing
// decline sends, so the call ends promptly and the block reads as a refusal.
var blockedRingMin, blockedRingMax = 3 * time.Second, 8 * time.Second

func blockedRing() time.Duration {
	var b [8]byte
	_, _ = rand.Read(b[:])                                                                                       //nolint:errcheck
	return blockedRingMin + time.Duration(binary.BigEndian.Uint64(b[:])%uint64(blockedRingMax-blockedRingMin+1)) //nolint:gosec // the range is positive
}

// ringUnseen rings a blocked caller for blockedRing, without our tone, and
// then declines. Nothing rings here.
func (m *Manager) ringUnseen(inv Sig, conn net.Conn) {
	w := watchRing(conn)
	var ringSent <-chan struct{}
	if inv.Progress {
		ringSent = m.sendRinging(w, Sig{Type: SigRinging, CallID: inv.CallID, FromPK: m.cfg.LocalPK})
	}
	m.log.WithField("from", inv.FromPK.Hex()).WithField("call", inv.CallID).Info("voice: call from a blocked peer, not ringing")
	timeout := time.NewTimer(blockedRing())
	defer timeout.Stop()
	select {
	case <-w.gone:
	case <-timeout.C:
		if announced(ringSent) {
			_ = writeSig(w, Sig{Type: SigDecline, CallID: inv.CallID, FromPK: m.cfg.LocalPK, Reason: "declined"}) //nolint:errcheck
		}
	}
	_ = w.Close() //nolint:errcheck
}

// ringOutcome is how a ring ended.
type ringOutcome int

const (
	// ringAnswered: someone picked up.
	ringAnswered ringOutcome = iota
	// ringDeclined: an explicit decline. The caller is still there and is
	// owed an answer.
	ringDeclined
	// ringTimedOut: nobody picked up before the ring timeout. Also owed one.
	ringTimedOut
	// ringAbandoned: the caller hung up before anyone picked up.
	ringAbandoned
)

// ringAndWait parks an invite until answered, declined, abandoned (gone) or timed out.
// announce runs once it rings and must not block.
func (m *Manager) ringAndWait(inv Sig, gone <-chan struct{}, announce func()) ringOutcome {
	rc := &ringingCall{inv: inv, decided: make(chan bool, 1)}
	m.mu.Lock()
	m.ringing[inv.CallID] = rc
	m.mu.Unlock()
	if m.cfg.Ring != nil {
		m.cfg.Ring(inv)
	}
	if announce != nil {
		announce()
	}
	m.log.WithField("from", inv.FromPK.Hex()).WithField("call", inv.CallID).
		Info("voice: incoming call RINGING — answer with `skychat voice answer <id>`")

	timeout := time.NewTimer(ringTimeout)
	defer timeout.Stop()
	out := ringDeclined
	select {
	case ok := <-rc.decided:
		if ok {
			out = ringAnswered
		}
	case <-gone:
		out = ringAbandoned
	case <-timeout.C:
		out = ringTimedOut
	}
	m.mu.Lock()
	delete(m.ringing, inv.CallID)
	m.mu.Unlock()
	if out == ringAbandoned {
		m.log.WithField("from", inv.FromPK.Hex()).WithField("call", inv.CallID).
			Info("voice: caller hung up before the call was answered")
	}
	return out
}

// accept replies SigAccept and starts the media session over conn.
func (m *Manager) accept(inv Sig, conn net.Conn) {
	ack := Sig{Type: SigAccept, CallID: inv.CallID, FromPK: m.cfg.LocalPK, Codec: m.cfg.Codec.Name(), MediaPort: m.cfg.SignalPort, Resume: true}
	if err := writeSig(conn, ack); err != nil {
		_ = conn.Close() //nolint:errcheck
		return
	}
	sess := m.startSession(inv.CallID, inv.FromPK, conn, ssrcFromPK(m.cfg.LocalPK))
	// We answered, so wait to be re-dialed, since two dialers make two replacements. Only if
	// the caller resumes (see Sig.Resume).
	if inv.Resume {
		sess.SetAwaitResume()
	} else {
		m.log.WithField("call", inv.CallID).Debug("voice: the caller predates call resumption; a broken transport ends the call")
	}
	go func() { sess.Run(context.Background()); m.dropCall(inv.CallID) }() //nolint:gosec // session outlives the invite/request ctx by design
}

// Answer accepts a ringing inbound call by id (ManualAnswer mode).
func (m *Manager) Answer(callID string) error { return m.decide(callID, true) }

// Decline rejects a ringing inbound call by id.
func (m *Manager) Decline(callID string) error { return m.decide(callID, false) }

func (m *Manager) decide(callID string, ok bool) error {
	m.mu.Lock()
	rc := m.ringing[callID]
	m.mu.Unlock()
	if rc == nil {
		return errors.New("voice: no ringing call with that id")
	}
	select {
	case rc.decided <- ok:
	default: // already decided
	}
	return nil
}

// Dialing returns unanswered outbound calls and their progress, and for DialOutcomeLinger
// those that ended unanswered (State.Ended()).
func (m *Manager) Dialing() []Dial {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Dial, 0, len(m.dialing))
	for id, d := range m.dialing {
		out = append(out, Dial{CallID: id, Peer: d.peer, State: d.state, Reason: d.reason, Ringback: d.toneReady})
	}
	return out
}

// dialState is where the outbound call callID has got to; "" once it is gone.
func (m *Manager) dialState(callID string) DialState {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d := m.dialing[callID]; d != nil {
		return d.state
	}
	return ""
}

// Incoming returns the invites of calls currently ringing (awaiting answer).
func (m *Manager) Incoming() []Sig {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Sig, 0, len(m.ringing))
	for _, rc := range m.ringing {
		out = append(out, rc.inv)
	}
	return out
}

func (m *Manager) startSession(callID string, peer cipher.PubKey, conn net.Conn, ssrc uint32) *Session {
	src := m.cfg.NewSource()
	sink := m.cfg.NewSink()
	dev := deviceStatus(src, sink)
	if m.cfg.Visualize {
		tap := &callTap{sent: newAudioRing(sampleRate), recv: newAudioRing(sampleRate)} // ~1s each
		src = &teeSource{inner: src, ring: tap.sent}
		sink = &teeSink{inner: sink, ring: tap.recv}
		m.mu.Lock()
		m.taps[callID] = tap
		m.mu.Unlock()
	}
	sess := NewSession(callID, conn, m.cfg.NewCodec(), src, sink, ssrc, m.log)
	sess.SetPeer(peer)
	m.mu.Lock()
	m.calls[callID] = sess
	if m.devices == nil {
		m.devices = make(map[string]DeviceStatus)
	}
	m.devices[callID] = dev
	m.mu.Unlock()
	m.log.WithField("call", callID).Info("voice: call established")
	return sess
}

// CallAudio returns the most recent buffered sent + received PCM for a call
// (Visualize mode). Used to drive a live spectrogram.
func (m *Manager) CallAudio(callID string) (sent, recv []int16, err error) {
	m.mu.Lock()
	tap := m.taps[callID]
	m.mu.Unlock()
	if tap == nil {
		return nil, nil, errors.New("voice: no visualized audio for that call")
	}
	return tap.sent.snapshot(), tap.recv.snapshot(), nil
}

func (m *Manager) dropCall(callID string) {
	m.mu.Lock()
	sess := m.calls[callID]
	delete(m.calls, callID)
	delete(m.taps, callID)
	delete(m.devices, callID)
	m.mu.Unlock()
	if sess != nil {
		sess.Close()
		// Log the reason, or a peer hangup and a transport collapse look the same.
		reason := sess.EndReason()
		if reason == "" {
			reason = "hung up here"
		}
		m.log.WithField("call", callID).WithField("reason", reason).Info("voice: call ended")
	}
}

// Hangup ends an active call, sending a farewell before closing so the peer does not try to
// reconnect (see byeFrame).
func (m *Manager) Hangup(callID string) error {
	m.mu.Lock()
	sess := m.calls[callID]
	dial := m.dialing[callID]
	m.mu.Unlock()
	if sess != nil {
		sess.Close()
		return nil
	}
	// Still ringing, so canceling the invite is the hangup. On an ended call it dismisses the
	// shown outcome.
	if dial != nil {
		dial.cancel()
		m.mu.Lock()
		if dial.state.Ended() && m.dialing[callID] == dial {
			delete(m.dialing, callID)
		}
		m.mu.Unlock()
		return nil
	}
	return errors.New("voice: no such call")
}

// SetMute sets a call's mute state. mic silences what the peer hears, speaker silences what
// we hear.
func (m *Manager) SetMute(callID string, mic, speaker bool) error {
	m.mu.Lock()
	sess := m.calls[callID]
	m.mu.Unlock()
	if sess == nil {
		return errors.New("voice: no such call")
	}
	sess.SetMicMuted(mic)
	sess.SetSpeakerMuted(speaker)
	return nil
}

// Active returns the ids of live calls.
func (m *Manager) Active() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]string, 0, len(m.calls))
	for id := range m.calls {
		ids = append(ids, id)
	}
	return ids
}

func newCallID() string {
	var b [8]byte
	_, _ = rand.Read(b[:]) //nolint:errcheck
	return hex.EncodeToString(b[:])
}

// ssrcFromPK derives a stable RTP SSRC from the sender PK (first 4 bytes).
func ssrcFromPK(pk cipher.PubKey) uint32 {
	return binary.BigEndian.Uint32(pk[1:5])
}

func sigTypeName(t SigType) string {
	switch t {
	case SigDecline:
		return "declined"
	case SigBusy:
		return "busy"
	case SigHangup:
		return "hung up"
	default:
		return fmt.Sprintf("sig(%d)", t)
	}
}

// CallDevices reports whether the live call callID has a real microphone and
// speaker, or is sending silence and dropping the peer's audio.
func (m *Manager) CallDevices(callID string) (DeviceStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	dev, ok := m.devices[callID]
	if !ok {
		return DeviceStatus{}, errors.New("voice: no such call")
	}
	return dev, nil
}
