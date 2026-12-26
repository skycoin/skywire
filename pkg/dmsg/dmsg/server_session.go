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
				// One line per stream, at its close, carrying the outcome and how
				// long it lived. It used to be two ("Initiating stream." on open,
				// "Stopped stream." on close), which at 8.8k streams a minute on a
				// production server is 17.6k lines that say the same thing twice.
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
				// One line per stream, at its close, carrying the outcome and how
				// long it lived. It used to be two ("Initiating stream." on open,
				// "Stopped stream." on close), which at 8.8k streams a minute on a
				// production server is 17.6k lines that say the same thing twice.
				log.WithError(err).WithField("took", time.Since(started)).
					Debug("Stream closed.")
			}(qStr)
		}
	} else {
		for {
			yStr, err := ss.sm.yamux.AcceptStream()
			if err != nil {
				// yamux.AcceptStream has no transient errors — any error is the
				// session's terminal shutdown error. For a QUIC-backed carrier
				// (WebTransport) that is the underlying quic-go "Application error
				// 0x0 (remote): session closed", NOT yamux.ErrSessionShutdown, and
				// it can arrive before yamux.IsClosed() flips — so the old narrow
				// check spun this loop forever ("Failed to accept yamux stream,
				// continuing"). Stop the session on any accept error.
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
				// One line per stream, at its close, carrying the outcome and how
				// long it lived. It used to be two ("Initiating stream." on open,
				// "Stopped stream." on close), which at 8.8k streams a minute on a
				// production server is 17.6k lines that say the same thing twice.
				log.WithError(err).WithField("took", time.Since(started)).
					Debug("Stream closed.")
			}(yStr)
		}
	}
}

