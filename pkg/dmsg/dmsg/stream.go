// Package dmsg pkg/dmsg/dmsg/stream.go c1-net-dmsg
package dmsg

import (
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/0magnet/yamux"
	"github.com/xtaci/smux"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/noise"
	"github.com/skycoin/skywire/pkg/logging"
)

// Stream represents a dmsg connection between two dmsg clients.
//
// Exactly one of yStr / sStr / qStr is non-nil — the underlying mux stream that
// carries this dmsg stream (yamux, smux, or a native QUIC stream for #2607
// dmsg-over-QUIC). The end-to-end client↔client Noise (ns/nsConn) rides on top
// of whichever it is, so client↔client confidentiality through the relay is
// identical across transports.
type Stream struct {
	readIdleMx    sync.Mutex
	readIdleUntil time.Time // zero once the application has set a deadline

	ses  *ClientSession // back reference
	yStr *yamux.Stream
	sStr *smux.Stream
	qStr quicStream
	// The following fields are to be filled after handshake.
	lAddr   Addr
	rAddr   Addr
	ns      *noise.Noise
	nsConn  *noise.ReadWriter
	closeMu sync.Mutex
	close   func() // to be called when closing
	log     logging.FieldLogger

	// traffic, when set, counts this accepted stream's bytes for its port.
	traffic *portTraffic
	// census records this stream for StreamCensus.
	census atomic.Pointer[censusEntry]
}

// muxStreamConn is the minimal interface the dmsg stream protocol needs from
// the underlying mux stream — satisfied by *yamux.Stream, *smux.Stream, and
// *quic.Stream alike.
type muxStreamConn interface {
	io.Reader
	io.Writer
	io.Closer
	SetDeadline(time.Time) error
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
}

// muxStream returns the active underlying mux stream. Exactly one of the three
// stream fields is set for a given Stream.
func (s *Stream) muxStream() muxStreamConn {
	switch {
	case s.sStr != nil:
		return s.sStr
	case s.qStr != nil:
		return s.qStr
	default:
		return s.yStr
	}
}

func newInitiatingStream(cSes *ClientSession) (*Stream, error) {
	switch {
	case cSes.sm.smux != nil:
		sStr, err := cSes.sm.smux.OpenStream()
		if err != nil {
			return nil, err
		}
		return &Stream{ses: cSes, sStr: sStr}, nil
	case cSes.sm.quic != nil:
		ctx, cancel := context.WithTimeout(context.Background(), quicStreamOpenTimeout)
		qStr, err := cSes.sm.quic.OpenStreamSync(ctx)
		cancel()
		if err != nil {
			return nil, err
		}
		return &Stream{ses: cSes, qStr: qStr}, nil
	}
	yStr, err := cSes.sm.yamux.OpenStream()
	if err != nil {
		return nil, err
	}
	return &Stream{ses: cSes, yStr: yStr}, nil

}

func newRespondingStream(cSes *ClientSession) (*Stream, error) {
	switch {
	case cSes.sm.smux != nil:
		sStr, err := cSes.sm.smux.AcceptStream()
		if err != nil {
			return nil, err
		}
		return &Stream{ses: cSes, sStr: sStr}, nil
	case cSes.sm.quic != nil:
		qStr, err := cSes.sm.quic.AcceptStream(context.Background())
		if err != nil {
			return nil, err
		}
		return &Stream{ses: cSes, qStr: qStr}, nil
	}
	yStr, err := cSes.sm.yamux.AcceptStream()
	if err != nil {
		return nil, err
	}
	return &Stream{ses: cSes, yStr: yStr}, nil
}

// Close closes the dmsg stream.
func (s *Stream) Close() error {
	if s == nil {
		return nil
	}
	s.census.Load().set(0, "closed")
	s.closeMu.Lock()
	closeFn := s.close
	s.closeMu.Unlock()
	if closeFn != nil {
		closeFn()
	}
	if s.sStr != nil || s.yStr != nil || s.qStr != nil {
		return s.muxStream().Close()
	}
	return nil
}

// Logger returns the internal logging.FieldLogger instance.
func (s *Stream) Logger() logging.FieldLogger {
	return s.log
}

