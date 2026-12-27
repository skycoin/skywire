// Package commands cmd/apps/skysocks-client/commands/exit_standby.go c4-app-proxy
package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/proxyinterstitial"
	"github.com/skycoin/skywire/pkg/skysocks"
)

// exitLiveTestAddr is fetched through a warm spare exit before it may take over.
// It is the page the visor verifies its exit with.
const exitLiveTestAddr = "neverssl.com:80"

// exitSpareRetry is the pause after a failed spare dial or test.
const exitSpareRetry = 5 * time.Second

// exitRetireWait bounds how long a replaced exit keeps its open streams.
const exitRetireWait = 2 * time.Minute

// exitStandby serves the SOCKS5 listener from one client while a second client,
// on another exit, is dialed and live tested in the background. When the active
// exit dies or fails a stream, new streams go to the spare at once and a fresh
// spare is warmed. The listener stays open throughout.
//
// exits is --srv followed by --spare-srv. With no spare listed the app behaves
// as it did before: one exit, re-dialed when --reconnect is set.
type exitStandby struct {
	exits     []cipher.PubKey
	reconnect bool
	delay     time.Duration
	// build dials one exit and returns a client serving it plus the call that
	// widens it to --tunnels and the standby pool once it carries streams.
	build func(ctx context.Context, pk cipher.PubKey) (*skysocks.Client, func(), error)
	// liveTest fetches a small page through the client listening on lis.
	liveTest func(ctx context.Context, lis *connQueueListener) error
	// disconnected answers browser connections while no exit is up.
	disconnected func(ctx context.Context, lis net.Listener)
	status       func(appserver.AppDetailedStatus)
	log          logging.FieldLogger

	checkEvery  time.Duration
	retestEvery time.Duration
	cooldown    time.Duration

	mu       sync.Mutex
	active   *exitClient
	spare    *exitClient
	idle     *connQueueListener
	idleStop context.CancelFunc
}

// exitClient is one exit's client and the listener it is fed through.
type exitClient struct {
	pk       cipher.PubKey
	client   *skysocks.Client
	lis      *connQueueListener
	widen    func()
	cancel   context.CancelFunc
	done     chan struct{}
	failures uint64
	tested   time.Time
	testing  bool
}

func (ec *exitClient) close() {
	ec.cancel()
	_ = ec.client.Close() //nolint:errcheck
	_ = ec.lis.Close()    //nolint:errcheck
}

type exitDialResult struct {
	pk  cipher.PubKey
	ec  *exitClient
	err error
}

type exitTestResult struct {
	ec  *exitClient
	err error
}

// ActiveExit returns the exit new streams go to, or the null key.
func (s *exitStandby) ActiveExit() cipher.PubKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		return cipher.PubKey{}
	}
	return s.active.pk
}

// target is the listener a new browser connection is handed to. An active exit
// whose tunnels are all closed is passed over for a live spare at once, before
// the run loop notices and promotes it.
func (s *exitStandby) target() *connQueueListener {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != nil && s.active.client.Live() {
		return s.active.lis
	}
	if s.spare != nil && s.spare.client.Live() {
		return s.spare.lis
	}
	if s.active != nil {
		return s.active.lis
	}
	return s.idle
}

func (s *exitStandby) spareSet(ec *exitClient) {
	s.mu.Lock()
	s.spare = ec
	s.mu.Unlock()
}

