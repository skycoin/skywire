// Package dmsg pkg/dmsg/dmsg/client_session.go c1-net-dmsg
package dmsg

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/netutil"
)

// ClientSession represents a session from the perspective of a dmsg client.
type ClientSession struct {
	*SessionCommon
	porter *netutil.Porter
}

func makeClientSession(entity *EntityCommon, porter *netutil.Porter, conn net.Conn, rPK cipher.PubKey) (ClientSession, error) {
	var cSes ClientSession
	cSes.SessionCommon = new(SessionCommon)
	if err := cSes.SessionCommon.initClient(entity, conn, rPK); err != nil {
		return cSes, err
	}
	cSes.porter = porter
	return cSes, nil
}

// makeClientSessionQUIC (the QUIC client-session constructor) lives in
// quic_native.go (//go:build !tinygo).

// Close closes the session and reaps its streams' porter entries, or ports leak. Streams
// match by SessionCommon pointer, as copies wrap one.
func (cs *ClientSession) Close() error {
	if cs != nil && cs.porter != nil && cs.SessionCommon != nil {
		var toFree []*Stream
		cs.porter.RangePortValues(func(_ uint16, v any) bool {
			if s, ok := v.(*Stream); ok && s != nil && s.ses != nil &&
				s.ses.SessionCommon == cs.SessionCommon {
				toFree = append(toFree, s)
			}
			return true
		})
		for _, s := range toFree {
			s.closeMu.Lock()
			closeFn := s.close
			s.closeMu.Unlock()
			if closeFn != nil {
				closeFn()
			}
		}
	}
	return cs.SessionCommon.Close()
}

// DialStream dials dst through this session's server. Canceling ctx avoids leaking ephemeral
// ports when the caller gives up.
func (cs *ClientSession) DialStream(ctx context.Context, dst Addr) (dStr *Stream, err error) {
	log := cs.log.
		WithField("func", "ClientSession.DialStream").
		WithField("dst_addr", dst)

	if dStr, err = newInitiatingStream(cs); err != nil {
		return nil, err
	}

	// The watcher must use stream, not dStr, since returns rewrite dStr without mu and race.
	stream := dStr

	// Close stream on failure — this frees the reserved ephemeral port.
	// It closes `stream`, because `return nil, err` has set dStr to nil by now.
	defer func() {
		if err != nil {
			log.WithError(err).
				WithField("close_error", stream.Close()).
				WithField("ports_reserved", cs.porter.Count()).
				Debug("Stream closed on failure.")
		}
	}()

	// mu makes the watcher and defer decide once. Never pass a ctx shorter than HandshakeTimeout,
	// as a late close leaves a dead stream in the peer's accept queue.
	var (
		mu              sync.Mutex
		finished        bool
		closedByWatcher bool
	)
	ctxDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			mu.Lock()
			if !finished {
				closedByWatcher = true
				stream.Close() //nolint:errcheck,gosec // stable ref; see `stream :=` above (do NOT use dStr here — it races with `return nil, ...`)
			}
			mu.Unlock()
		case <-ctxDone:
		}
	}()
	defer func() {
		mu.Lock()
		finished = true
		wasClosed := closedByWatcher
		mu.Unlock()
		close(ctxDone)
		// If the watcher closed the stream but the handshake succeeded, report cancellation.
		if wasClosed && err == nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				err = ctxErr
			} else {
				err = context.Canceled
			}
			dStr = nil
		}
	}()

	// Check context before starting.
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	// Prepare deadline.
	if err = dStr.SetDeadline(time.Now().Add(HandshakeTimeout)); err != nil {
		return nil, err
	}

	// Do stream handshake.
	req, err := dStr.writeRequest(dst)
	if err != nil {
		return nil, err
	}

	if err := dStr.readResponse(req); err != nil {
		return nil, err
	}

	// Set idle timeout — refreshed on each successful read.
	if err = dStr.readIdleArm(StreamIdleTimeout); err != nil {
		return nil, err
	}
	// Clear the write deadline so writes are not affected.
	if err = dStr.SetWriteDeadline(time.Time{}); err != nil {
		return nil, err
	}

	dStr.census.Load().set(0, "dialed")
	return dStr, err
}

