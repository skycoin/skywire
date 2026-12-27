package commands

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0magnet/yamux"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skysocks"
	"github.com/skycoin/skywire/pkg/skysocks/skysettings"
)

// testExit is an exit on loopback whose tunnels the test can cut.
type testExit struct {
	pk    cipher.PubKey
	lis   net.Listener
	mu    sync.Mutex
	conns []net.Conn
}

// kill closes the exit's listener and every tunnel it accepted.
func (e *testExit) kill() {
	_ = e.lis.Close() //nolint:errcheck
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range e.conns {
		_ = c.Close() //nolint:errcheck
	}
}

func (e *testExit) Accept() (net.Conn, error) {
	c, err := e.lis.Accept()
	if err == nil {
		e.mu.Lock()
		e.conns = append(e.conns, c)
		e.mu.Unlock()
	}
	return c, err
}
func (e *testExit) Close() error   { return e.lis.Close() }
func (e *testExit) Addr() net.Addr { return e.lis.Addr() }

func newTestExit(t *testing.T) *testExit {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	pk, _ := cipher.GenerateKeyPair()
	e := &testExit{pk: pk, lis: l}
	t.Cleanup(e.kill)
	return e
}

// startRelayingExit runs a real skysocks server behind the exit.
func startRelayingExit(t *testing.T) *testExit {
	e := newTestExit(t)
	srv, err := skysocks.NewServer(nil, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	go srv.Serve(e) //nolint:errcheck
	return e
}

// startStalledExit accepts tunnels and streams and never answers on them.
func startStalledExit(t *testing.T) *testExit {
	e := newTestExit(t)
	go func() {
		for {
			c, err := e.Accept()
			if err != nil {
				return
			}
			sess, err := yamux.Server(c, yamux.DefaultConfig())
			if err != nil {
				continue
			}
			go func() {
				for {
					st, err := sess.Accept()
					if err != nil {
						return
					}
					go io.Copy(io.Discard, st) //nolint:errcheck
				}
			}()
		}
	}()
	return e
}

type exitStandbyRig struct {
	standby *exitStandby
	front   net.Listener
	origin  *httptest.Server
	tests   atomic.Int32
}

// newExitStandbyRig serves the exits in order behind one front listener.
// slow delays the dial of every exit but the first, so the first is active.
func newExitStandbyRig(t *testing.T, slow time.Duration, exits ...*testExit) *exitStandbyRig {
	t.Helper()
	rig := &exitStandbyRig{}
	rig.origin = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok") //nolint:errcheck
	}))
	t.Cleanup(rig.origin.Close)
	byPK := map[cipher.PubKey]*testExit{}
	var pks []cipher.PubKey
	for _, e := range exits {
		byPK[e.pk] = e
		pks = append(pks, e.pk)
	}
	originAddr := rig.origin.Listener.Addr().String()
	rig.standby = &exitStandby{
		exits:     pks,
		reconnect: true,
		delay:     100 * time.Millisecond,
		build: func(_ context.Context, pk cipher.PubKey) (*skysocks.Client, func(), error) {
			if pk != pks[0] {
				time.Sleep(slow)
			}
			conn, err := net.Dial("tcp", byPK[pk].Addr().String())
			if err != nil {
				return nil, nil, err
			}
			c, err := skysocks.NewClient(conn, nil)
			return c, func() {}, err
		},
		liveTest: func(ctx context.Context, lis *connQueueListener) error {
			err := exitLiveTest(ctx, lis, originAddr)
			if err == nil {
				rig.tests.Add(1)
			}
			return err
		},
		disconnected: func(ctx context.Context, lis net.Listener) {
			skysocks.ServeDisconnected(ctx, lis, nil, nil)
		},
		status:      func(appserver.AppDetailedStatus) {},
		log:         logging.MustGetLogger("exit_standby_test"),
		checkEvery:  50 * time.Millisecond,
		retestEvery: time.Minute,
		cooldown:    time.Minute,
	}
	front, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("front listen: %v", err)
	}
	rig.front = front
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = rig.standby.run(ctx, front) //nolint:errcheck
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return rig
}

// fetch GETs the origin through the front listener on a fresh connection.
func (rig *exitStandbyRig) fetch(timeout time.Duration) (string, error) {
	proxyURL, _ := url.Parse("socks5://" + rig.front.Addr().String()) //nolint:errcheck
	cl := &http.Client{
		Timeout:   timeout,
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true},
	}
	resp, err := cl.Get(rig.origin.URL)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close() //nolint:errcheck
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

