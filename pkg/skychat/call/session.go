// Package call pkg/skychat/call/session.go c3-app-chat
package call

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtp"

	"github.com/skycoin/skywire/pkg/cipher"

	"github.com/skycoin/skywire/pkg/logging"
)

// rtpPayloadType is a dynamic payload type; the actual codec is agreed in
// signaling (Sig.Codec), so the number is just a stable tag on the wire.
const rtpPayloadType = 96

// byeFrame is a zero length end of call frame, sent before closing so a hangup is not taken
// for a dead session and re-dialed. RTP never produces it, and old peers skip it.
var byeFrame = [2]byte{0, 0}

// ResumeFunc rebuilds a call's media conn, blocking until it has one or gives up on its own
// budget.
type ResumeFunc func(ctx context.Context, callID string) (net.Conn, error)

// Session is one call's media plane, RTP with a 2 byte big-endian length prefix over a
// Noise encrypted conn. With a ResumeFunc a lost conn is rebuilt.
type Session struct {
	CallID string

	// connMu guards the media conn and its generation. The conn is swapped
	// rather than fixed because a call outlives it: see tryResume.
	connMu sync.Mutex
	conn   net.Conn
	gen    uint64
	closed bool

	// resumeMu serializes reconnection so the two loops, which both notice
	// the same broken conn, produce one replacement between them.
	resumeMu sync.Mutex
	// resume re-dials, for the side that placed the call. Exactly one of
	// resume / awaitResume is set; neither means a broken conn ends the call.
	resume ResumeFunc
	// awaitResume marks the side that waits to be re-dialed. AdoptConn takes the new conn even
	// if the break went unnoticed.
	awaitResume bool
	// adoptCh is closed by AdoptConn and replaced, so a loop can wait for the
	// peer's replacement conn to arrive.
	adoptCh chan struct{}

	// peer is who this call is with, kept so a resume can be checked against
	// it.
	peer cipher.PubKey
	// hungUp is closed by Close, so a hangup during a reconnect takes effect at once.
	hungUp chan struct{}

	codec  Codec
	source Source
	sink   Sink
	ssrc   uint32
	log    *logging.Logger

	// micMuted sends silence and spkMuted drops playback. Both keep RTP flowing so keepalive is
	// unaffected.
	micMuted atomic.Bool
	spkMuted atomic.Bool

	closeOnce sync.Once

	// writeMu serializes conn writes, or byeFrame from another goroutine could split a frame.
	writeMu sync.Mutex

	// endReason is why the call ended, read by EndReason after the loops stop.
	endMu     sync.Mutex
	endReason string
}

// noteEnd records only the first reason, since a later one is caused by the conn closing.
func (s *Session) noteEnd(reason string) {
	s.endMu.Lock()
	if s.endReason == "" {
		s.endReason = reason
	}
	s.endMu.Unlock()
}

// EndReason says why the call ended, for whoever logs that it did. Empty
// while it is still running.
func (s *Session) EndReason() string {
	s.endMu.Lock()
	defer s.endMu.Unlock()
	return s.endReason
}

// SetMicMuted toggles whether our captured audio is sent to the peer.
func (s *Session) SetMicMuted(m bool) { s.micMuted.Store(m) }

// SetSpeakerMuted toggles whether received audio is played locally.
func (s *Session) SetSpeakerMuted(m bool) { s.spkMuted.Store(m) }

// MicMuted / SpeakerMuted report the current mute state (for the UI).
func (s *Session) MicMuted() bool     { return s.micMuted.Load() }
func (s *Session) SpeakerMuted() bool { return s.spkMuted.Load() }

// NewSession builds a media session over conn with the given codec + audio.
func NewSession(callID string, conn net.Conn, codec Codec, source Source, sink Sink, ssrc uint32, log *logging.Logger) *Session {
	if log == nil {
		log = logging.MustGetLogger("voice-session")
	}
	if source == nil {
		source = SilentSource{}
	}
	if sink == nil {
		sink = NullSink{}
	}
	return &Session{CallID: callID, conn: conn, codec: codec, source: source, sink: sink, ssrc: ssrc, log: log, hungUp: make(chan struct{}), adoptCh: make(chan struct{})}
}

// SetResume lets the calling side rebuild a failed conn. Without it or SetAwaitResume a
// broken conn ends the call.
func (s *Session) SetResume(r ResumeFunc) {
	s.connMu.Lock()
	s.resume = r
	s.connMu.Unlock()
}

// SetAwaitResume marks the side that waits to be re-dialed rather than
// dialing. Only one side may dial, or one break becomes two conns.
func (s *Session) SetAwaitResume() {
	s.connMu.Lock()
	s.awaitResume = true
	s.connMu.Unlock()
}

// SetPeer records who the call is with, so a resume arriving later can be
// checked against it.
func (s *Session) SetPeer(pk cipher.PubKey) {
	s.connMu.Lock()
	s.peer = pk
	s.connMu.Unlock()
}

// Peer returns who the call is with.
func (s *Session) Peer() cipher.PubKey {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	return s.peer
}

