// Package dmsg pkg/dmsg/dmsg/server_session.go c1-net-dmsg
package dmsg

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync/atomic"
	"time"

	"github.com/0magnet/yamux"
	"github.com/xtaci/smux"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg/metrics"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
)

const (
	// maxConcurrentStreams limits how many streams can be served concurrently
	// per session to prevent a single session from exhausting server resources.
	maxConcurrentStreams = 2048

	// streamErrorBackoff is the delay after a non-fatal stream accept error
	// to prevent CPU spin on persistent errors.
	streamErrorBackoff = 50 * time.Millisecond
)

// ServerSession represents a session from the perspective of a dmsg server.
type ServerSession struct {
	*SessionCommon
	m metrics.Metrics
}

func makeServerSession(m metrics.Metrics, entity *EntityCommon, conn net.Conn) (ServerSession, error) {
	var sSes ServerSession
	sSes.SessionCommon = new(SessionCommon)
	if err := sSes.SessionCommon.initServer(entity, conn); err != nil {
		m.RecordSession(metrics.DeltaFailed) // record failed connection
		return sSes, err
	}
	sSes.m = m
	return sSes, nil
}

// makeServerSessionQUIC (the QUIC server-session constructor) lives in
// quic_native.go (//go:build !tinygo).

// Close implements io.Closer
func (ss *ServerSession) Close() error {
	if ss == nil {
		return nil
	}
	return ss.SessionCommon.Close()
}

// Serve serves the session.
func (ss *ServerSession) Serve() {
	ss.m.RecordSession(metrics.DeltaConnect)          // record successful connection
	defer ss.m.RecordSession(metrics.DeltaDisconnect) // record disconnection

	// Semaphore to limit concurrent streams per session.
	sem := make(chan struct{}, maxConcurrentStreams)

	if ss.sm.smux != nil {
		for {
			sStr, err := ss.sm.smux.AcceptStream()
			if err != nil {
				if err == io.EOF || err == smux.ErrInvalidProtocol || ss.sm.smux.IsClosed() {
					ss.log.WithError(err).Debug("Stopping session...")
					return
				}
				ss.log.WithError(err).Warn("Failed to accept smux stream, continuing...")
				time.Sleep(streamErrorBackoff)
				continue
			}

			log := ss.log.WithField("smux_id", sStr.ID())

			// Acquire semaphore slot; if full, reject the stream.
			select {
			case sem <- struct{}{}:
			default:
				log.Warn("Max concurrent streams reached, rejecting stream.")
				sStr.Close() //nolint:errcheck,gosec
				continue
			}

			started := time.Now()
			go func(sStr *smux.Stream) {
				defer func() { <-sem }()
				defer func() {
					if r := recover(); r != nil {
						log.WithField("panic", r).Error("Recovered from panic in serveStream")
					}
				}()
				err := ss.serveStream(log, sStr, ss.sm.addr)
				ss.closeRefused(sStr, err)
				// One log line per stream at close, to keep busy servers' logs small.
				log.WithError(err).WithField("took", time.Since(started)).
					Debug("Stream closed.")
			}(sStr)
		}
	} else if ss.sm.quic != nil {
		for {
			qStr, err := ss.sm.quic.AcceptStream(context.Background())
			if err != nil {
				ss.log.WithError(err).Debug("Stopping session...")
				return
			}
			log := ss.log.WithField("quic_id", qStr.quicStreamID())

			select {
			case sem <- struct{}{}:
			default:
				log.Warn("Max concurrent streams reached, rejecting stream.")
				qStr.Close() //nolint:errcheck,gosec
				continue
			}

			started := time.Now()
			go func(qStr quicStream) {
				defer func() { <-sem }()
				defer func() {
					if r := recover(); r != nil {
						log.WithField("panic", r).Error("Recovered from panic in serveStream")
					}
				}()
				err := ss.serveStream(log, qStr, ss.sm.addr)
				ss.closeRefused(qStr, err)
				// One log line per stream at close, to keep busy servers' logs small.
				log.WithError(err).WithField("took", time.Since(started)).
					Debug("Stream closed.")
			}(qStr)
		}
	} else {
		for {
			yStr, err := ss.sm.yamux.AcceptStream()
			if err != nil {
				// Accept has no transient errors, and QUIC errors can precede IsClosed(), so stop on any
				// error.
				ss.log.WithError(err).Debug("Stopping session...")
				return
			}

			log := ss.log.WithField("yamux_id", yStr.StreamID())

			// Acquire semaphore slot; if full, reject the stream.
			select {
			case sem <- struct{}{}:
			default:
				log.Warn("Max concurrent streams reached, rejecting stream.")
				yStr.Close() //nolint:errcheck,gosec
				continue
			}

			started := time.Now()
			go func(yStr *yamux.Stream) {
				defer func() { <-sem }()
				defer func() {
					if r := recover(); r != nil {
						log.WithField("panic", r).Error("Recovered from panic in serveStream")
					}
				}()
				err := ss.serveStream(log, yStr, ss.sm.addr)
				ss.closeRefused(yStr, err)
				// One log line per stream at close, to keep busy servers' logs small.
				log.WithError(err).WithField("took", time.Since(started)).
					Debug("Stream closed.")
			}(yStr)
		}
	}
}

