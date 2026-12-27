// Package call pkg/skychat/call/signal.go c3-app-chat
package call

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

// SigType is a voice-signaling message kind.
type SigType uint8

const (
	// SigInvite offers a call (caller → callee).
	SigInvite SigType = iota + 1
	// SigAccept accepts an invite (callee → caller).
	SigAccept
	// SigDecline rejects an invite (callee → caller); Reason is human text.
	SigDecline
	// SigHangup ends an established call (either side).
	SigHangup
	// SigBusy signals the callee is already in a call.
	SigBusy
	// SigResume re-attaches a media conn to a call in progress. Keep it last, so that an older
	// peer reads an unknown type, declines, and ends the call.
	SigResume
	// SigRinging tells the caller the callee is ringing. Send it only when Sig.Progress asked,
	// because an older caller reads any frame but Accept as the end of the call.
	SigRinging
	// SigTone asks for and carries the callee's ringback tone, on its own conn so the tone
	// never queues ahead of the answer. See ringback.go.
	SigTone
)

// Sig is one signaling message. Invite and Accept also carry the codec and the RTP media
// port, which is identical over dmsg and skynet (skyenv).
type Sig struct {
	Type      SigType       `json:"type"`
	CallID    string        `json:"call_id"`
	FromPK    cipher.PubKey `json:"from_pk"`
	Codec     string        `json:"codec,omitempty"`
	MediaPort uint16        `json:"media_port,omitempty"`
	Reason    string        `json:"reason,omitempty"`
	// Resume on Invite or Accept says the sender can resume over a rebuilt transport. Arm it
	// only when both sides said so, or an older peer's hangup becomes a long wait.
	Resume bool `json:"resume,omitempty"`
	// Progress on an Invite asks the callee to send SigRinging, so the caller can tell
	// ringing from still trying to reach them.
	Progress bool `json:"progress,omitempty"`
	// Tone is the hex SHA-256 of a ringback tone, the callee's on SigRinging ("" for none)
	// or the one asked for on SigTone. ToneMime and ToneSize let a caller bound the fetch.
	Tone     string `json:"tone,omitempty"`
	ToneMime string `json:"tone_mime,omitempty"`
	ToneSize int    `json:"tone_size,omitempty"`
	// Data is one piece of a ringback tone, on a SigTone reply.
	Data []byte `json:"data,omitempty"`
}

const sigMaxLen = 64 << 10 // 64 KiB cap on a signaling frame

// writeSig writes one length-prefixed JSON signaling frame.
func writeSig(w io.Writer, s Sig) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if len(b) > sigMaxLen {
		return errors.New("voice: signaling frame too large")
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(b))) //nolint:gosec // len(b) is non-negative and capped at sigMaxLen
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

// readSig reads one length-prefixed JSON signaling frame.
func readSig(r io.Reader) (Sig, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Sig{}, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || n > sigMaxLen {
		return Sig{}, fmt.Errorf("voice: bad signaling frame length %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return Sig{}, err
	}
	var s Sig
	if err := json.Unmarshal(buf, &s); err != nil {
		return Sig{}, err
	}
	return s, nil
}

// DialFunc opens a signaling or media stream to peer:port over dmsg or skynet, trying the
// available networks. Both use the same port.
type DialFunc func(ctx context.Context, peer cipher.PubKey, port uint16) (net.Conn, error)

// ResumeHandler is called when a peer re-dials a call whose media transport failed. It
// answers SigAccept and hands conn to the session, or declines an unknown call.
type ResumeHandler func(sig Sig, conn net.Conn)

// ToneHandler is called when a caller asks for the ringback tone. It answers the request
// and closes the conn.
type ToneHandler func(req Sig, conn net.Conn)

// InviteHandler is called for an inbound invite on its live signaling conn. It accepts or
// declines, and must not block long.
type InviteHandler func(inv Sig, conn net.Conn)

// Signaler runs the voice control channel, accepting invites on one port over every given
// listener and dialing out via DialFunc. Frames are length-prefixed JSON.
type Signaler struct {
	localPK cipher.PubKey
	port    uint16
	dial    DialFunc
	log     *logging.Logger

	mu       sync.Mutex
	onInv    InviteHandler
	onResume ResumeHandler
	onTone   ToneHandler
	serving  []net.Listener
}

// NewSignaler builds a Signaler bound to the given local PK / port / dialer.
func NewSignaler(localPK cipher.PubKey, port uint16, dial DialFunc, log *logging.Logger) *Signaler {
	if log == nil {
		log = logging.MustGetLogger("voice-signal")
	}
	return &Signaler{localPK: localPK, port: port, dial: dial, log: log}
}

// SetInviteHandler registers the inbound-invite callback.
func (s *Signaler) SetInviteHandler(h InviteHandler) {
	s.mu.Lock()
	s.onInv = h
	s.mu.Unlock()
}

// SetResumeHandler registers the callback for a peer re-dialing a call. Unset, every
// resume is declined, which suits a build without call resumption.
func (s *Signaler) SetResumeHandler(h ResumeHandler) {
	s.mu.Lock()
	s.onResume = h
	s.mu.Unlock()
}

// SetToneHandler registers the callback for a ringback tone request. Left
// unset, every request is declined.
func (s *Signaler) SetToneHandler(h ToneHandler) {
	s.mu.Lock()
	s.onTone = h
	s.mu.Unlock()
}

// Serve accepts signaling on all listeners at once (pass dmsg and skynet, both on s.port).
// It returns when ctx is done or every listener has failed.
func (s *Signaler) Serve(ctx context.Context, listeners ...net.Listener) {
	s.mu.Lock()
	s.serving = listeners
	s.mu.Unlock()

	var wg sync.WaitGroup
	for _, lis := range listeners {
		if lis == nil {
			continue
		}
		wg.Add(1)
		go func(lis net.Listener) {
			defer wg.Done()
			s.acceptLoop(ctx, lis)
		}(lis)
	}
	go func() { <-ctx.Done(); s.closeListeners() }()
	wg.Wait()
}

// AddListener adds a listener after Serve has begun, such as a skynet one that registers
// late. It accepts until ctx is done.
func (s *Signaler) AddListener(ctx context.Context, lis net.Listener) {
	if lis == nil {
		return
	}
	s.mu.Lock()
	s.serving = append(s.serving, lis)
	s.mu.Unlock()
	go s.acceptLoop(ctx, lis)
}

func (s *Signaler) acceptLoop(ctx context.Context, lis net.Listener) {
	for {
		conn, err := lis.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.log.WithError(err).Debug("voice: signaling accept failed")
			return
		}
		go s.handleInbound(conn)
	}
}