func (s *Stream) writeRequest(rAddr Addr) (req StreamRequest, err error) {
	// Reserve stream in porter.
	var lPort uint16
	var closeFn func()
	if lPort, closeFn, err = s.ses.porter.ReserveEphemeral(context.Background(), s); err != nil {
		return req, err
	}
	s.closeMu.Lock()
	s.close = closeFn
	s.closeMu.Unlock()

	// Prepare fields.
	if err = s.prepareFields(true, Addr{PK: s.ses.LocalPK(), Port: lPort}, rAddr); err != nil {
		return req, err
	}

	// Prepare request.
	var nsMsg []byte
	if nsMsg, err = s.ns.MakeHandshakeMessage(); err != nil {
		return req, err
	}
	req = StreamRequest{
		Timestamp:            time.Now().UnixNano(),
		SrcAddr:              s.lAddr,
		DstAddr:              s.rAddr,
		NoiseMsg:             nsMsg,
		AcceptsServerRefusal: true,
	}
	obj, err := MakeSignedStreamRequest(&req, s.ses.localSK())
	if err != nil {
		return req, err
	}

	// Write request.
	err = s.ses.writeObject(s.muxStream(), obj)
	return req, err
}

// writeIPRequestWithGeo opens an IP-info stream request to the
// destination dmsg-server. When geo is true, the request also asks
// the server to populate the response's geo fields (the lookup runs
// against the server's embedded MaxMind DB; older servers without
// the hook return empty geo and the caller falls back locally).
func (s *Stream) writeIPRequestWithGeo(rAddr Addr, geo bool) (req StreamRequest, err error) {
	// Reserve stream in porter.
	var lPort uint16
	var closeFn func()
	if lPort, closeFn, err = s.ses.porter.ReserveEphemeral(context.Background(), s); err != nil {
		return req, err
	}
	s.closeMu.Lock()
	s.close = closeFn
	s.closeMu.Unlock()

	// Prepare fields.
	if err = s.prepareFields(true, Addr{PK: s.ses.LocalPK(), Port: lPort}, rAddr); err != nil {
		return req, err
	}

	req = StreamRequest{
		Timestamp: time.Now().UnixNano(),
		SrcAddr:   s.lAddr,
		DstAddr:   s.rAddr,
		IPinfo:    true,
		GeoInfo:   geo,
	}
	obj, err := MakeSignedStreamRequest(&req, s.ses.localSK())
	if err != nil {
		return req, err
	}

	// Write request.
	err = s.ses.writeObject(s.muxStream(), obj)
	return req, err
}

func (s *Stream) readRequest() (req StreamRequest, err error) {
	var obj SignedObject
	if obj, err = s.ses.readObject(s.muxStream()); err != nil {
		return req, err
	}

	if req, err = obj.ObtainStreamRequest(); err != nil {
		return req, err
	}
	if err = req.Verify(0); err != nil {
		return req, err
	}
	if req.DstAddr.PK != s.ses.LocalPK() {
		return req, ErrReqInvalidDstPK
	}

	// Prepare fields.
	if err = s.prepareFields(false, req.DstAddr, req.SrcAddr); err != nil {
		return req, err
	}

	if err = s.ns.ProcessHandshakeMessage(req.NoiseMsg); err != nil {
		return req, err
	}
	return req, nil
}

func (s *Stream) writeResponse(reqHash cipher.SHA256) error {
	// Obtain associated local listener.
	pVal, _ := s.ses.porter.PortValue(s.lAddr.Port)
	lis, ok := pVal.(*Listener)
	if !ok {
		s.writeRefusal(reqHash, ErrReqNoListener)
		return ErrReqNoListener
	}

	// Prepare and write response.
	nsMsg, err := s.ns.MakeHandshakeMessage()
	if err != nil {
		return err
	}
	resp := StreamResponse{
		ReqHash:  reqHash,
		Accepted: true,
		NoiseMsg: nsMsg,
	}
	obj, err := MakeSignedStreamResponse(&resp, s.ses.localSK())
	if err != nil {
		return err
	}

	if err := s.ses.writeObject(s.muxStream(), obj); err != nil {
		return err
	}

	// The deadlines are set before the application can hold the stream, so its own win.
	if err := s.readIdleArm(StreamIdleTimeout); err != nil {
		return err
	}
	if err := s.muxStream().SetWriteDeadline(time.Time{}); err != nil {
		return err
	}

	s.census.Load().set(0, "queued")
	// Push stream to listener.
	return lis.introduceStream(s)
}

