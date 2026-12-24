package visor

import (
	"net"
	"net/rpc"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func newKnownTestHV(dir string) *Hypervisor {
	hv := &Hypervisor{
		c:            visorconfig.HypervisorConfig{DBPath: filepath.Join(dir, "users.db")},
		remoteVisors: map[cipher.PubKey]Conn{},
		mu:           new(sync.RWMutex),
		logger:       logging.MustGetLogger("test"),
		summaryCache: map[cipher.PubKey]cachedSummary{},
	}
	hv.loadKnownVisors()
	return hv
}

func TestKnownVisorsSurviveRestart(t *testing.T) {
	dir := t.TempDir()
	pk, _ := cipher.GenerateKeyPair()
	seen := time.Now().Add(-time.Hour).UTC()

	hv := newKnownTestHV(dir)
	sum := knownVisorSummary(knownVisor{PK: pk, Hostname: "site-a", PublicIP: "203.0.113.7", Version: "v1.3.107"})
	hv.summaryCache[pk] = cachedSummary{sum: sum, seenAt: seen}
	hv.saveKnownVisors()

	hv2 := newKnownTestHV(dir)
	entries := hv2.offlineKnownEntries(nil)
	require.Len(t, entries, 1)
	e := entries[0]
	require.Equal(t, pk, e.PK)
	require.False(t, e.Online)
	require.Equal(t, "site-a", e.Hostname)
	require.Equal(t, "203.0.113.7", e.PublicIP)
	require.Equal(t, "v1.3.107", e.Version)
	require.NotNil(t, e.LastSeenAt)
	require.WithinDuration(t, seen, *e.LastSeenAt, time.Minute)

	require.Empty(t, hv2.offlineKnownEntries(map[cipher.PubKey]bool{pk: true}))

	summaries := hv2.snapshotKnownVisors()
	require.Len(t, summaries, 1)
}

func TestForgetVisor(t *testing.T) {
	dir := t.TempDir()
	offline, _ := cipher.GenerateKeyPair()
	online, _ := cipher.GenerateKeyPair()

	hv := newKnownTestHV(dir)
	for _, pk := range []cipher.PubKey{offline, online} {
		hv.summaryCache[pk] = cachedSummary{sum: knownVisorSummary(knownVisor{PK: pk}), seenAt: time.Now()}
	}
	hv.remoteVisors[online] = Conn{}
	hv.saveKnownVisors()

	require.Error(t, hv.ForgetVisor(online))
	require.NoError(t, hv.ForgetVisor(offline))
	require.Error(t, hv.ForgetVisor(offline))

	hv2 := newKnownTestHV(dir)
	_, ok := hv2.summaryCache[offline]
	require.False(t, ok)
	_, ok = hv2.summaryCache[online]
	require.True(t, ok)
}

func TestForgetVisorOverRPC(t *testing.T) {
	hv := newKnownTestHV(t.TempDir())
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	for _, pk := range []cipher.PubKey{a, b} {
		hv.summaryCache[pk] = cachedSummary{sum: knownVisorSummary(knownVisor{PK: pk}), seenAt: time.Now().Add(-time.Hour)}
	}
	v := &Visor{conf: &visorconfig.V1{Common: &visorconfig.Common{}}, opts: Options{NoCSRF: true}, hvInstance: hv}
	hv.visor = v

	srv := rpc.NewServer()
	require.NoError(t, srv.RegisterName(visorapi.RPCPrefix, &RPC{visor: v, log: logging.New()}))
	sc, cc := net.Pipe()
	go srv.ServeConn(sc)
	api := visorapi.NewRPCClient(nil, cc, visorapi.RPCPrefix, 30*time.Second)
	require.NoError(t, api.HVForgetVisor(a))
	require.Error(t, api.HVForgetVisor(a))

	require.NoError(t, api.HVForgetVisor(b))
	require.Empty(t, hv.offlineKnownEntries(nil))
}

// hostnameAPI is an attached visor that only answers Summary.
type hostnameAPI struct {
	visorapi.API
	pk      cipher.PubKey
	queries atomic.Int32
}

func (a *hostnameAPI) Summary() (*visorapi.Summary, error) {
	a.queries.Add(1)
	return knownVisorSummary(knownVisor{PK: a.pk, Hostname: "fresh"}), nil
}

func TestVisorHostnamesOverRPC(t *testing.T) {
	hv := newKnownTestHV(t.TempDir())
	hv.enabled = true
	self, _ := cipher.GenerateKeyPair()
	offline, _ := cipher.GenerateKeyPair()
	fresh, _ := cipher.GenerateKeyPair()
	for pk, hostname := range map[cipher.PubKey]string{self: "me", offline: "prod02"} {
		hv.summaryCache[pk] = cachedSummary{sum: knownVisorSummary(knownVisor{PK: pk, Hostname: hostname}), seenAt: time.Now()}
	}
	attached := &hostnameAPI{pk: fresh}
	hv.remoteVisors[fresh] = Conn{API: attached}
	v := &Visor{conf: &visorconfig.V1{Common: &visorconfig.Common{PK: self}}, hvInstance: hv}

	srv := rpc.NewServer()
	require.NoError(t, srv.RegisterName(visorapi.RPCPrefix, &RPC{visor: v, log: logging.New()}))
	sc, cc := net.Pipe()
	go srv.ServeConn(sc)
	api := visorapi.NewRPCClient(nil, cc, visorapi.RPCPrefix, 30*time.Second)
	for range 2 {
		got, err := api.HVVisorHostnames()
		require.NoError(t, err)
		require.ElementsMatch(t, []visorapi.VisorHostname{{PK: offline, Hostname: "prod02"}, {PK: fresh, Hostname: "fresh"}}, got)
	}
	require.EqualValues(t, 1, attached.queries.Load(), "a visor with a known hostname is not asked again")
}