// closeRefused closes an unserved stream, since a relayed request gets no reply and would
// wait out HandshakeTimeout. It is a no-op after a bridge.
func (ss *ServerSession) closeRefused(str io.Closer, err error) {
	if err == nil {
		return
	}
	_ = str.Close() //nolint:errcheck,gosec
}

// writeRefusal answers the session's own request with the dmsg error that
// refused it, signed by this entity. Errors without a dmsg code send nothing.
func (ss *ServerSession) writeRefusal(w io.Writer, reqHash cipher.SHA256, err error) {
	var dErr Error
	if !errors.As(err, &dErr) {
		return
	}
	resp := StreamResponse{ReqHash: reqHash, ErrCode: dErr.code}
	obj, mErr := MakeSignedStreamResponse(&resp, ss.entity.LocalSK())
	if mErr != nil {
		return
	}
	_ = ss.writeObject(w, obj) //nolint:errcheck,gosec
}

// struct

func (ss *ServerSession) serveStream(log logging.FieldLogger, yStr io.ReadWriteCloser, addr net.Addr) (err error) {
	// Deadline on the first request read, so a slow client cannot hold a slot. Asserted on the
	// method so QUIC streams are covered.
	if conn, ok := yStr.(interface{ SetReadDeadline(time.Time) error }); ok {
		if err := conn.SetReadDeadline(time.Now().Add(HandshakeTimeout)); err != nil {
			return fmt.Errorf("set read deadline: %w", err)
		}
	}

	// A 2-byte zero-length prefix is a ping, as real objects are never empty.
	header := make([]byte, 2)
	if _, err := io.ReadFull(yStr, header); err != nil {
		return err
	}
	if header[0] == 0 && header[1] == 0 {
		// Echo and close, since smux may buffer the reply until then.
		_, err := yStr.Write(pingMarker)
		closeErr := yStr.Close()
		if err != nil {
			return err
		}
		return closeErr
	}

	// Not a ping — the 2 bytes are the length prefix of a normal object.
	// Pass them through via a prefixed reader.
	prefixedReader := io.MultiReader(bytes.NewReader(header), yStr)

	obj, err := ss.readObject(prefixedReader)
	if err != nil {
		ss.m.RecordStream(metrics.DeltaFailed) // record failed stream
		return err
	}

	// Accept a signed PeerAnnounce that verifies against the session PK, even on a session
	// already marked peer, or mutual peers flap.
	if ss.entity.acceptPeerAnnouncements {
		if ann, aErr := obj.ObtainPeerAnnounce(); aErr == nil && ann.Verify(ss.rPK) == nil {
			ss.settleFiling(notFiled)
			accepted := ss.peer.Load() || ss.entity.peerAnnounceAllowed(ss.rPK)
			if accepted {
				ss.entity.promoteToPeer(ss.rPK, ss.SessionCommon)
			}
			resp := StreamResponse{ReqHash: obj.Hash(), Accepted: accepted}
			ackObj, mErr := MakeSignedStreamResponse(&resp, ss.entity.LocalSK())
			if mErr != nil {
				return mErr
			}
			return ss.writeObject(yStr, ackObj)
		}
	}

	req, err := obj.ObtainStreamRequest()
	if err != nil {
		ss.m.RecordStream(metrics.DeltaFailed) // record failed stream
		return err
	}
	// Pass 0 for the timestamp, since concurrent streams arrive out of order. Noise nonces
	// already stop replay.
	relayed := req.SrcAddr.PK != ss.rPK
	// Only the session's own dialer that asked can check our signed refusal. Others read EOF.
	var answered bool
	if !relayed && req.AcceptsServerRefusal {
		defer func() {
			if !answered {
				ss.writeRefusal(yStr, req.raw.Hash(), err)
			}
		}()
	}
	// A request from this session's own key needs no signature check here: the
	// session handshake authenticated it, and the destination checks it again.
	verifyReq := req.verifyFields
	if relayed {
		verifyReq = req.Verify
	}
	if err := verifyReq(0); err != nil {
		ss.m.RecordStream(metrics.DeltaFailed) // record failed stream
		return err
	}
	// A source differing from the session key is relayed (#4484 stage 3). The signature stops
	// impersonation, and bridgeStream charges relay capacity.
	if relayed {
		ss.settleFiling(filedAsBefore)
	} else {
		ss.settleFiling(filedClient)
	}
	if relayed && !ss.peer.Load() && !ss.entity.acceptRelayedRequests {
		ss.m.RecordStream(metrics.DeltaFailed) // record failed stream
		return ErrReqInvalidSrcPK
	}
	// The address an IP request reports is the session's, which for a relayed
	// request is the relay's, not the source's. Refuse rather than mislead.
	if relayed && req.IPinfo {
		ss.m.RecordStream(metrics.DeltaFailed) // record failed stream
		return ErrReqInvalidSrcPK
	}

	// Only the trace/debug lines below read these, and WithField allocates
	// an Entry and copies the field map even when the level is off.
	if logging.DebugEnabled() {
		log = log.
			WithField("src_addr", req.SrcAddr).
			WithField("dst_addr", req.DstAddr)
	}

	if logging.TraceEnabled() {
		logging.Trace(log, "Read stream request from initiating side.")
	}
	if req.IPinfo && req.DstAddr.PK == ss.entity.LocalPK() {
		if logging.TraceEnabled() {
			logging.Trace(log, "Received IP stream request.")
		}

		ip, err := addrToIP(addr)
		if err != nil {
			ss.m.RecordStream(metrics.DeltaFailed) // record failed stream
			return err
		}

		resp := StreamResponse{
			ReqHash:   req.raw.Hash(),
			Accepted:  true,
			IP:        ip,
			Timestamp: time.Now().UnixNano(),
		}
		// Fill geo fields if asked and a lookup is set. A failure leaves them zero and the client
		// looks up locally.
		if req.GeoInfo && ss.entity.geoLookup != nil {
			country, region, lat, lon := ss.entity.geoLookup(ip)
			resp.GeoCountry = country
			resp.GeoRegion = region
			resp.GeoLat = lat
			resp.GeoLon = lon
		}
		obj, err := MakeSignedStreamResponse(&resp, ss.entity.LocalSK())
		if err != nil {
			ss.m.RecordStream(metrics.DeltaFailed) // record failed stream
			return err
		}

		if err := ss.writeObject(yStr, obj); err != nil {
			ss.m.RecordStream(metrics.DeltaFailed) // record failed stream
			return err
		}
		if logging.TraceEnabled() {
			logging.Trace(log, "Wrote IP stream response.")
		}
		return nil
	}

	// Obtain next session (local client).
	ss2, ok := ss.entity.serverSession(req.DstAddr.PK)
	if !ok {
		// Not local. Forward to peers only for client requests, never for peer ones (1-hop max).
		if ss.peer.Load() {
			ss.m.RecordStream(metrics.DeltaFailed)
			return ErrReqNoNextSession
		}
		answered, err = ss.forwardViaPeer(log, yStr, req)
		return err
	}
	if logging.TraceEnabled() {
		logging.Trace(log, "Obtained next session.")
	}

	answered, err = ss.bridge(log, yStr, ss2, req)
	return err
}