// Closed reports whether the call was hung up here, so a late resume is declined.
func (s *Session) Closed() bool {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	return s.closed
}

// AdoptConn installs a conn the peer re-dialed and reports whether it took it. It does not
// require that this side noticed, and closing the old conn wakes blocked loops.
func (s *Session) AdoptConn(next net.Conn) bool {
	s.connMu.Lock()
	if s.closed {
		s.connMu.Unlock()
		return false
	}
	old := s.conn
	s.conn = next
	s.gen++
	close(s.adoptCh)
	s.adoptCh = make(chan struct{})
	s.connMu.Unlock()
	_ = old.Close() //nolint:errcheck // wakes the loops still reading it
	s.log.WithField("call", s.CallID).Info("voice: media transport re-established (peer re-dialed)")
	return true
}

// adoptWaiter returns a channel closed by the next AdoptConn.
func (s *Session) adoptWaiter() <-chan struct{} {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	return s.adoptCh
}

// media returns the current conn and its generation. The loops must re-read it every frame,
// since a resume changes it.
func (s *Session) media() (net.Conn, uint64) {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	return s.conn, s.gen
}

// waitForAdoption waits for the peer's re-dial, a budget running out or a hangup. The
// budget is longer than the dialer's so this side does not give up first.
func (s *Session) waitForAdoption(ctx context.Context, gen uint64) error {
	waiter := s.adoptWaiter()
	// Already adopted between the loop failing and us getting here.
	s.connMu.Lock()
	moved := s.gen != gen
	s.connMu.Unlock()
	if moved {
		return nil
	}
	timer := time.NewTimer(adoptWaitBudget)
	defer timer.Stop()
	select {
	case <-waiter:
		return nil
	case <-timer.C:
		return errors.New("voice: the peer did not reconnect")
	case <-ctx.Done():
		return ctx.Err()
	}
}

// tryResume rebuilds the conn after generation gen failed and reports whether to go on.
// Loops must then restart at a frame boundary and drop any partial frame.
func (s *Session) tryResume(ctx context.Context, gen uint64) bool {
	s.resumeMu.Lock()
	defer s.resumeMu.Unlock()

	s.connMu.Lock()
	closed, cur, resume, await := s.closed, s.gen, s.resume, s.awaitResume
	s.connMu.Unlock()
	if closed || (resume == nil && !await) {
		return false
	}
	if cur != gen {
		return true // already rebuilt — by the other loop, or by an adoption
	}
	if ctx.Err() != nil {
		// The other loop already ended the call, so this is not a transport failure to log.
		return false
	}

	s.log.WithField("call", s.CallID).Info("voice: media transport failed — reconnecting")
	// A hangup cancels the attempt at once rather than after the budget.
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-s.hungUp:
			cancel()
		case <-rctx.Done():
		}
	}()

	var next net.Conn
	var err error
	if await {
		err = s.waitForAdoption(rctx, gen)
	} else {
		next, err = resume(rctx, s.CallID)
	}

	// Re-read the generation after the wait, as the peer's re-dial may have been adopted.
	s.connMu.Lock()
	adopted := s.gen != gen
	s.connMu.Unlock()
	if adopted {
		if next != nil {
			_ = next.Close() //nolint:errcheck // the adoption got there first
		}
		return true
	}
	if err != nil {
		s.log.WithError(err).WithField("call", s.CallID).Info("voice: could not reconnect the call")
		return false
	}

	s.connMu.Lock()
	if s.closed {
		s.connMu.Unlock()
		_ = next.Close() //nolint:errcheck // hung up while we were reconnecting
		return false
	}
	old := s.conn
	s.conn = next
	s.gen++
	s.connMu.Unlock()
	// Closing the old conn is what wakes the other loop, still blocked on a
	// socket that will never deliver again.
	_ = old.Close() //nolint:errcheck
	s.log.WithField("call", s.CallID).Info("voice: media transport re-established")
	return true
}

// Run drives both media loops until ctx is done or the conn fails, then closes
// the conn. Blocks; call in a goroutine.
func (s *Session) Run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); defer cancel(); s.sendLoop(ctx) }()
	go func() { defer wg.Done(); defer cancel(); s.recvLoop(ctx) }()
	<-ctx.Done()
	s.Close()
	wg.Wait()
}