func waitFor(t *testing.T, within time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %v waiting for %s", within, what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestExitStandby_DeadExitHandsNewStreamsToTheWarmSpare kills the active exit
// and requires the very next request, on the same listener, to be served by
// the warm spare within two seconds.
func TestExitStandby_DeadExitHandsNewStreamsToTheWarmSpare(t *testing.T) {
	a, b := startRelayingExit(t), startRelayingExit(t)
	rig := newExitStandbyRig(t, 200*time.Millisecond, a, b)

	waitFor(t, 5*time.Second, "the spare exit's live test", func() bool { return rig.tests.Load() > 0 })
	if got := rig.standby.ActiveExit(); got != a.pk {
		t.Fatalf("active exit = %s, want %s", got, a.pk)
	}
	if body, err := rig.fetch(5 * time.Second); err != nil || body != "ok" {
		t.Fatalf("fetch through the first exit = %q, %v", body, err)
	}

	a.kill()
	killed := time.Now()
	// A request racing the kill can still go to the dying tunnel, so retry as
	// a browser would. The listener itself must never refuse.
	for {
		body, err := rig.fetch(time.Second)
		if err == nil && body == "ok" {
			break
		}
		if err != nil && strings.Contains(err.Error(), "refused") {
			t.Fatalf("the SOCKS listener went away: %v", err)
		}
		if time.Since(killed) > 2*time.Second {
			t.Fatalf("no fetch served within 2s of the exit dying, last: %q, %v", body, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	waitFor(t, time.Second, "the spare to be promoted", func() bool { return rig.standby.ActiveExit() == b.pk })
	t.Logf("served through the spare %v after the active exit died", time.Since(killed))
}

// TestExitStandby_StalledExitHandsOverOnAFailedStream points the active exit at
// one that takes streams and never answers. The first stream fails at the
// exit-open timeout, and the next is served by the tested spare.
func TestExitStandby_StalledExitHandsOverOnAFailedStream(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	skysettings.Apply(map[string]int64{skysettings.TunnelExitOpenTimeout: int64(300 * time.Millisecond)})

	stalled, b := startStalledExit(t), startRelayingExit(t)
	rig := newExitStandbyRig(t, 200*time.Millisecond, stalled, b)

	waitFor(t, 5*time.Second, "the spare exit's live test", func() bool { return rig.tests.Load() > 0 })
	if got := rig.standby.ActiveExit(); got != stalled.pk {
		t.Fatalf("active exit = %s, want %s", got, stalled.pk)
	}
	time.Sleep(100 * time.Millisecond) // let the run loop record the test

	if _, err := rig.fetch(2 * time.Second); err == nil {
		t.Fatal("fetch through the stalled exit succeeded")
	}
	failedAt := time.Now()
	waitFor(t, 2*time.Second, "the spare to be promoted", func() bool { return rig.standby.ActiveExit() == b.pk })
	if body, err := rig.fetch(2 * time.Second); err != nil || body != "ok" {
		t.Fatalf("fetch after the hand-over = %q, %v", body, err)
	}
	t.Logf("spare serving %v after the failed stream", time.Since(failedAt))
}

// acceptErrorListener fails its first Accept, as with too many open files.
type acceptErrorListener struct {
	net.Listener
	failed atomic.Bool
}

func (l *acceptErrorListener) Accept() (net.Conn, error) {
	if !l.failed.Swap(true) {
		return nil, errors.New("too many open files")
	}
	return l.Listener.Accept()
}

func TestExitStandby_AcceptErrorPasses(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer inner.Close() //nolint:errcheck
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	idle := newConnQueueListener()
	s := &exitStandby{idle: idle}
	go s.dispatch(ctx, &acceptErrorListener{Listener: inner})
	c, err := net.Dial("tcp", inner.Addr().String())
	require.NoError(t, err)
	defer c.Close() //nolint:errcheck
	got := make(chan struct{})
	go func() {
		if conn, err := idle.Accept(); err == nil {
			_ = conn.Close() //nolint:errcheck
			close(got)
		}
	}()
	select {
	case <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("no connection is accepted after one accept error")
	}
}

func TestDialWithinEndsAndClosesTheLateConn(t *testing.T) {
	ours, theirs := net.Pipe()
	release := make(chan struct{})
	dial := dialWithin(func(appnet.Addr) (net.Conn, error) {
		<-release
		return ours, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := dial(ctx, appnet.Addr{})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	close(release)
	require.NoError(t, theirs.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, err = theirs.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)
}