func (s *exitStandby) dispatch(ctx context.Context, front net.Listener) {
	for {
		conn, err := front.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			// Too many open files, for one. It passes.
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go func() {
			// A target can close between the lookup and the hand-over, while
			// the active exit changes. The next lookup sees the new one.
			for ctx.Err() == nil {
				if lis := s.target(); lis != nil && lis.push(conn) {
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
			_ = conn.Close() //nolint:errcheck
		}()
	}
}

func (s *exitStandby) idleStart(ctx context.Context) {
	ictx, cancel := context.WithCancel(ctx)
	lis := newConnQueueListener()
	go s.disconnected(ictx, lis)
	s.mu.Lock()
	s.idle, s.idleStop = lis, cancel
	s.mu.Unlock()
}

func (s *exitStandby) idleEnd() {
	s.mu.Lock()
	lis, stop := s.idle, s.idleStop
	s.idle, s.idleStop = nil, nil
	s.mu.Unlock()
	if stop != nil {
		stop()
		_ = lis.Close() //nolint:errcheck
	}
}

func (s *exitStandby) activeSet(ec *exitClient) {
	s.mu.Lock()
	s.active = ec
	s.mu.Unlock()
}

// run serves front until ctx ends, or until the exit is lost without
// --reconnect.
func (s *exitStandby) run(ctx context.Context, front net.Listener) error {
	go s.dispatch(ctx, front)
	defer front.Close() //nolint:errcheck
	s.idleStart(ctx)
	defer s.idleEnd()

	retiring := map[*exitClient]struct{}{}
	defer func() {
		if a := s.active; a != nil {
			a.close()
		}
		if s.spare != nil {
			s.spare.close()
		}
		for ec := range retiring {
			ec.close()
		}
	}()

	failed := map[cipher.PubKey]time.Time{}
	dialing := map[cipher.PubKey]bool{}
	dialed := make(chan exitDialResult)
	tested := make(chan exitTestResult)
	retired := make(chan *exitClient)
	tick := time.NewTicker(s.checkEvery)
	defer tick.Stop()
	delay := s.delay
	var activeDialAt, spareDialAt, servedAt time.Time

	launch := func(pk cipher.PubKey) {
		dialing[pk] = true
		go func() {
			cctx, cancel := context.WithCancel(ctx)
			client, widen, err := s.build(cctx, pk)
			r := exitDialResult{pk: pk, err: err}
			if err == nil {
				ec := &exitClient{pk: pk, client: client, lis: newConnQueueListener(), widen: widen, cancel: cancel, done: make(chan struct{})}
				go func() {
					defer close(ec.done)
					_ = client.Serve(ec.lis) //nolint:errcheck
				}()
				r.ec = ec
			} else {
				cancel()
			}
			select {
			case dialed <- r:
			case <-ctx.Done():
				if r.ec != nil {
					r.ec.close()
				}
			}
		}()
	}
	// pick returns the next exit to dial: the first one listed that is not in
	// use and has not failed lately. stale also allows one that failed, oldest
	// failure first, so a lone exit is still re-dialed.
	pick := func(stale bool) (cipher.PubKey, bool) {
		var best cipher.PubKey
		var bestAt time.Time
		found := false
		for _, pk := range s.exits {
			if dialing[pk] || (s.active != nil && s.active.pk == pk) || (s.spare != nil && s.spare.pk == pk) {
				continue
			}
			at, bad := failed[pk]
			if !bad || time.Since(at) >= s.cooldown {
				return pk, true
			}
			if stale && (!found || at.Before(bestAt)) {
				best, bestAt, found = pk, at, true
			}
		}
		return best, found
	}
	test := func(ec *exitClient) {
		ec.testing = true
		go func() {
			err := s.liveTest(ctx, ec.lis)
			select {
			case tested <- exitTestResult{ec: ec, err: err}:
			case <-ctx.Done():
			}
		}()
	}
	retire := func(ec *exitClient) {
		retiring[ec] = struct{}{}
		go func() {
			deadline := time.Now().Add(exitRetireWait)
			for ec.client.StreamCount() > 0 && time.Now().Before(deadline) && ctx.Err() == nil {
				time.Sleep(time.Second)
			}
			select {
			case retired <- ec:
			case <-ctx.Done():
			}
		}()
	}
	activate := func(ec *exitClient, why string) {
		s.activeSet(ec)
		s.idleEnd()
		ec.failures = ec.client.ExitFailures()
		ec.widen()
		servedAt = time.Now()
		s.status(appserver.AppDetailedStatusRunning)
		s.log.WithField("exit", ec.pk.String()).Infof("Serving proxy client through exit %s (%s)", ec.pk, why)
	}
	// lose drops the active exit. The spare, tested or not, is a dialed
	// session, so it takes over; otherwise the listener goes sessionless.
	lose := func(why string) error {
		old := s.active
		failed[old.pk] = time.Now()
		s.activeSet(nil)
		retire(old)
		if s.spare != nil {
			next := s.spare
			s.spareSet(nil)
			activate(next, "the previous exit "+why)
			return nil
		}
		if !s.reconnect {
			return fmt.Errorf("serve proxy client: exit %s %s", old.pk, why)
		}
		s.idleStart(ctx)
		s.status(appserver.AppDetailedStatusReconnecting)
		if time.Since(servedAt) > maxReconnectDelay {
			delay = s.delay
		}
		activeDialAt = time.Now().Add(delay)
		s.log.WithField("exit", old.pk.String()).Warnf("Exit %s %s and no spare is ready; reconnecting in %v", old.pk, why, delay)
		return nil
	}

	for {
		need := 0
		if s.active == nil {
			need++
		}
		if len(s.exits) > 1 && s.spare == nil {
			need++
		}
		for len(dialing) < need {
			gate := spareDialAt
			if s.active == nil {
				gate = activeDialAt
			}
			if time.Now().Before(gate) {
				break
			}
			pk, ok := pick(s.active == nil && len(dialing) == 0)
			if !ok {
				break
			}
			if s.active == nil && len(dialing) == 0 {
				s.status(appserver.AppDetailedStatusStarting)
			}
			launch(pk)
		}

		var activeDone, spareDone <-chan struct{}
		if s.active != nil {
			activeDone = s.active.done
		}
		if s.spare != nil {
			spareDone = s.spare.done
		}

		select {
		case <-ctx.Done():
			return nil

		case r := <-dialed:
			delete(dialing, r.pk)
			switch {
			case r.err != nil:
				failed[r.pk] = time.Now()
				if s.active != nil {
					spareDialAt = time.Now().Add(exitSpareRetry)
					s.log.WithError(r.err).WithField("exit", r.pk.String()).Debug("Spare exit dial failed")
					continue
				}
				s.log.WithError(r.err).WithField("exit", r.pk.String()).Warn("Exit dial failed")
				if len(dialing) > 0 {
					continue
				}
				if !s.reconnect {
					return fmt.Errorf("dial server: %w", r.err)
				}
				s.status(appserver.AppDetailedStatusReconnecting)
				activeDialAt = time.Now().Add(delay)
				delay = min(delay*2, maxReconnectDelay)
			case s.active == nil:
				activate(r.ec, "first exit up")
			case s.spare == nil:
				s.spareSet(r.ec)
				s.log.WithField("exit", r.pk.String()).Infof("Warming spare exit %s", r.pk)
				test(s.spare)
			default:
				r.ec.close()
			}

		case <-activeDone:
			if err := lose("lost every tunnel"); err != nil {
				return err
			}

		case <-spareDone:
			failed[s.spare.pk] = time.Now()
			s.spare.close()
			s.spareSet(nil)
			spareDialAt = time.Now().Add(exitSpareRetry)

		case r := <-tested:
			r.ec.testing = false
			if r.ec != s.spare {
				continue
			}
			if r.err != nil {
				s.log.WithError(r.err).WithField("exit", s.spare.pk.String()).Warnf("Spare exit %s failed its live test; trying another", s.spare.pk)
				failed[s.spare.pk] = time.Now()
				s.spare.close()
				s.spareSet(nil)
				spareDialAt = time.Now().Add(exitSpareRetry)
				continue
			}
			if s.spare.tested.IsZero() {
				s.log.WithField("exit", s.spare.pk.String()).Infof("Spare exit %s is warm and passed its live test", s.spare.pk)
			}
			s.spare.tested = time.Now()

		case ec := <-retired:
			delete(retiring, ec)
			ec.close()

		case <-tick.C:
			if a := s.active; a != nil && !a.client.Live() {
				if err := lose("lost every tunnel"); err != nil {
					return err
				}
				continue
			}
			if a := s.active; a != nil && s.spare != nil && !s.spare.tested.IsZero() {
				if f := a.client.ExitFailures(); f > a.failures {
					a.failures = f
					if err := lose("failed a stream"); err != nil {
						return err
					}
				}
			}
			if s.spare != nil && !s.spare.testing && !s.spare.tested.IsZero() && time.Since(s.spare.tested) >= s.retestEvery {
				test(s.spare)
			}
		}
	}
}

// maxReconnectDelay caps the back-off between dials while no exit is up.
const maxReconnectDelay = 30 * time.Second

// connQueueListener is a net.Listener fed by hand: the front listener's
// dispatcher pushes each browser connection to the client that should serve it.
type connQueueListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newConnQueueListener() *connQueueListener {
	return &connQueueListener{conns: make(chan net.Conn), closed: make(chan struct{})}
}

// push hands conn to the next Accept, and reports false when the listener
// closed first.
func (l *connQueueListener) push(conn net.Conn) bool {
	select {
	case l.conns <- conn:
		return true
	case <-l.closed:
		return false
	}
}

func (l *connQueueListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *connQueueListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *connQueueListener) Addr() net.Addr { return queueAddr{} }

type queueAddr struct{}

func (queueAddr) Network() string { return "queue" }
func (queueAddr) String() string  { return "queue" }

// queueDialer dials a client through its queue listener over an in-memory pipe.
type queueDialer struct{ lis *connQueueListener }

func (d queueDialer) Dial(_, _ string) (net.Conn, error) {
	a, b := net.Pipe()
	if !d.lis.push(b) {
		_ = a.Close() //nolint:errcheck
		return nil, net.ErrClosed
	}
	return a, nil
}

var errExitLiveTestSynthetic = errors.New("no relayed HTTP response through the exit")

// exitLiveTest fetches http://target/ through the client behind lis and
// requires a real HTTP status line relayed from the origin.
func exitLiveTest(ctx context.Context, lis *connQueueListener, target string) error {
	sd, err := proxy.SOCKS5("tcp", "queue", nil, queueDialer{lis: lis})
	if err != nil {
		return err
	}
	cd, ok := sd.(proxy.ContextDialer)
	if !ok {
		return errors.New("socks5 dialer cannot take a context")
	}
	conn, err := cd.DialContext(ctx, "tcp", target)
	if err != nil {
		return err
	}
	defer conn.Close()                                     //nolint:errcheck
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second)) //nolint:errcheck
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(conn, "GET / HTTP/1.0\r\nHost: %s\r\nUser-Agent: skywire-visor\r\nConnection: close\r\n\r\n", host); err != nil {
		return err
	}
	head := make([]byte, 4096)
	n, err := io.ReadFull(conn, head)
	if n == 0 {
		return err
	}
	if !bytes.HasPrefix(head[:n], []byte("HTTP/1.")) || proxyinterstitial.SyntheticResponse(head[:n]) {
		return errExitLiveTestSynthetic
	}
	return nil
}

// exitList is --srv followed by each distinct --spare-srv key.
func exitList(srv cipher.PubKey, spares string) ([]cipher.PubKey, error) {
	exits := []cipher.PubKey{srv}
	for _, s := range strings.Split(spares, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		var pk cipher.PubKey
		if err := pk.UnmarshalText([]byte(s)); err != nil {
			return nil, fmt.Errorf("spare exit %q: %w", s, err)
		}
		if !slices.Contains(exits, pk) {
			exits = append(exits, pk)
		}
	}
	return exits, nil
}