// writeRefusal answers a request with the dmsg error that refused it, signed
// by this client. The caller must hold a request that readRequest verified.
func (s *Stream) writeRefusal(reqHash cipher.SHA256, dErr Error) {
	resp := StreamResponse{ReqHash: reqHash, ErrCode: dErr.code}
	obj, err := MakeSignedStreamResponse(&resp, s.ses.localSK())
	if err != nil {
		return
	}
	_ = s.ses.writeObject(s.muxStream(), obj) //nolint:errcheck,gosec
}

func (s *Stream) readResponse(req StreamRequest) error {
	obj, err := s.ses.readObject(s.muxStream())
	if err != nil {
		return err
	}
	resp, err := obj.ObtainStreamResponse()
	if err != nil {
		return err
	}
	// A refusal may be signed by the session's remote, which never reached
	// the destination. An acceptance is only ever the destination's.
	if !resp.Accepted && verifySig(s.ses.RemotePK(), obj.Sig(), obj.Object()) == nil {
		return resp.verify(req, false)
	}
	if err := resp.Verify(req); err != nil {
		return err
	}
	return s.ns.ProcessHandshakeMessage(resp.NoiseMsg)
}

// readIPGeoResponse reads the StreamResponse from an IP-info stream
// request. The IP field is always populated on success; the geo
// fields are populated only when the request had GeoInfo=true and
// the server has a geo lookup hook configured. Older servers leave
// the geo fields zero — callers must be prepared to fall back to a
// local lookup.
func (s *Stream) readIPGeoResponse(req StreamRequest) (StreamResponse, error) {
	obj, err := s.ses.readObject(s.muxStream())
	if err != nil {
		return StreamResponse{}, err
	}
	resp, err := obj.ObtainStreamResponse()
	if err != nil {
		return StreamResponse{}, err
	}
	if err := resp.Verify(req); err != nil {
		return StreamResponse{}, err
	}
	return resp, nil
}

func (s *Stream) prepareFields(init bool, lAddr, rAddr Addr) error {
	ns, err := noise.New(noise.HandshakeKK, noise.Config{
		LocalPK:   s.ses.LocalPK(),
		LocalSK:   s.ses.localSK(),
		RemotePK:  rAddr.PK,
		Initiator: init,
	})
	if err != nil {
		return fmt.Errorf("failed to prepare stream noise object: %w", err)
	}

	s.lAddr = lAddr
	s.rAddr = rAddr
	s.ns = ns
	// The end-to-end client↔client Noise wraps whichever mux stream carries
	// this dmsg stream (yamux/smux/QUIC) — identical across transports, so the
	// relay never sees client↔client plaintext regardless of dmsg-over-QUIC.
	s.nsConn = noise.NewReadWriter(s.muxStream(), s.ns)
	censusTrack(s, init)
	if init {
		s.census.Load().set(rAddr.Port, "handshake")
	} else {
		s.census.Load().set(lAddr.Port, "handshake")
	}
	s.log = s.ses.log.WithField("stream", s.lAddr.String()+"->"+s.rAddr.String())
	return nil
}

// LocalAddr returns the local address of the dmsg stream.
func (s *Stream) LocalAddr() net.Addr {
	return s.lAddr
}

// RawLocalAddr returns the local address as dmsg.Addr type.
func (s *Stream) RawLocalAddr() Addr {
	return s.lAddr
}

// RemoteAddr returns the remote address of the dmsg stream.
func (s *Stream) RemoteAddr() net.Addr {
	return s.rAddr
}

// RawRemoteAddr returns the remote address as dmsg.Addr type.
func (s *Stream) RawRemoteAddr() Addr {
	return s.rAddr
}

// RemotePK returns the public key of the client at the other end.
//
// Established by the end-to-end client<->client Noise handshake, not asserted
// by the peer, so a caller may use it to authenticate one. appnet's directConn
// offers the same method, which lets a transport-agnostic consumer ask either
// carrier who it is talking to.
func (s *Stream) RemotePK() cipher.PubKey {
	return s.rAddr.PK
}

// ServerPK returns the remote PK of the dmsg.Server used to relay frames to and from the remote client.
func (s *Stream) ServerPK() cipher.PubKey {
	return s.ses.RemotePK()
}

// Carrier reports how the stream's session reaches its dmsg server, such as
// "skynet" for a session carried over a skywire transport.
func (s *Stream) Carrier() string {
	return s.ses.Carrier()
}

