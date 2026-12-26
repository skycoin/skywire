package dmsg

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
)

func TestLocalRelayHelloRoundTrip(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()

	var buf bytes.Buffer
	require.NoError(t, writeLocalRelayHello(&buf, pk, 70))
	require.Equal(t, localRelayHelloLen, buf.Len())

	gotPK, gotPort, err := readLocalRelayHello(&buf)
	require.NoError(t, err)
	require.Equal(t, pk, gotPK)
	require.Equal(t, uint16(70), gotPort)
}

func TestLocalRelayHelloRejects(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	good := new(bytes.Buffer)
	require.NoError(t, writeLocalRelayHello(good, pk, 70))

	t.Run("bad magic", func(t *testing.T) {
		b := append([]byte(nil), good.Bytes()...)
		b[0] = 'X'
		_, _, err := readLocalRelayHello(bytes.NewReader(b))
		require.ErrorIs(t, err, ErrLocalRelayHello)
	})
	t.Run("bad version", func(t *testing.T) {
		b := append([]byte(nil), good.Bytes()...)
		b[len(localRelayMagic)] = 99
		_, _, err := readLocalRelayHello(bytes.NewReader(b))
		require.ErrorIs(t, err, ErrLocalRelayHello)
	})
	t.Run("short", func(t *testing.T) {
		_, _, err := readLocalRelayHello(bytes.NewReader(good.Bytes()[:4]))
		require.ErrorIs(t, err, ErrLocalRelayHello)
	})
	t.Run("null key", func(t *testing.T) {
		var null bytes.Buffer
		require.NoError(t, writeLocalRelayHello(&null, cipher.PubKey{}, 70))
		_, _, err := readLocalRelayHello(&null)
		require.ErrorIs(t, err, ErrLocalRelayHello)
	})
}

// newLocalRelayTestClient makes a client whose discovery lists no servers, like a standalone
// attached process.
func newLocalRelayTestClient(t *testing.T, name string, relayOnly bool, maxRelayed int) (*Client, cipher.PubKey) {
	t.Helper()
	pk, sk := GenKeyPair(t, name)
	log := logging.MustGetLogger(name)
	c := NewClient(pk, sk, entryOnlyDisc{disc.NewMock(0)}, &Config{
		MinSessions:       1,
		RelayOnly:         relayOnly,
		NoRegister:        true,
		MaxRelayedStreams: maxRelayed,
	})
	c.SetLogger(log)
	return c, pk
}

// TestAttachLocalRelay checks over a real unix socket that the attached client holds one
// skynet session under its own key.
func TestAttachLocalRelay(t *testing.T) {
	sock := shortSocketPath(t)
	lis, err := net.Listen("unix", sock)
	require.NoError(t, err)

	relay, relayPK := newLocalRelayTestClient(t, "relay-acceptor", false, DefaultClientMaxRelayedStreams)
	defer relay.Close() //nolint:errcheck

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	go func() {
		_ = relay.ServeLocalRelay(ctx, lis, 70, nil) //nolint:errcheck
	}()

	attached, attachedPK := newLocalRelayTestClient(t, "attached-client", true, 0)
	defer attached.Close() //nolint:errcheck

	gotPK, err := attached.AttachLocalRelay(ctx, "unix", sock)
	require.NoError(t, err)
	require.Equal(t, relayPK, gotPK, "the hello must name the acceptor")

	go attached.Serve(ctx)

	select {
	case <-attached.Ready():
	case <-ctx.Done():
		t.Fatal("attached client never became ready")
	}

	// Exactly one session, and it is the relay: this is what RelayOnly buys —
	// no server sessions held, nothing published.
	sessions := attached.AllSessions()
	require.Len(t, sessions, 1)
	require.Equal(t, relayPK, sessions[0].RemotePK())
	require.Equal(t, CarrierSkynet, sessions[0].Carrier())

	// The identity did NOT rotate: the acceptor sees the attaching client's
	// own key, which is the entire point of attaching rather than proxying.
	require.Eventually(t, func() bool {
		return slices.Contains(relay.RelaySessions(), attachedPK)
	}, 10*time.Second, 50*time.Millisecond)
}

