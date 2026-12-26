// Package visor pkg/visor/skynet_relay_dial.go c3-vis-core
// 1-hop relay tier for DialSkynet, between direct transport and route finder. It never
// applies to .dmsg, which is never route-finder routed.
package visor

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/proxystatus"
	"github.com/skycoin/skywire/pkg/skynetweb"
	"github.com/skycoin/skywire/pkg/transport"
)

const (
	// relayDiscoveryTimeout bounds the TPD query that finds a shared relay.
	relayDiscoveryTimeout = 4 * time.Second
	// relayHandshakeTimeout bounds the handshake, since a relay that cannot reach the
	// destination sends no ready byte.
	relayHandshakeTimeout = 8 * time.Second
	// maxRelayFanout caps the parallel blind tries of direct peers as relays, to limit
	// amplification.
	maxRelayFanout = 8
)

var errNoRelay = errors.New("skynet: no usable 1-hop relay to destination")

// relayDialError is errNoRelay with what each attempt answered, kept for
// `visor state --select diag` (dmsg.over_skynet.failures).
type relayDialError struct {
	dst        cipher.PubKey
	direct     string
	candidates int
	confirmed  int
	tries      []relayTry
	skipped    bool // the relay tier was not tried (relaySkipTTL)
}

// e2eRefused reports that every relay failed in the Noise handshake, as happens with a
// destination older than #5707, which no relay can reach.
func (e *relayDialError) e2eRefused() bool {
	if e.skipped || len(e.tries) == 0 || len(e.tries) < e.candidates {
		return false
	}
	for _, t := range e.tries {
		if !strings.Contains(t.err, "noise handshake") {
			return false
		}
	}
	return true
}

type relayTry struct {
	relay     cipher.PubKey
	confirmed bool
	stage     string
	err       string
}

func (e *relayDialError) Error() string {
	if e.skipped {
		return errNoRelay.Error() + " (relays skipped: they failed to reach it recently)"
	}
	return errNoRelay.Error()
}
func (e *relayDialError) Unwrap() error { return errNoRelay }

// dialViaRelay tries candidate relays in parallel, first handshake winning. It returns a
// *relayDialError if all fail, and the caller then tries a route.
func (d *routerSkynetDialer) dialViaRelay(ctx context.Context, remote cipher.PubKey, port uint16) (net.Conn, error) {
	var mux *transport.VStreamMux
	if d.skynetMuxPtr != nil {
		mux = *d.skynetMuxPtr
	}
	fail := &relayDialError{dst: remote}
	if mux == nil {
		return nil, fail
	}
	relays, nConfirmed := d.discoverRelayCandidates(ctx, remote)
	fail.candidates, fail.confirmed = len(relays), nConfirmed
	if len(relays) == 0 {
		return nil, fail
	}

	winner := make(chan net.Conn, 1)
	var claimed atomic.Bool
	var wg sync.WaitGroup
	var triesMu sync.Mutex
	noteTry := func(relay cipher.PubKey, i int, stage string, err error) {
		triesMu.Lock()
		fail.tries = append(fail.tries, relayTry{relay: relay, confirmed: i < nConfirmed, stage: stage, err: err.Error()})
		triesMu.Unlock()
	}
	for i, r := range relays {
		wg.Add(1)
		go func(i int, relay cipher.PubKey) {
			defer wg.Done()
			stream, err := mux.DialThroughRelay(relay, remote, "")
			if err != nil {
				noteTry(relay, i, "relay", err)
				d.log.WithField("relay", relay.String()).WithField("remote", remote.String()).
					WithError(err).Debug("Skynet relay: DialThroughRelay failed")
				return
			}
			conn := &vstreamConn{VStream: stream}
			if herr := d.handshake(conn, remote, port); herr != nil {
				conn.Close() //nolint:errcheck,gosec
				noteTry(relay, i, "handshake", herr)
				d.log.WithField("relay", relay.String()).WithField("remote", remote.String()).
					WithError(herr).Debug("Skynet relay: handshake over relayed stream failed")
				return
			}
			if claimed.CompareAndSwap(false, true) {
				d.log.WithField("remote", remote.String()).
					WithField("relay", relay.String()).
					WithField("port", port).
					Debug("Skynet: reached destination via 1-hop relay (no route)")
				proxystatus.NotePath(ctx, "relay via "+relay.String()+" on "+d.transportNote(stream.TransportID()))
				winner <- conn
			} else {
				conn.Close() //nolint:errcheck,gosec // another relay already won
			}
		}(i, r)
	}
	go func() { wg.Wait(); close(winner) }()
	if conn, ok := <-winner; ok {
		return conn, nil
	}
	return nil, fail
}