// closeRefused closes a stream whose request serveStream did not serve. A
// relayed request gets no answer (see writeRefusal), so its only signal is
// EOF. Without the close the dialer sat out the full HandshakeTimeout on a
// stream nobody would ever write to. Closing after a served bridge is a no-op:
// CopyReadWriteCloser has already closed both sides.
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
	// Set a deadline for the initial stream request read so a slow or
	// malicious client cannot hold a goroutine and semaphore slot indefinitely.
	// Asserted on SetReadDeadline (not net.Conn) so QUIC streams — which have
	// the method but aren't full net.Conns — are covered too.
	if conn, ok := yStr.(interface{ SetReadDeadline(time.Time) error }); ok {
		if err := conn.SetReadDeadline(time.Now().Add(HandshakeTimeout)); err != nil {
			return fmt.Errorf("set read deadline: %w", err)
		}
	}

	// Check for ping marker: a 2-byte zero-length prefix [0x00, 0x00].
	// This cannot occur in normal traffic since valid objects always have length > 0.
	// Read the first 2 bytes to check before passing to readRequest.
	header := make([]byte, 2)
	if _, err := io.ReadFull(yStr, header); err != nil {
		return err
	}
	if header[0] == 0 && header[1] == 0 {
		// Ping: echo back the marker and close the stream to flush the write.
		// Without the explicit close, smux may buffer the response and the
		// client's read times out waiting for data that never arrives.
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

	// Inbound peer announcement: when this server opts in, a dialing
	// server's first stream may carry a signed PeerAnnounce that promotes
	// this session to a forwardable peer — the reverse-path enabler for a
	// non-public server. Gob is lenient, so an ordinary StreamRequest also
	// decodes as an announce (SrcPK null); only an object that Verifies
	// against the session's noise-authenticated PK is treated as one,
	// everything else falls through to the StreamRequest path.
	//
	// This runs whether or not the session is already marked peer. With
	// mutual configs both sides dial and both pre-mark the other as a peer;
	// before, an announce on an already-peer session was skipped here, fell
	// through to the StreamRequest parser, failed and closed the session.
	// The dialer saw EOF, logged "Peer session closed, will reconnect" and
	// redialed at once, so every mutually configured server pair flapped
	// several times a second (thousands of noise handshakes a minute
	// fleet-wide, 2026-09-10). The announce is idempotent: (re)register, ack.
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
	// Timestamp validation: we pass 0 because concurrent streams from
	// the same client can have timestamps that arrive out of order at
	// the server. Strict monotonic enforcement would reject valid
	// concurrent requests. The noise encryption layer already prevents
	// replay at the session level via nonce tracking.
	relayed := req.SrcAddr.PK != ss.rPK
	// Only the session's own dialer can check a refusal signed by this entity,
	// and only if it asked. Anyone else reads EOF, as a relaying peer must.
	// A stream the destination answered gets nothing more from this entity.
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
	// A request whose source is not this session's remote key is RELAYED: a
	// peer server has always carried its clients' requests this way, and a
	// visor may now forward a request on another key's behalf over its own
	// client session (#4484 stage 3). The signature verified above binds the
	// envelope to the claimed source key, so the relaying session cannot
	// impersonate anyone; what it spends is this server's relay capacity,
	// charged in bridgeStream.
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
		// Optional geo enrichment: when the client asked for geo and
		// the server has a lookup function configured, fill the geo
		// fields from the embedded MaxMind DB (wired by
		// cmd/dmsg/dmsg-server). Lookup failures (private IP,
		// unmappable IP, DB error) leave the fields zero — the
		// client falls back to a local lookup in that case.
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
		// Destination not connected locally. If this request came from a
		// client (not a peer), try forwarding through peer servers (1-hop).
		// If this request already came from a peer, do NOT forward further.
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

// bridge forwards a request to a destination session and bridges the two
// streams. It reports whether the destination answered, by accepting or with a
// signed refusal. Until then yStr is untouched and the caller may try another
// session. After it, yStr carries that answer and is spent.
func (ss *ServerSession) bridge(log logging.FieldLogger, yStr io.ReadWriteCloser, dst ServerSession, req StreamRequest) (forwarded bool, err error) {
	// A bridge where either side is a peer session, or whose request arrived
	// over a client session on another key's behalf, is a *relayed* stream —
	// this server carrying traffic for someone that is not its own client.
	// Bound the concurrent count so an always-open relay can't be amplified. A
	// plain local client↔client bridge is normal operation and is never gated.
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
		// Original client disconnected (or stream broke) while we were
		// forwarding. Close the peer-side yamux stream we just opened
		// so its window buffers are released. Prior code omitted this
		// close, leaking ~600KB of yamux state per failed forward and
		// accumulating to ~340MB (85% of heap) on production dmsg
		// servers over hours — the "dmsg-server-1 is using 1 GB of
		// RAM" incident.
		_ = yStr2.Close() //nolint:errcheck
		ss.m.RecordStream(metrics.DeltaFailed)
		return true, err
	}
	if logging.TraceEnabled() {
		logging.Trace(log, "Forwarded stream response.")
	}

	// Set an idle timeout on both sides of the bridge. If no data flows
	// in either direction for this duration, both streams are closed.
	// Without this, half-dead connections (client disconnected without
	// sending FIN) cause goroutines to leak indefinitely — observed as
	// 55K+ stuck goroutines in production dmsg servers.
	const streamIdleTimeout = 5 * time.Minute

	// Wrap both streams with idle-timeout deadlines. Ownership of the
	// underlying yamux streams passes to CopyReadWriteCloser, which
	// closes both sides when either direction errors out.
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

// forwardViaPeer tries to forward a stream request through peer server sessions.
// This is only called for client-originated requests (not peer-originated, enforcing 1-hop max).
// Like bridge, it reports whether the destination answered yStr.
func (ss *ServerSession) forwardViaPeer(log logging.FieldLogger, yStr io.ReadWriteCloser, req StreamRequest) (bool, error) {
	dst := req.DstAddr.PK
	// Every peer said "not here" moments ago: answer at once. An offline
	// hypervisor or signaling peer is redialed by every visor that names it,
	// and each such request otherwise costs one stream per peer.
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

// isPeerMiss reports whether a peer's failure to forward means the
// destination is not on that peer. A peer without the destination closes the
// stream without a response, so the forwarder reads EOF. A signed refusal
// (the destination answered), a timeout or a local capacity refusal is not a
// miss and never feeds the peer-miss cache.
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
	// On any error after the stream was opened, the deferred close
	// reclaims the yamux stream. Named-return plus "return without
	// arguments" so mStr stays set on error paths — the previous code
	// returned `nil, nil, err` on write/read failure, which made the
	// `mStr != nil` guard skip the close and leaked every such stream
	// (main contributor to the ~340MB of accumulated newStream
	// allocations in the dmsg-server heap).
	defer func() {
		if err != nil && mStr != nil {
			// Close FIRST, then log. The close used to be the log call's
			// argument, so anything that skipped or removed the log line would
			// silently stop reclaiming the stream.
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
		// Destination is a dmsg-over-QUIC session (#2607): open a native QUIC
		// stream to forward over. Previously this fell into the yamux branch and
		// dereferenced a nil *yamux.Session, panicking serveStream — server-side
		// forwarding to a QUIC destination was never exercised (no QUIC roundtrip
		// test). The quicStream satisfies io.ReadWriteCloser.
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
	// Set a deadline for the forwarding handshake. If the destination visor
	// accepts the stream but never responds, readObject blocks forever,
	// leaking goroutines. Observed as 2K+ stuck goroutines per DMSG server.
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
	// The response comes over the destination's own session, which its handshake
	// authenticated, so only a response relayed by a peer needs the signature
	// check here. The initiator checks it again either way.
	if err = resp.verifyOrigin(req, ss.rPK != req.DstAddr.PK); err != nil {
		return mStr, nil, err
	}
	// Only a refusal returns a response beside its error, for bridge to pass on.
	if err = resp.refusal(); err != nil {
		return mStr, respObj, err
	}
	return mStr, respObj, nil
}