// bridge forwards the request to dst and reports whether it answered. If false, yStr is
// untouched and another session may be tried.
func (ss *ServerSession) bridge(log logging.FieldLogger, yStr io.ReadWriteCloser, dst ServerSession, req StreamRequest) (forwarded bool, err error) {
	// Bound relayed streams (peer or foreign source) so an open relay is not an amplifier.
	// Local client bridges are not gated.
	if !ss.relayLocal && (ss.peer.Load() || dst.peer.Load() || ss.relayInbound || req.SrcAddr.PK != ss.rPK) {
		if !ss.entity.tryAcquireRelaySlot(ss.rPK) {
			ss.m.RecordStream(metrics.DeltaFailed)
			ss.entity.relayRefused.Add(1)
			return false, ErrRelayCapacityReached
		}
		defer ss.entity.releaseRelaySlot(ss.rPK)
	}

	yStr2, resp, err := dst.forwardRequest(req)
	if err != nil {
		ss.m.RecordStream(metrics.DeltaFailed)
		if resp == nil {
			return false, err
		}
		// The destination refused. Its signed answer goes back unchanged, for
		// the dialer and any relaying peer on the way to check.
		_ = ss.writeObject(yStr, resp) //nolint:errcheck,gosec
		return true, err
	}
	if logging.TraceEnabled() {
		logging.Trace(log, "Forwarded stream request.")
	}
	if ss.relayInbound && ss.entity.forwardedFunc != nil {
		// The peer accepted: remember it for the next request to this dst.
		ss.entity.forwardedFunc(req.DstAddr.PK, dst.RemotePK())
	}

	if err := ss.writeObject(yStr, resp); err != nil {
		// The client is gone, so close the peer stream or its yamux buffers leak.
		_ = yStr2.Close() //nolint:errcheck
		ss.m.RecordStream(metrics.DeltaFailed)
		return true, err
	}
	if logging.TraceEnabled() {
		logging.Trace(log, "Forwarded stream response.")
	}

	// Idle timeout on both sides, or half-dead connections leak goroutines.
	const streamIdleTimeout = 5 * time.Minute

	// CopyReadWriteCloser owns both streams and closes them when either side errors.
	lastMoved := new(atomic.Int64)
	yStr = &idleTimeoutConn{rwc: yStr, timeout: streamIdleTimeout, lastMoved: lastMoved, read: &ss.entity.relay.up}
	yStr2 = &idleTimeoutConn{rwc: yStr2, timeout: streamIdleTimeout, lastMoved: lastMoved, read: &ss.entity.relay.down}
	ss.entity.relay.streams.Add(1)
	ss.entity.relay.active.Add(1)
	defer ss.entity.relay.active.Add(-1)

	if logging.TraceEnabled() {
		logging.Trace(log, "Serving stream.")
	}
	ss.m.RecordStream(metrics.DeltaConnect)
	defer ss.m.RecordStream(metrics.DeltaDisconnect)
	return true, netutil.CopyReadWriteCloser(yStr, yStr2)
}