// discoverRelayCandidates returns up to maxRelayFanout direct non-dmsg peers, graph
// confirmed first, and how many are confirmed.
func (d *routerSkynetDialer) discoverRelayCandidates(ctx context.Context, remote cipher.PubKey) ([]cipher.PubKey, int) {
	// Only our direct non-dmsg peers can be 1-hop relays.
	myPeers := d.directNonDmsgPeers(remote)
	if len(myPeers) == 0 {
		return nil, 0
	}

	// Prefer relays the transport graph CONFIRMS reach the destination.
	if dc := d.tpM.Conf.DiscoveryClient; dc != nil {
		remotePeers, err := relayGraph.peers(ctx, dc, d.localPK, remote)
		if err != nil {
			d.log.WithField("remote", remote.String()).WithError(err).Debug("Skynet relay: transport-graph query failed")
		} else {
			// Confirmed relays go first, then blind peers, in case a confirmed one is old or the graph
			// is stale.
			ordered := make([]cipher.PubKey, 0, len(myPeers))
			seen := make(map[cipher.PubKey]struct{}, len(myPeers))
			var nConfirmed int
			for _, p := range myPeers {
				if _, ok := remotePeers[p]; ok {
					ordered = append(ordered, p)
					seen[p] = struct{}{}
					nConfirmed++
				}
			}
			for _, p := range myPeers {
				if len(ordered) >= maxRelayFanout {
					break
				}
				if _, dup := seen[p]; !dup {
					ordered = append(ordered, p)
					seen[p] = struct{}{}
				}
			}
			if len(ordered) > maxRelayFanout {
				ordered = ordered[:maxRelayFanout]
			}
			nConfirmed = min(nConfirmed, len(ordered))
			if len(ordered) > 0 {
				d.log.WithField("remote", remote.String()).
					WithField("confirmed", nConfirmed).
					WithField("candidates", len(ordered)).
					Debug("Skynet relay: candidate set (confirmed relays first, blind fallbacks appended)")
				return ordered, nConfirmed
			}
		}
	}

	// No usable graph data, so blind-try our direct peers, which avoids depending on fresh TPD.
	if len(myPeers) > maxRelayFanout {
		myPeers = myPeers[:maxRelayFanout]
	}
	d.log.WithField("remote", remote.String()).WithField("candidates", len(myPeers)).
		Debug("Skynet relay: transport graph gave no confirmed relay; blind-trying direct peers")
	return myPeers, 0
}

// directNonDmsgPeers returns open non-dmsg peers, deduped, without self and exclude.
func (d *routerSkynetDialer) directNonDmsgPeers(exclude cipher.PubKey) []cipher.PubKey {
	seen := make(map[cipher.PubKey]struct{})
	var peers []cipher.PubKey
	d.tpM.WalkTransports(func(tp *transport.ManagedTransport) bool {
		r := tp.Remote()
		if tp.Closed() || tp.Type() == "dmsg" || r == d.localPK || r == exclude {
			return true
		}
		if _, dup := seen[r]; dup {
			return true
		}
		seen[r] = struct{}{}
		peers = append(peers, r)
		return true
	})
	return peers
}

// performHandshakeWithTimeout bounds the handshake, since VStream has no deadlines. On
// timeout the caller closes the conn to unblock it.
func performHandshakeWithTimeout(conn net.Conn, port uint16, timeout time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- skynetweb.PerformHandshake(conn, port) }()
	select {
	case err := <-done:
		return err
	case <-time.After(timeout):
		return errors.New("skynet relay: handshake timed out")
	}
}

// dialDirectOrRelay reaches remote:port without a route, by direct VStream or 1-hop relay.
// The .dmsg path uses it, with dmsg servers as the only fallback.
func (d *routerSkynetDialer) dialDirectOrRelay(ctx context.Context, remote cipher.PubKey, port uint16) (net.Conn, error) {
	var mux *transport.VStreamMux
	if d.skynetMuxPtr != nil {
		mux = *d.skynetMuxPtr
	}
	var direct string
	if mux != nil {
		if stream, err := mux.Dial(remote, ""); err == nil {
			conn := &vstreamConn{VStream: stream}
			herr := d.handshake(conn, remote, port)
			if herr == nil {
				d.log.WithField("remote", remote.String()).Debug("dmsg-over-skynet: direct transport")
				proxystatus.NotePath(ctx, d.transportNote(stream.TransportID()))
				return conn, nil
			}
			conn.Close() //nolint:errcheck,gosec
			direct = "handshake: " + herr.Error()
		} else {
			direct = err.Error()
		}
	}
	if d.noRelay {
		return nil, &relayDialError{dst: remote, direct: direct, skipped: true}
	}
	conn, err := d.dialViaRelay(ctx, remote, port)
	if rerr, ok := errors.AsType[*relayDialError](err); ok {
		rerr.direct = direct
	}
	return conn, err
}

// handshake runs the skynet handshake with host on a fresh stream: the plain
// one, or for d.service the one that names it and checks host's proof.
func (d *routerSkynetDialer) handshake(conn net.Conn, host cipher.PubKey, port uint16) error {
	if d.service.Null() {
		return performHandshakeWithTimeout(conn, port, relayHandshakeTimeout)
	}
	done := make(chan error, 1)
	go func() { done <- skynetweb.PerformServiceHandshake(conn, port, d.service, host) }()
	select {
	case err := <-done:
		return err
	case <-time.After(relayHandshakeTimeout):
		conn.Close() //nolint:errcheck,gosec
		return errors.New("skynet service handshake timed out")
	}
}
