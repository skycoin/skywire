package visor

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// ptyFsMountsFake records the mounts the visor runs. Each run fails failures
// times, then blocks until its ctx ends.
type ptyFsMountsFake struct {
	mu       sync.Mutex
	failures int
	calls    map[string]int
	live     map[string]bool
}

func (f *ptyFsMountsFake) run(ctx context.Context, m visorconfig.PtyFsMount, _ func() (net.Conn, error)) error {
	f.mu.Lock()
	f.calls[m.Dir]++
	if f.calls[m.Dir] <= f.failures {
		f.mu.Unlock()
		return errors.New("peer unreachable")
	}
	f.live[m.Dir] = true
	f.mu.Unlock()
	<-ctx.Done()
	f.mu.Lock()
	f.live[m.Dir] = false
	f.mu.Unlock()
	return nil
}

func (f *ptyFsMountsFake) state(dir string) (int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[dir], f.live[dir]
}

func ptyFsMountsOnDisk(t *testing.T, path string) []visorconfig.PtyFsMount {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	var c struct {
		PtyFsMounts []visorconfig.PtyFsMount `json:"pty_fs_mounts"`
	}
	require.NoError(t, json.Unmarshal(b, &c))
	return c.PtyFsMounts
}

// A saved mount is retried until it mounts, a live edit starts and stops
// mounts, and the list is written to the config.
func TestPtyFsMounts(t *testing.T) {
	old := ptyFsMountRetryMin
	ptyFsMountRetryMin = 10 * time.Millisecond
	t.Cleanup(func() { ptyFsMountRetryMin = old })

	conf, path := newTestConfig(t)
	pk, _ := cipher.GenerateKeyPair()
	a := visorconfig.PtyFsMount{PK: pk, Dir: ptyFsMountTestDir("a"), RemoteRoot: "/srv"}
	conf.PtyFsMounts = []visorconfig.PtyFsMount{a}
	fake := &ptyFsMountsFake{failures: 2, calls: map[string]int{}, live: map[string]bool{}}
	v := &Visor{conf: conf, log: logging.MustGetLogger("test"), initLock: new(sync.RWMutex), opts: Options{PtyFsMountRun: fake.run}}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, initPtyFsMounts(ctx, v, logging.MustGetLogger("test")))
	require.Eventually(t, func() bool { _, live := fake.state(ptyFsMountTestDir("a")); return live }, 5*time.Second, 5*time.Millisecond)
	calls, _ := fake.state(ptyFsMountTestDir("a"))
	require.Equal(t, 3, calls, "two failures, then mounted")

	api := ptyWhitelistOverRPC(t, v)
	b := visorconfig.PtyFsMount{PK: pk, Dir: ptyFsMountTestDir("b"), ReadOnly: true, Transport: visorconfig.PtyFsMountTransportSkynet}
	raw, err := json.Marshal([]visorconfig.PtyFsMount{a, b})
	require.NoError(t, err)
	_, err = api.SetConfigFields(map[string]json.RawMessage{"pty_fs_mounts": raw})
	require.NoError(t, err)
	require.Eventually(t, func() bool { _, live := fake.state(ptyFsMountTestDir("b")); return live }, 5*time.Second, 5*time.Millisecond)
	calls, live := fake.state(ptyFsMountTestDir("a"))
	require.Equal(t, 3, calls, "an unchanged mount is left running")
	require.True(t, live)
	require.Equal(t, []visorconfig.PtyFsMount{a, b}, ptyFsMountsOnDisk(t, path))

	rc, err := api.GetRuntimeConfig()
	require.NoError(t, err)
	require.Contains(t, string(rc), `"pty_fs_mounts"`)

	_, err = api.SetConfigFields(map[string]json.RawMessage{"pty_fs_mounts": json.RawMessage(`[]`)})
	require.NoError(t, err)
	for _, dir := range []string{ptyFsMountTestDir("a"), ptyFsMountTestDir("b")} {
		_, live := fake.state(dir)
		require.False(t, live, dir)
	}
	require.Empty(t, ptyFsMountsOnDisk(t, path))

	for _, bad := range []string{
		`[{"dir":"/mnt/c"}]`,
		`[{"pk":"` + pk.Hex() + `","dir":"/mnt/c","transport":"tcp"}]`,
		`[{"pk":"` + pk.Hex() + `","dir":"/mnt/c"},{"pk":"` + pk.Hex() + `","dir":"/mnt/c/"}]`,
	} {
		_, err = api.SetConfigFields(map[string]json.RawMessage{"pty_fs_mounts": json.RawMessage(bad)})
		require.Error(t, err, bad)
	}
	require.Empty(t, ptyFsMountsOnDisk(t, path))
}