// inboundSigTimeout bounds the wait for the first signal on a fresh inbound
// conn, so a peer that opens one and stays silent cannot hold it.
var inboundSigTimeout = 30 * time.Second

func (s *Signaler) handleInbound(conn net.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(inboundSigTimeout)) //nolint:errcheck
	sig, err := readSig(conn)
	_ = conn.SetReadDeadline(time.Time{}) //nolint:errcheck
	if err != nil {
		_ = conn.Close() //nolint:errcheck
		return
	}
	if sig.Type == SigResume {
		s.mu.Lock()
		h := s.onResume
		s.mu.Unlock()
		if h == nil {
			_ = writeSig(conn, Sig{Type: SigDecline, CallID: sig.CallID, FromPK: s.localPK, Reason: "resume not supported"}) //nolint:errcheck
			_ = conn.Close()                                                                                                 //nolint:errcheck
			return
		}
		h(sig, conn)
		return
	}
	if sig.Type == SigTone {
		s.mu.Lock()
		h := s.onTone
		s.mu.Unlock()
		if h == nil {
			_ = writeSig(conn, Sig{Type: SigDecline, CallID: sig.CallID, FromPK: s.localPK, Reason: "no ringback tone"}) //nolint:errcheck
			_ = conn.Close()                                                                                             //nolint:errcheck
			return
		}
		h(sig, conn)
		return
	}
	if sig.Type != SigInvite {
		// Only an invite, a resume or a tone request legitimately opens a
		// fresh signaling conn.
		_ = writeSig(conn, Sig{Type: SigDecline, CallID: sig.CallID, FromPK: s.localPK, Reason: "expected invite"}) //nolint:errcheck
		_ = conn.Close()                                                                                            //nolint:errcheck
		return
	}
	s.mu.Lock()
	h := s.onInv
	s.mu.Unlock()
	if h == nil {
		_ = writeSig(conn, Sig{Type: SigDecline, CallID: sig.CallID, FromPK: s.localPK, Reason: "voice not enabled"}) //nolint:errcheck
		_ = conn.Close()                                                                                              //nolint:errcheck
		return
	}
	h(sig, conn)
}

// ErrUnreachable marks a call whose signaling dial failed, so the peer is offline or out
// of reach. It differs from "rang and nobody answered".
var ErrUnreachable = errors.New("peer unreachable")

// inviteHooks is what an invite reports before its answer arrives. Either may
// be nil.
type inviteHooks struct {
	// sent: the invite was written to the peer's signaling port — the peer
	// is reachable and has it.
	sent func()
	// ringing: the peer said it is ringing (SigRinging).
	ringing func(Sig)
}