// idleTimeoutConn is one end of a bridge that ends once no data moved in either
// direction for timeout.
type idleTimeoutConn struct {
	rwc     io.ReadWriteCloser
	timeout time.Duration
	// lastMoved is shared by both ends: the time, in Unix nanoseconds, of the
	// last data in either direction.
	lastMoved   *atomic.Int64
	interrupted atomic.Bool // CopyReadWriteCloser wants pending calls to end
	// read, when set, counts the bytes read from rwc.
	read *atomic.Uint64
}

func (c *idleTimeoutConn) Read(p []byte) (int, error) {
	deadline := time.Now().Add(c.timeout)
	for {
		// Asserted on the method, not net.Conn: a QUIC stream has it without
		// being a net.Conn, and must not keep the 5 s handshake deadline.
		if conn, ok := c.rwc.(interface{ SetReadDeadline(time.Time) error }); ok {
			conn.SetReadDeadline(deadline) //nolint:errcheck,gosec
		}
		if c.interrupted.Load() {
			return 0, os.ErrDeadlineExceeded
		}
		n, err := c.rwc.Read(p)
		if n > 0 {
			c.lastMoved.Store(time.Now().UnixNano())
			if c.read != nil {
				c.read.Add(uint64(n))
			}
			return n, err
		}
		// A long transfer one way leaves the other way silent, which is not idle.
		var timeout net.Error
		if !errors.As(err, &timeout) || !timeout.Timeout() {
			return n, err
		}
		deadline = time.Unix(0, c.lastMoved.Load()).Add(c.timeout)
		if !deadline.After(time.Now()) {
			return n, err
		}
	}
}