// With no runner a saved mount can only be removed.
func TestPtyFsMountsNoRunner(t *testing.T) {
	conf, path := newTestConfig(t)
	v := &Visor{conf: conf, log: logging.MustGetLogger("test"), initLock: new(sync.RWMutex)}
	require.NoError(t, initPtyFsMounts(context.Background(), v, logging.MustGetLogger("test")))
	pk, _ := cipher.GenerateKeyPair()
	m := []visorconfig.PtyFsMount{{PK: pk, Dir: ptyFsMountTestDir("a")}}
	require.ErrorIs(t, v.ptyFsMountsSet(m), visorapi.ErrPtyFsMountsNotKept)
	require.Empty(t, ptyFsMountsOnDisk(t, path))

	m = append(m, visorconfig.PtyFsMount{PK: pk, Dir: ptyFsMountTestDir("b")})
	require.NoError(t, conf.PtyFsMountsUpdate(m))
	require.NoError(t, v.ptyFsMountsSet(m[1:]))
	require.Equal(t, m[1:], ptyFsMountsOnDisk(t, path))
}

// A bare name, as the hypervisor UI may send, is saved as the absolute path
// filepath.Abs gives it on the visor, as the CLI does.
func TestPtyFsMountsRelativeDir(t *testing.T) {
	conf, path := newTestConfig(t)
	v := &Visor{conf: conf, log: logging.MustGetLogger("test"), initLock: new(sync.RWMutex), opts: Options{PtyFsMountRun: (&ptyFsMountsFake{}).run}}
	pk, _ := cipher.GenerateKeyPair()
	require.NoError(t, v.ptyFsMountsSet([]visorconfig.PtyFsMount{{PK: pk, Dir: "pc"}}))
	want, err := filepath.Abs("pc")
	require.NoError(t, err)
	require.Equal(t, []visorconfig.PtyFsMount{{PK: pk, Dir: want}}, ptyFsMountsOnDisk(t, path))
}

// ptyFsMountTestDir is an absolute mount dir on this OS: /mnt/name, or
// C:\mnt\name on windows, where a path needs a drive to be absolute.
func ptyFsMountTestDir(name string) string {
	if runtime.GOOS == "windows" {
		return `C:\mnt\` + name
	}
	return "/mnt/" + name
}

// A saved skynet mount dials as the visor starts, before the transport
// module is up: that must be an error the mount retries, not a panic.
func TestPtyFsMountSkynetDialBeforeTransports(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	v := &Visor{}
	_, err := v.dialPortSkynet(context.Background(), pk, 22)
	require.Error(t, err)
	require.Error(t, v.ensureFastTransport(pk))
}

// A skynet dial makes a missing transport within its time bound, and a failure must say why
// and that the bound ran out.
func TestSkynetDialTransportWithinBound(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	d := skywireDialer{ensureTransport: func(ctx context.Context, _ cipher.PubKey) error {
		<-ctx.Done()
		return errors.New("stcpr: connection refused")
	}}
	start := time.Now()
	_, err := dialConnWithin(context.Background(), 50*time.Millisecond, func(ctx context.Context) (net.Conn, error) {
		return d.DialStream(ctx, pk, 22)
	})
	require.Less(t, time.Since(start), 5*time.Second)
	require.ErrorContains(t, err, "dial timed out after 50ms")
	require.ErrorContains(t, err, "stcpr: connection refused")
}

type routedConn struct {
	net.Conn
	routed bool
}

func (c routedConn) Routed() bool { return c.routed }

func TestSkynetConnRouted(t *testing.T) {
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() }) //nolint:errcheck
	require.True(t, skynetConnRouted(&connCancel{Conn: routedConn{Conn: a, routed: true}, cancel: func() {}}))
	require.False(t, skynetConnRouted(&connCancel{Conn: routedConn{Conn: a}, cancel: func() {}}))
	require.False(t, skynetConnRouted(a), "a conn that does not say is direct")
}

// A mount that is removed from the list is unmounted after it stops.
func TestPtyFsMountsClearOnRemove(t *testing.T) {
	conf, _ := newTestConfig(t)
	pk, _ := cipher.GenerateKeyPair()
	a := visorconfig.PtyFsMount{PK: pk, Dir: ptyFsMountTestDir("clear")}
	fake := &ptyFsMountsFake{calls: map[string]int{}, live: map[string]bool{}}
	var mu sync.Mutex
	var cleared []string
	v := &Visor{conf: conf, log: logging.MustGetLogger("test"), initLock: new(sync.RWMutex), opts: Options{
		PtyFsMountRun: fake.run,
		PtyFsMountClear: func(dir string) error {
			mu.Lock()
			defer mu.Unlock()
			cleared = append(cleared, dir)
			return nil
		},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, initPtyFsMounts(ctx, v, logging.MustGetLogger("test")))
	require.NoError(t, v.ptyFsMountsSet([]visorconfig.PtyFsMount{a}))
	require.Eventually(t, func() bool { _, live := fake.state(a.Dir); return live }, 5*time.Second, 5*time.Millisecond)
	a2 := a
	a2.ReadOnly = true
	require.NoError(t, v.ptyFsMountsSet([]visorconfig.PtyFsMount{a2}))
	mu.Lock()
	require.Equal(t, []string{a.Dir}, cleared, "a replaced mount is unmounted before the new one starts")
	mu.Unlock()
	require.NoError(t, v.ptyFsMountsSet(nil))
	mu.Lock()
	require.Equal(t, []string{a.Dir, a.Dir}, cleared)
	mu.Unlock()
}