// sendLoop sends one encoded RTP frame every frameMillis, ticker paced so any source keeps
// real time cadence.
func (s *Session) sendLoop(ctx context.Context) {
	tick := time.NewTicker(frameMillis * time.Millisecond)
	defer tick.Stop()
	pcm := make([]int16, frameSamples)
	// One frame is ONE write — header and body together — so nothing can
	// land between them: see writeMu.
	frame := make([]byte, 0, 2+1500)
	var seq uint16
	var ts uint32
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if _, err := s.source.Read(pcm); err != nil {
			if err != io.EOF {
				s.log.WithError(err).Debug("voice: source read")
			}
			s.noteEnd("microphone stopped: " + err.Error())
			return
		}
		// Mic muted → send a silent frame (keeps cadence/keepalive; peer just
		// hears nothing) instead of our capture.
		if s.micMuted.Load() {
			for i := range pcm {
				pcm[i] = 0
			}
		}
		payload, err := s.codec.Encode(pcm)
		if err != nil {
			s.log.WithError(err).Debug("voice: encode")
			continue
		}
		pkt := &rtp.Packet{
			Version:        2,
			PayloadType:    rtpPayloadType,
			SequenceNumber: seq,
			Timestamp:      ts,
			SSRC:           s.ssrc,
			Payload:        payload,
		}
		raw, err := pkt.Marshal()
		if err != nil {
			s.log.WithError(err).Debug("voice: rtp marshal")
			continue
		}
		if len(raw) > 0xffff {
			continue
		}
		frame = binary.BigEndian.AppendUint16(frame[:0], uint16(len(raw))) //nolint:gosec // guarded above
		frame = append(frame, raw...)
		conn, gen := s.media()
		if err := s.writeMedia(conn, frame); err != nil {
			if s.awaitRecvVerdict(ctx, gen) && s.tryResume(ctx, gen) {
				continue // this frame is lost; the next one goes on the new conn
			}
			s.noteEnd("send failed: " + err.Error())
			return
		}
		seq++
		ts += frameSamples
	}
}

// awaitRecvVerdict delays resuming after a failed write until recvLoop can read a farewell,
// and reports whether the call is still on.
func (s *Session) awaitRecvVerdict(ctx context.Context, gen uint64) bool {
	if _, cur := s.media(); cur != gen {
		return true // the receive loop has already rebuilt the conn
	}
	timer := time.NewTimer(hangupWriteGrace)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-s.hungUp:
		return false
	case <-timer.C:
		return true
	}
}

// recvLoop reads, decodes and plays RTP packets. The reliable stream keeps order, so there
// is no jitter buffer.
func (s *Session) recvLoop(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		conn, gen := s.media()
		var hdr [2]byte
		if _, err := io.ReadFull(conn, hdr[:]); err != nil {
			if s.tryResume(ctx, gen) {
				continue // start again at a frame boundary on the new conn
			}
			s.noteEnd(recvEndReason(err))
			return
		}
		n := binary.BigEndian.Uint16(hdr[:])
		if n == 0 {
			// The peer's byeFrame ends the call, so do not call tryResume.
			s.noteEnd("peer hung up")
			return
		}
		raw := make([]byte, n)
		if _, err := io.ReadFull(conn, raw); err != nil {
			if s.tryResume(ctx, gen) {
				continue
			}
			s.noteEnd(recvEndReason(err))
			return
		}
		var pkt rtp.Packet
		if err := pkt.Unmarshal(raw); err != nil {
			s.log.WithError(err).Debug("voice: rtp unmarshal")
			continue
		}
		pcm, err := s.codec.Decode(pkt.Payload)
		if err != nil {
			s.log.WithError(err).Debug("voice: decode")
			continue
		}
		// Speaker muted ("mute the caller") → decode (to keep the codec state
		// consistent) but drop playback.
		if s.spkMuted.Load() {
			continue
		}
		if _, err := s.sink.Write(pcm); err != nil {
			s.log.WithError(err).Debug("voice: sink write")
			s.noteEnd("speaker stopped: " + err.Error())
			return
		}
	}
}

// writeMedia writes one whole frame to conn, serialized with every other
// media write (see writeMu).
func (s *Session) writeMedia(conn net.Conn, frame []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := conn.Write(frame)
	return err
}

// sayBye writes the farewell best effort and strictly bounded, so a wedged conn cannot
// delay the close.
func (s *Session) sayBye(conn net.Conn) {
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		_ = s.writeMedia(conn, byeFrame[:]) //nolint:errcheck // a conn already gone reports so; the close is the point
	}()
	timer := time.NewTimer(hangupWriteGrace)
	defer timer.Stop()
	select {
	case <-sent:
	case <-timer.C:
	}
}

// recvEndReason names a failed media read, telling a clean EOF hangup from a lost transport.
func recvEndReason(err error) string {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return "peer hung up"
	}
	return "transport closed: " + err.Error()
}

// Close says bye and closes the conn, idempotently. It also closes Closer sources and sinks,
// or a blocking Read would wedge sendLoop and Run.
func (s *Session) Close() {
	s.closeOnce.Do(func() {
		// Set closed before the conn, so a racing reconnect drops the conn it built.
		s.connMu.Lock()
		s.closed = true
		conn := s.conn
		s.connMu.Unlock()
		// Record before closing, or the hanging up side would report "send failed" as its reason.
		s.noteEnd("hung up here")
		close(s.hungUp)
		// Before the close, so the peer learns this is a hangup and not the
		// transport failing under it: see byeFrame.
		s.sayBye(conn)
		_ = conn.Close() //nolint:errcheck
		if c, ok := s.source.(io.Closer); ok {
			_ = c.Close() //nolint:errcheck
		}
		if c, ok := s.sink.(io.Closer); ok {
			_ = c.Close() //nolint:errcheck
		}
	})
}
