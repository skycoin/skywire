// Package visor pkg/visor/dmsg_over_skynet.go c3-vis-core
// Serves .dmsg fetches over skynet transports (direct or 1-hop relay, no route finder), with
// dmsg servers as the only fallback.
package visor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/skynet"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// DmsgHTTP keeps connections open per visor and reuses them, since each dial is costly.
const (
	dmsgHTTPMaxIdleConns        = 32
	dmsgHTTPMaxIdleConnsPerHost = 4
	dmsgHTTPIdleConnTimeout     = 60 * time.Second
)

// dmsgHTTPTransport returns the visor's shared HTTP transport for DmsgHTTP.
func (v *Visor) dmsgHTTPTransport() *http.Transport {
	v.dmsgHTTPOnce.Do(func() {
		v.dmsgHTTPTr = &http.Transport{
			DialContext:         v.dialDmsgHTTP,
			MaxIdleConns:        dmsgHTTPMaxIdleConns,
			MaxIdleConnsPerHost: dmsgHTTPMaxIdleConnsPerHost,
			IdleConnTimeout:     dmsgHTTPIdleConnTimeout,
		}
	})
	return v.dmsgHTTPTr
}

// dmsgURLTransport returns a round tripper for dmsg:// and http://<pk>:<port>
// URLs over dmsgHTTPTransport, which tries skynet before dmsg.
func (v *Visor) dmsgURLTransport() http.RoundTripper {
	return dmsgURLRoundTripper{next: v.dmsgHTTPTransport()}
}

// dmsgURLRoundTripper rewrites a dmsg:// URL to http://, the only scheme
// http.Transport knows. Its dialer reads the host as a dmsg address.
type dmsgURLRoundTripper struct {
	next http.RoundTripper
}

func (t dmsgURLRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme == "dmsg" {
		req = req.Clone(req.Context())
		req.URL.Scheme = "http"
	}
	return t.next.RoundTrip(req)
}

// dialDmsgHTTP prefers a skynet transport, else dmsg, and backs off from skynet after a
// timeout. Our own key is served in process.
func (v *Visor) dialDmsgHTTP(ctx context.Context, _, addr string) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var pk cipher.PubKey
	if err := pk.Set(host); err != nil {
		return nil, fmt.Errorf("not a dmsg address %q: %w", addr, err)
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return nil, fmt.Errorf("invalid port in %q: %w", addr, err)
	}
	if pk == v.conf.PK && v.services != nil {
		return v.services.SelfDialAs(uint16(port), v.conf.PK)
	}
	if v.isDmsgServiceKey(pk) {
		if conn, err := v.dialServiceOverSkynet(ctx, pk, uint16(port)); err == nil {
			return conn, nil
		}
	} else if conn, err := v.dialDmsgOverSkynetBounded(ctx, pk, uint16(port)); err == nil {
		return conn, nil
	}
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return v.dmsgC.DialStream(dctx, dmsg.Addr{PK: pk, Port: uint16(port)})
}

// dialDmsgOverSkynetBounded gives up after skynet.DefaultSkynetWait and skips that peer for
// skynet.DefaultSkynetBackoff.
func (v *Visor) dialDmsgOverSkynetBounded(ctx context.Context, pk cipher.PubKey, port uint16) (net.Conn, error) {
	if v.dmsgSkynet.skynetSkipped(pk) {
		return nil, errors.New("skynet skipped after a recent timeout")
	}
	sctx, cancel := context.WithTimeout(ctx, skynet.DefaultSkynetWait)
	defer cancel()
	conn, err := v.dialDmsgOverSkynet(sctx, pk, port)
	if err != nil && sctx.Err() != nil && ctx.Err() == nil {
		v.dmsgSkynet.skipSkynet(pk, skynet.DefaultSkynetBackoff)
	}
	return conn, err
}

// dialDmsgOverSkynet reaches pk:port by direct transport or 1-hop relay, which works because
// :80 is mirrored on skynet.
func (v *Visor) dialDmsgOverSkynet(ctx context.Context, pk cipher.PubKey, port uint16) (net.Conn, error) {
	if v.router == nil || v.tpM == nil || v.skynetFwdMux == nil {
		err := fmt.Errorf("skynet not up: %w", errNoRelay)
		v.dmsgSkynet.note(pk, err)
		return nil, err
	}
	dialer := &routerSkynetDialer{
		router:       v.router,
		localPK:      v.conf.PK,
		log:          v.log,
		tpM:          v.tpM,
		skynetMuxPtr: &v.skynetFwdMux,
		noRelay:      v.dmsgSkynet.skipRelay(pk),
	}
	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	conn, err := dialer.dialDirectOrRelay(dctx, pk, port)
	v.dmsgSkynet.note(pk, err)
	if err != nil {
		return nil, err
	}
	v.log.WithField("remote", pk.String()).WithField("port", port).
		Debug("dmsg-over-skynet: connected over a skynet transport (no route, no dmsg-server)")
	return conn, nil
}