// StreamID returns the stream ID.
func (s *Stream) StreamID() uint32 {
	switch {
	case s.sStr != nil:
		return s.sStr.ID()
	case s.qStr != nil:
		return s.qStr.quicStreamID()
	default:
		return s.yStr.StreamID()
	}
}

// Read implements io.Reader.
// It refreshes the idle timeout on each successful read so that active
// streams are never killed, while stale streams stuck in waitRead with
// no incoming data will time out and release their ephemeral port.
//
// On a terminal read error (EOF, remote close, deadline exceeded), we
// call s.close (the porter freer) to release the ephemeral port
// immediately, without waiting for the caller to call Close(). This is
// necessary because rpc.Client.input() does not call codec.Close() when
// the remote side closes the stream — it just marks the client as
// shutdown — so the port would otherwise leak until the owning session
// dies (which may be hours or days on a long-lived visor). Auto-releasing
// on read error is safe because a dmsg stream is single-use: once Read
// fails, the stream is dead and the caller must either close it or
// discard it. Releasing the port is idempotent (sync.Once in makePortFreer),
// and we keep the underlying yamux stream intact for the caller's Close()
// to handle.
func (s *Stream) Read(b []byte) (int, error) {
	n, err := s.nsConn.Read(b)
	if n > 0 && s.traffic != nil {
		s.traffic.in.Add(uint64(n))
	}
	if n > 0 {
		// Reset the read deadline on successful read to keep the stream alive.
		s.readIdleArm(StreamIdleTimeout) //nolint:errcheck,gosec
		// These bytes reached us through the session's dmsg server, which is
		// the one fact its liveness ping goes looking for. Recording it here
		// is what stops the ping reaper closing a session that is carrying a
		// call. See SessionCommon.ReadSince.
		if s.ses != nil {
			s.ses.markRead()
		}
	}
	if err != nil && s != nil {
		// Terminal read error — release the porter reservation so we don't
		// rely on an explicit Close() from the caller's code path.
		s.closeMu.Lock()
		closeFn := s.close
		s.closeMu.Unlock()
		if closeFn != nil {
			closeFn()
		}
	}
	return n, err
}

// Write implements io.Writer.
// Like Read, a terminal write error means the stream is dead, so we
// release the porter reservation immediately to prevent a leak when
// the caller doesn't follow up with Close().
func (s *Stream) Write(b []byte) (int, error) {
	n, err := s.nsConn.Write(b)
	if n > 0 && s.traffic != nil {
		s.traffic.out.Add(uint64(n))
	}
	if n > 0 {
		s.readIdleExtend()
	}
	if err != nil && s != nil {
		s.closeMu.Lock()
		closeFn := s.close
		s.closeMu.Unlock()
		if closeFn != nil {
			closeFn()
		}
	}
	return n, err
}

// readIdleArm ends a pending read after limit, unless data moves before that or
// the application sets a deadline of its own.
func (s *Stream) readIdleArm(limit time.Duration) error {
	s.readIdleMx.Lock()
	defer s.readIdleMx.Unlock()
	s.readIdleUntil = time.Now().Add(limit)
	return s.muxStream().SetReadDeadline(s.readIdleUntil)
}

// readIdleExtend moves the idle limit on after a write. A long upload gets no
// data back, and its pending read must not end while it runs.
func (s *Stream) readIdleExtend() {
	s.readIdleMx.Lock()
	defer s.readIdleMx.Unlock()
	if s.readIdleUntil.IsZero() || time.Until(s.readIdleUntil) > StreamIdleTimeout*3/4 {
		return
	}
	s.readIdleUntil = time.Now().Add(StreamIdleTimeout)
	s.muxStream().SetReadDeadline(s.readIdleUntil) //nolint:errcheck,gosec
}

// SetDeadline implements net.Conn
func (s *Stream) SetDeadline(t time.Time) error {
	s.readIdleMx.Lock()
	defer s.readIdleMx.Unlock()
	s.readIdleUntil = time.Time{}
	return s.muxStream().SetDeadline(t)
}

// SetReadDeadline implements net.Conn
func (s *Stream) SetReadDeadline(t time.Time) error {
	s.readIdleMx.Lock()
	defer s.readIdleMx.Unlock()
	s.readIdleUntil = time.Time{}
	return s.muxStream().SetReadDeadline(t)
}

// SetWriteDeadline implements net.Conn
func (s *Stream) SetWriteDeadline(t time.Time) error {
	return s.muxStream().SetWriteDeadline(t)
}