// TestAttachLocalRelayRefused checks that a refused key is closed after the handshake.
func TestAttachLocalRelayRefused(t *testing.T) {
	sock := shortSocketPath(t)
	lis, err := net.Listen("unix", sock)
	require.NoError(t, err)

	relay, relayPK := newLocalRelayTestClient(t, "relay-acceptor", false, DefaultClientMaxRelayedStreams)
	defer relay.Close() //nolint:errcheck

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	go func() {
		_ = relay.ServeLocalRelay(ctx, lis, 70, func(cipher.PubKey) bool { return false }) //nolint:errcheck
	}()

	attached, _ := newLocalRelayTestClient(t, "attached-client", true, 0)
	defer attached.Close() //nolint:errcheck

	// The probe succeeds because the hello comes before admission.
	gotPK, err := attached.AttachLocalRelay(ctx, "unix", sock)
	require.NoError(t, err)
	require.Equal(t, relayPK, gotPK)

	go attached.Serve(ctx)

	require.Never(t, func() bool {
		return len(relay.RelaySessions()) > 0
	}, 3*time.Second, 100*time.Millisecond)
}

func TestLocalRelayDialerWrongPeer(t *testing.T) {
	sock := shortSocketPath(t)
	lis, err := net.Listen("unix", sock)
	require.NoError(t, err)

	relay, _ := newLocalRelayTestClient(t, "relay-acceptor", false, DefaultClientMaxRelayedStreams)
	defer relay.Close() //nolint:errcheck

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go func() {
		_ = relay.ServeLocalRelay(ctx, lis, 70, nil) //nolint:errcheck
	}()

	// A socket fronting another visor must fail loudly, not hang in the handshake.
	other, _ := cipher.GenerateKeyPair()
	d := LocalRelayDialer{Network: "unix", Addr: sock}
	_, err = d.SessionDialer()(ctx, CarrierSkynet, SkynetAddr(other, 70))
	require.Error(t, err)
	require.Contains(t, err.Error(), "expected")
}

func TestLocalRelaySessionDialerRejectsOtherCarriers(t *testing.T) {
	d := LocalRelayDialer{Network: "unix", Addr: "/nonexistent.sock"}
	_, err := d.SessionDialer()(context.Background(), CarrierTCP, "1.2.3.4:80")
	require.Error(t, err)
	require.Contains(t, err.Error(), "unsupported carrier")
}

// TestAttachedClientRestsInsteadOfHuntingServers checks an attached client settles on its
// one session, not treating success as nothing to connect.
func TestAttachedClientRestsInsteadOfHuntingServers(t *testing.T) {
	sock := shortSocketPath(t)
	lis, err := net.Listen("unix", sock)
	require.NoError(t, err)

	relay, _ := newLocalRelayTestClient(t, "rest-acceptor", false, DefaultClientMaxRelayedStreams)
	defer relay.Close() //nolint:errcheck

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	go func() {
		_ = relay.ServeLocalRelay(ctx, lis, 70, nil) //nolint:errcheck
	}()

	attached, _ := newLocalRelayTestClient(t, "rest-client", true, 0)
	// A private logger, since redirecting the shared one races with other clients.
	logs := &syncBuffer{}
	lr := logging.New()
	lr.SetOutput(logs)
	lr.SetLevel(logging.DebugLevel)
	attached.SetLogger(&logging.Logger{FieldLogger: lr})
	defer attached.Close() //nolint:errcheck

	_, err = attached.AttachLocalRelay(ctx, "unix", sock)
	require.NoError(t, err)
	go attached.Serve(ctx)

	select {
	case <-attached.Ready():
	case <-ctx.Done():
		t.Fatal("attached client never became ready")
	}

	// sessionsSatisfied is what the fixed guard consults; it must agree that a
	// relay-only client holding its relay session wants nothing more.
	require.True(t, attached.sessionsSatisfied(),
		"a relay-only client on its relay must be satisfied, else the loop hunts for servers")

	// A satisfied client must stop re-entering discovery and wait for a session to drop.
	time.Sleep(1500 * time.Millisecond)
	require.Zero(t, strings.Count(logs.String(), "No entries found"),
		"a serving attached client must not report \"No entries found\"")
	require.Len(t, attached.AllSessions(), 1, "still exactly one session")
}

// syncBuffer is a logrus output sink the test can read while the serve
// goroutine is still writing to it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// shortSocketPath returns a path under the ~103 byte sun_path limit, which t.TempDir() can
// exceed on macOS, and skips without unix sockets.
func shortSocketPath(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("unix sockets are not supported on Windows")
	}
	dir, err := os.MkdirTemp("", "dr")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) }) //nolint:errcheck
	return filepath.Join(dir, "relay.sock")
}