// dmsgWebSkynetDial is the resolving proxy's skynet dial without dmsg fallback. Deployment
// services are refused at once.
func (v *Visor) dmsgWebSkynetDial(ctx context.Context, pk cipher.PubKey, port uint16) (net.Conn, error) {
	if v.isDmsgServiceKey(pk) {
		return nil, errNoRelay
	}
	return v.dialDmsgOverSkynet(ctx, pk, port)
}

// dmsgSkynetFailureRing is how many failed dials the diag keeps.
const dmsgSkynetFailureRing = 16

// relaySkipTTL is how long a destination that no relay could reach skips the
// relay tier and goes straight to dmsg when it has no direct transport.
const relaySkipTTL = 10 * time.Minute

// dmsgSkynetStats counts how the visor's dials to .dmsg peers went, for
// `visor state --select diag`: carried over skynet, or fallen back to dmsg.
type dmsgSkynetStats struct {
	skynet, fallback atomic.Uint64
	mu               sync.Mutex
	lastErr          string
	lastPK           string
	failures         []visorapi.DiagSkynetDialFailure
	relaySkip        map[cipher.PubKey]time.Time
	skynetSkip       map[cipher.PubKey]time.Time
}

// skynetSkipped reports whether pk goes straight to dmsg after a skynet try
// timed out (skipSkynet).
func (s *dmsgSkynetStats) skynetSkipped(pk cipher.PubKey) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	until, ok := s.skynetSkip[pk]
	if ok && time.Now().After(until) {
		delete(s.skynetSkip, pk)
		return false
	}
	return ok
}

// skipSkynet sends pk straight to dmsg for d.
func (s *dmsgSkynetStats) skipSkynet(pk cipher.PubKey, d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.skynetSkip == nil {
		s.skynetSkip = make(map[cipher.PubKey]time.Time)
	}
	if len(s.skynetSkip) >= 1024 {
		for k, until := range s.skynetSkip {
			if time.Now().After(until) {
				delete(s.skynetSkip, k)
			}
		}
	}
	s.skynetSkip[pk] = time.Now().Add(d)
}

// skipRelay reports whether pk's relay tier is skipped (relaySkipTTL).
func (s *dmsgSkynetStats) skipRelay(pk cipher.PubKey) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	until, ok := s.relaySkip[pk]
	if ok && time.Now().After(until) {
		delete(s.relaySkip, pk)
		return false
	}
	return ok
}

func (s *dmsgSkynetStats) note(pk cipher.PubKey, err error) {
	if err == nil {
		s.skynet.Add(1)
		return
	}
	s.fallback.Add(1)
	f := visorapi.DiagSkynetDialFailure{At: time.Now().UTC(), PK: pk.String(), Error: err.Error()}
	var rerr *relayDialError
	if errors.As(err, &rerr) {
		if rerr.dst != pk {
			f.Dst = rerr.dst.String()
		}
		f.Direct, f.Candidates, f.Confirmed = rerr.direct, rerr.candidates, rerr.confirmed
		for _, t := range rerr.tries {
			f.Relays = append(f.Relays, visorapi.DiagSkynetRelayTry{
				Relay: t.relay.String(), Confirmed: t.confirmed, Stage: t.stage, Error: t.err,
			})
		}
		slices.SortFunc(f.Relays, func(a, b visorapi.DiagSkynetRelayTry) int {
			return cmp.Compare(a.Relay, b.Relay)
		})
	}
	s.mu.Lock()
	s.lastErr, s.lastPK = err.Error(), pk.String()
	if len(s.failures) >= dmsgSkynetFailureRing {
		s.failures = append(s.failures[:0], s.failures[1:]...)
	}
	s.failures = append(s.failures, f)
	if rerr != nil && rerr.dst == pk && rerr.e2eRefused() {
		if s.relaySkip == nil {
			s.relaySkip = make(map[cipher.PubKey]time.Time)
		}
		if len(s.relaySkip) >= 1024 {
			for k, until := range s.relaySkip {
				if time.Now().After(until) {
					delete(s.relaySkip, k)
				}
			}
		}
		s.relaySkip[pk] = time.Now().Add(relaySkipTTL)
	}
	s.mu.Unlock()
}

func (s *dmsgSkynetStats) snapshot() *visorapi.DiagDmsgOverSkynet {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &visorapi.DiagDmsgOverSkynet{
		Skynet:    s.skynet.Load(),
		Fallback:  s.fallback.Load(),
		LastError: s.lastErr,
		LastPK:    s.lastPK,
		Failures:  slices.Clone(s.failures),
	}
}