func (c *idleTimeoutConn) Write(p []byte) (int, error) {
	if conn, ok := c.rwc.(interface{ SetWriteDeadline(time.Time) error }); ok {
		conn.SetWriteDeadline(time.Now().Add(c.timeout)) //nolint:errcheck,gosec
	}
	n, err := c.rwc.Write(p)
	if n > 0 {
		c.lastMoved.Store(time.Now().UnixNano())
	}
	return n, err
}

func (c *idleTimeoutConn) Close() error {
	return c.rwc.Close()
}

// SetReadDeadline forwards to the underlying connection if supported.
// Used by CopyReadWriteCloser to force-interrupt blocked Reads.
func (c *idleTimeoutConn) SetReadDeadline(t time.Time) error {
	if !t.After(time.Now()) {
		c.interrupted.Store(true)
	}
	if conn, ok := c.rwc.(interface{ SetReadDeadline(time.Time) error }); ok {
		return conn.SetReadDeadline(t)
	}
	return nil
}

// SetWriteDeadline forwards to the underlying connection if supported.
func (c *idleTimeoutConn) SetWriteDeadline(t time.Time) error {
	if conn, ok := c.rwc.(interface{ SetWriteDeadline(time.Time) error }); ok {
		return conn.SetWriteDeadline(t)
	}
	return nil
}

// forwardViaPeer tries peer sessions for client-originated requests only (1-hop max). It
// reports whether the destination answered.
func (ss *ServerSession) forwardViaPeer(log logging.FieldLogger, yStr io.ReadWriteCloser, req StreamRequest) (bool, error) {
	dst := req.DstAddr.PK
	// If every peer recently lacked dst, answer at once rather than open a stream per peer.
	if ss.entity.peerMissed(dst) {
		ss.m.RecordStream(metrics.DeltaFailed)
		return false, ErrReqNoNextSession
	}
	peers := ss.entity.forwardSessions(dst)
	if len(peers) == 0 {
		ss.m.RecordStream(metrics.DeltaFailed)
		return false, ErrReqNoNextSession
	}

	tried, missed := 0, 0
	for _, peer := range peers {
		// Don't forward back to the session the request came from.
		if peer.RemotePK() == ss.rPK {
			continue
		}

		log := log.WithField("peer", peer.RemotePK())
		if logging.TraceEnabled() {
			logging.Trace(log, "Trying peer server for forwarding.")
		}

		forwarded, err := ss.bridge(log, yStr, peer, req)
		if forwarded {
			// The peer reached the destination. Whatever ended the bridge, yStr
			// is spent, so there is no next peer to try.
			ss.entity.clearPeerMiss(dst)
			return true, err
		}
		tried++
		if isPeerMiss(err) {
			missed++
		}
		log.WithError(err).Debug("Peer forward failed, trying next.")
		if ss.relayInbound && ss.entity.forwardFailedFunc != nil {
			ss.entity.forwardFailedFunc(dst, peer.RemotePK())
		}
	}
	if tried > 0 && missed == tried {
		ss.entity.notePeerMiss(dst)
	}

	ss.m.RecordStream(metrics.DeltaFailed)
	return false, ErrReqNoNextSession
}