// Invite dials the peer, sends an Invite and returns the conn and reply. A non-accept
// reply closes the conn and returns nil conn, and a failed dial wraps ErrUnreachable.
func (s *Signaler) Invite(ctx context.Context, peer cipher.PubKey, callID, codec string, mediaPort uint16, hooks inviteHooks) (net.Conn, Sig, error) {
	conn, err := s.dial(ctx, peer, s.port)
	if err != nil {
		return nil, Sig{}, fmt.Errorf("voice: signaling dial: %w: %w", ErrUnreachable, err)
	}
	inv := Sig{Type: SigInvite, CallID: callID, FromPK: s.localPK, Codec: codec, MediaPort: mediaPort, Resume: true, Progress: true}
	if err := writeSig(conn, inv); err != nil {
		_ = conn.Close() //nolint:errcheck
		return nil, Sig{}, fmt.Errorf("voice: send invite: %w", err)
	}
	if hooks.sent != nil {
		hooks.sent()
	}
	reply, err := awaitReply(ctx, conn, hooks.ringing, func(c net.Conn) { s.cancelInvite(c, callID) })
	if err != nil {
		_ = conn.Close() //nolint:errcheck
		return nil, Sig{}, fmt.Errorf("voice: read invite reply: %w", err)
	}
	if reply.Type != SigAccept {
		_ = conn.Close() //nolint:errcheck
		return nil, reply, nil
	}
	return conn, reply, nil
}

// awaitReply reads one frame, bounded by ctx, then clears the read deadline for media.
// onGiveUp covers an early cancel. With onRinging set, SigRinging frames keep it waiting.
func awaitReply(ctx context.Context, conn net.Conn, onRinging func(Sig), onGiveUp func(net.Conn)) (Sig, error) {
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetReadDeadline(dl) //nolint:errcheck // not every conn honors one; onGiveUp still does
	}
	stop := context.AfterFunc(ctx, func() { onGiveUp(conn) })
	reply, err := readSig(conn)
	for err == nil && reply.Type == SigRinging && onRinging != nil {
		onRinging(reply)
		reply, err = readSig(conn)
	}
	stop()
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			// The read error is only "closed" from onGiveUp, so report the context's cause.
			// Callers add the "voice:" prefix.
			return Sig{}, fmt.Errorf("no answer: %w", ctxErr)
		}
		return Sig{}, err
	}
	_ = conn.SetReadDeadline(time.Time{}) //nolint:errcheck
	return reply, nil
}

// Resume re-dials the peer with the original call ID to continue a call whose media
// transport died, ringing nobody. On SigAccept the conn becomes the media conn.
func (s *Signaler) Resume(ctx context.Context, peer cipher.PubKey, callID string) (net.Conn, error) {
	conn, err := s.dial(ctx, peer, s.port)
	if err != nil {
		return nil, fmt.Errorf("voice: resume dial: %w", err)
	}
	if err := writeSig(conn, Sig{Type: SigResume, CallID: callID, FromPK: s.localPK}); err != nil {
		_ = conn.Close() //nolint:errcheck
		return nil, fmt.Errorf("voice: send resume: %w", err)
	}
	reply, err := awaitReply(ctx, conn, nil, func(c net.Conn) { _ = c.Close() }) //nolint:errcheck // best effort; the read below reports the outcome
	if err != nil {
		_ = conn.Close() //nolint:errcheck
		return nil, fmt.Errorf("voice: resume reply: %w", err)
	}
	if reply.Type != SigAccept {
		_ = conn.Close() //nolint:errcheck
		reason := reply.Reason
		if reason == "" {
			reason = sigTypeName(reply.Type)
		}
		return nil, fmt.Errorf("%w: %s", ErrResumeRefused, reason)
	}
	return conn, nil
}

// hangupWriteGrace bounds the wait on the farewell write. A write deadline is a no-op on
// some carriers (appnet's directConn), so stop waiting instead.
const hangupWriteGrace = 500 * time.Millisecond

// cancelInvite ends an unanswered invite, telling the callee why so ringing stops at once.
// The write is best-effort and bounded, because the close must happen regardless.
func (s *Signaler) cancelInvite(conn net.Conn, callID string) {
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		_ = writeSig(conn, Sig{Type: SigHangup, CallID: callID, FromPK: s.localPK, Reason: "caller hung up"}) //nolint:errcheck
	}()
	timer := time.NewTimer(hangupWriteGrace)
	defer timer.Stop()
	select {
	case <-sent:
	case <-timer.C:
	}
	_ = conn.Close() //nolint:errcheck // the close is the point; a conn already gone reports so
}

func (s *Signaler) closeListeners() {
	s.mu.Lock()
	ls := s.serving
	s.serving = nil
	s.mu.Unlock()
	for _, l := range ls {
		if l != nil {
			_ = l.Close() //nolint:errcheck
		}
	}
}