// LookupIP attempts to dial a stream to the server for the IP address of the client.
func (cs *ClientSession) LookupIP(dst Addr) (myIP net.IP, err error) {
	_, resp, err := cs.lookupIPInternal(dst, false)
	if err != nil {
		return nil, err
	}
	return resp.IP, nil
}

// LookupIPProof is LookupIP that also keeps the signed request and response
// as an IPProof.
func (cs *ClientSession) LookupIPProof(dst Addr) (net.IP, IPProof, error) {
	req, resp, err := cs.lookupIPInternal(dst, false)
	if err != nil {
		return nil, IPProof{}, err
	}
	return resp.IP, IPProof{Request: req.raw, Response: resp.raw}, nil
}

// LookupIPGeo is LookupIP plus geolocation. Older servers return empty geo fields, so fall
// back to a local lookup.
func (cs *ClientSession) LookupIPGeo(dst Addr) (StreamResponse, error) {
	_, resp, err := cs.lookupIPInternal(dst, true)
	return resp, err
}

func (cs *ClientSession) lookupIPInternal(dst Addr, geo bool) (req StreamRequest, resp StreamResponse, err error) {
	log := cs.log.
		WithField("func", "ClientSession.LookupIP").
		WithField("dst_addr", cs.rPK)

	dStr, err := newInitiatingStream(cs)
	if err != nil {
		return StreamRequest{}, StreamResponse{}, err
	}

	// Close stream on failure.
	defer func() {
		if err != nil {
			log.WithError(err).
				WithField("close_error", dStr.Close()).
				Debug("Stream closed on failure.")
		}
	}()

	// Prepare deadline.
	if err = dStr.SetDeadline(time.Now().Add(HandshakeTimeout)); err != nil {
		return StreamRequest{}, StreamResponse{}, err
	}

	// Do stream handshake.
	req, err = dStr.writeIPRequestWithGeo(dst, geo)
	if err != nil {
		return StreamRequest{}, StreamResponse{}, err
	}

	resp, err = dStr.readIPGeoResponse(req)
	if err != nil {
		return StreamRequest{}, StreamResponse{}, err
	}

	if err = dStr.Close(); err != nil {
		return StreamRequest{}, StreamResponse{}, err
	}

	return req, resp, nil
}

// serve accepts streams. Session errors end the loop, but a bad stream handshake only drops
// that stream, so bad peers cannot kill sessions.
func (cs *ClientSession) serve() error {
	defer func() {
		if err := cs.Close(); err != nil {
			cs.log.WithError(err).
				Debug("On (*ClientSession).serve() return, close client session resulted in error.")
		}
	}()
	for {
		dStr, err := cs.acceptYamuxStream()
		if err != nil {
			// yamux, smux and quic have no transient Accept errors, so any error ends the session. QUIC
			// errors can arrive before IsClosed().
			cs.log.WithError(err).Debug("Session shut down, stopping accept loop.")
			return err
		}

		if err := cs.handshakeResponder(dStr); err != nil {
			// A failed stream handshake closes only that stream. No-listener hits are counted for
			// NoListenerHits, and src/dst may be zero.
			if errors.Is(err, ErrReqNoListener) {
				cs.entity.recordNoListenerHit(dStr.rAddr.PK, dStr.lAddr.Port)
			}
			cs.log.WithError(err).
				WithField("src_pk", dStr.rAddr.PK).
				WithField("src_port", dStr.rAddr.Port).
				WithField("dst_port", dStr.lAddr.Port).
				Debug("Stream handshake failed, continuing.")
			if closeErr := dStr.Close(); closeErr != nil {
				cs.log.WithError(closeErr).
					Debug("On handshakeResponder failure, close stream resulted in error.")
			}
			continue
		}
	}
}

// acceptYamuxStream performs only the yamux-level accept. Errors from
// this function indicate the session itself is dead (or about to be).
func (cs *ClientSession) acceptYamuxStream() (*Stream, error) {
	return newRespondingStream(cs)
}

// handshakeResponder does the noise handshake on an accepted stream. Errors do not end the
// session, and the caller must close dStr on failure.
func (cs *ClientSession) handshakeResponder(dStr *Stream) error {
	// Prepare deadline.
	if err := dStr.SetDeadline(time.Now().Add(HandshakeTimeout)); err != nil {
		return err
	}

	// Do stream handshake.
	req, err := dStr.readRequest()
	if err != nil {
		return err
	}
	return dStr.writeResponse(req.raw.Hash())
}