// isPeerMiss reports whether the error (EOF) means the peer lacks the destination. Refusals,
// timeouts and capacity errors are not misses.
func isPeerMiss(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

func addrToIP(addr net.Addr) (net.IP, error) {
	switch a := addr.(type) {
	case *net.TCPAddr:
		return a.IP, nil
	case *net.UDPAddr:
		return a.IP, nil
	default:
		return nil, fmt.Errorf("unsupported address type %T", addr)
	}
}

func (ss *ServerSession) forwardRequest(req StreamRequest) (mStr io.ReadWriteCloser, respObj SignedObject, err error) {
	// Keep mStr set on error paths (named return, bare return), or the deferred close is skipped
	// and streams leak.
	defer func() {
		if err != nil && mStr != nil {
			// Close before logging, so removing the log line cannot stop reclaiming the stream.
			cerr := mStr.Close()
			if logging.TraceEnabled() {
				logging.Trace(ss.log.WithError(cerr),
					"After forwardRequest failed, the yamux stream is closed.")
			}
		}
	}()
	switch {
	case ss.sm.smux != nil:
		if mStr, err = ss.sm.smux.OpenStream(); err != nil {
			return nil, nil, err
		}
	case ss.sm.quic != nil:
		// For a QUIC destination (#2607) open a QUIC stream, or the yamux path dereferences nil.
		var qStr quicStream
		ctx, cancel := context.WithTimeout(context.Background(), quicStreamOpenTimeout)
		qStr, err = ss.sm.quic.OpenStreamSync(ctx)
		cancel()
		if err != nil {
			return nil, nil, err
		}
		mStr = qStr
	default:
		if mStr, err = ss.sm.yamux.OpenStream(); err != nil {
			return nil, nil, err
		}
	}
	// Deadline the forwarding handshake, or a silent destination leaks goroutines.
	conn, ok := mStr.(interface{ SetDeadline(time.Time) error }) // a QUIC stream is no net.Conn
	if ok {
		conn.SetDeadline(time.Now().Add(HandshakeTimeout)) //nolint:errcheck,gosec
	}
	if err = ss.writeObject(mStr, req.raw); err != nil {
		return mStr, nil, err
	}
	if respObj, err = ss.readObject(mStr); err != nil {
		return mStr, nil, err
	}
	// Clear deadline before returning the stream for long-lived bridging.
	if ok {
		conn.SetDeadline(time.Time{}) //nolint:errcheck,gosec
	}
	var resp StreamResponse
	if resp, err = respObj.ObtainStreamResponse(); err != nil {
		return mStr, nil, err
	}
	// The destination's handshake already authenticated its session, so check the signature
	// only for peer-relayed responses.
	if err = resp.verifyOrigin(req, ss.rPK != req.DstAddr.PK); err != nil {
		return mStr, nil, err
	}
	// Only a refusal returns a response beside its error, for bridge to pass on.
	if err = resp.refusal(); err != nil {
		return mStr, respObj, err
	}
	return mStr, respObj, nil
}
