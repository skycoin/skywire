package visor

import (
	"encoding/json"
	"net"
	"os"
	"testing"
	"time"

	rpc "github.com/0magnet/gobrpc"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// newPtyWhitelistVisor is a visor with a file backed config, one configured
// hypervisor and the peer whitelist the pty host is given at start.
func newPtyWhitelistVisor(t *testing.T) (*Visor, string, cipher.PubKey) {
	t.Helper()
	conf, path := newTestConfig(t)
	hv, _ := cipher.GenerateKeyPair()
	conf.Hypervisors = []cipher.PubKey{hv}
	v := &Visor{conf: conf, log: logging.MustGetLogger("test")}
	v.peerWhitelist = newPeerWhitelist(conf)
	return v, path, hv
}

// ptyWhitelistOverRPC serves v's RPC and returns the client the CLI uses.
func ptyWhitelistOverRPC(t *testing.T, v *Visor) visorapi.API {
	t.Helper()
	srv := rpc.NewServer()
	require.NoError(t, registerVisorRPC(srv, visorapi.RPCPrefix, &RPC{visor: v, log: logging.New()}))
	sc, cc := net.Pipe()
	go srv.ServeConn(sc)
	t.Cleanup(func() { _ = cc.Close() }) //nolint:errcheck
	return visorapi.NewRPCClient(nil, cc, visorapi.RPCPrefix, 30*time.Second)
}

// ptyWhitelistAllowed is the pty host's per connection check: Host.authorize
// calls Get on this same whitelist (init_dmsg.go hands it v.peerWhitelist).
func ptyWhitelistAllowed(t *testing.T, v *Visor, pk cipher.PubKey) bool {
	t.Helper()
	ok, err := v.peerWhitelist.Get(pk)
	require.NoError(t, err)
	return ok
}

// ptyWhitelistOnDisk reads pty.whitelist back from the config file.
func ptyWhitelistOnDisk(t *testing.T, path string) []cipher.PubKey {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	var c struct {
		Pty struct {
			Whitelist []cipher.PubKey `json:"whitelist"`
		} `json:"pty"`
	}
	require.NoError(t, json.Unmarshal(b, &c))
	return c.Pty.Whitelist
}

func TestPtyWhitelistAddRmClearLs(t *testing.T) {
	v, path, hv := newPtyWhitelistVisor(t)
	api := ptyWhitelistOverRPC(t, v)
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	require.False(t, ptyWhitelistAllowed(t, v, a))

	wl, err := api.PtyWhitelistEdit("add", []cipher.PubKey{a, b, a})
	require.NoError(t, err)
	require.Equal(t, []cipher.PubKey{a, b}, wl.Whitelist)
	require.True(t, ptyWhitelistAllowed(t, v, a), "an added key is allowed with no restart")
	require.True(t, ptyWhitelistAllowed(t, v, b))
	require.Equal(t, []cipher.PubKey{a, b}, ptyWhitelistOnDisk(t, path))

	wl, err = api.PtyWhitelist()
	require.NoError(t, err)
	require.Len(t, wl.Entries, 4)
	self := ptyWhitelistEntryOf(wl, v.conf.PK)
	require.True(t, self.Implicit)
	require.Equal(t, []visorapi.PtyWhitelistSource{visorapi.PtyWhitelistSourceVisor}, self.Sources)
	h := ptyWhitelistEntryOf(wl, hv)
	require.True(t, h.Implicit)
	require.Equal(t, []visorapi.PtyWhitelistSource{visorapi.PtyWhitelistSourceHypervisor}, h.Sources)
	require.False(t, ptyWhitelistEntryOf(wl, a).Implicit)

	wl, err = api.PtyWhitelistEdit("rm", []cipher.PubKey{a})
	require.NoError(t, err)
	require.Equal(t, []cipher.PubKey{b}, wl.Whitelist)
	require.False(t, ptyWhitelistAllowed(t, v, a), "a removed key is refused on its next connection")
	require.True(t, ptyWhitelistAllowed(t, v, b))
	require.Equal(t, []cipher.PubKey{b}, ptyWhitelistOnDisk(t, path))

	wl, err = api.PtyWhitelistEdit("clear", nil)
	require.NoError(t, err)
	require.Empty(t, wl.Whitelist)
	require.False(t, ptyWhitelistAllowed(t, v, b))
	require.Empty(t, ptyWhitelistOnDisk(t, path))
	require.True(t, ptyWhitelistAllowed(t, v, hv), "clear leaves the hypervisor alone")
	require.True(t, ptyWhitelistAllowed(t, v, v.conf.PK), "clear leaves the visor's own key alone")
	require.NotNil(t, ptyWhitelistEntryOf(wl, hv), "ls still lists the hypervisor")

	_, err = api.PtyWhitelistEdit("rm", nil)
	require.Error(t, err)
	_, err = api.PtyWhitelistEdit("flip", []cipher.PubKey{a})
	require.Error(t, err)
}

// A configured hypervisor and the visor's own key are implicit: rm refuses
// them, says how to remove a hypervisor, and changes nothing.
func TestPtyWhitelistImplicitKeysKept(t *testing.T) {
	v, path, hv := newPtyWhitelistVisor(t)
	api := ptyWhitelistOverRPC(t, v)
	a, _ := cipher.GenerateKeyPair()
	_, err := api.PtyWhitelistEdit("add", []cipher.PubKey{a, hv})
	require.NoError(t, err)

	wl, err := api.PtyWhitelist()
	require.NoError(t, err)
	e := ptyWhitelistEntryOf(wl, hv)
	require.True(t, e.Implicit, "a hypervisor in pty.whitelist stays implicit")
	require.ElementsMatch(t, []visorapi.PtyWhitelistSource{visorapi.PtyWhitelistSourceHypervisor, visorapi.PtyWhitelistSourceConfig}, e.Sources)

	_, err = api.PtyWhitelistEdit("rm", []cipher.PubKey{a, hv})
	require.ErrorContains(t, err, "hv rm "+hv.Hex())
	require.Equal(t, []cipher.PubKey{a, hv}, ptyWhitelistOnDisk(t, path), "a refused rm changes nothing")
	require.True(t, ptyWhitelistAllowed(t, v, a))

	_, err = api.PtyWhitelistEdit("rm", []cipher.PubKey{v.conf.PK})
	require.ErrorContains(t, err, "own key")
	require.True(t, ptyWhitelistAllowed(t, v, v.conf.PK))

	// A key a connected hypervisor vouched for is implicit too.
	sh, _ := cipher.GenerateKeyPair()
	require.NoError(t, v.AddPtyWhitelist([]cipher.PubKey{sh}))
	wl, err = api.PtyWhitelist()
	require.NoError(t, err)
	require.Equal(t, []visorapi.PtyWhitelistSource{visorapi.PtyWhitelistSourceTransitive}, ptyWhitelistEntryOf(wl, sh).Sources)
	_, err = api.PtyWhitelistEdit("rm", []cipher.PubKey{sh})
	require.ErrorContains(t, err, "connected hypervisor")
	require.True(t, ptyWhitelistAllowed(t, v, sh))
}

// The edit persists like any other config change: a visor started from the
// written file trusts the same keys.
func TestPtyWhitelistConfigRoundTrip(t *testing.T) {
	v, path, hv := newPtyWhitelistVisor(t)
	a, _ := cipher.GenerateKeyPair()
	_, err := v.PtyWhitelistEdit("add", []cipher.PubKey{a})
	require.NoError(t, err)

	b, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	var reread visorconfig.V1
	require.NoError(t, json.Unmarshal(b, &reread))
	require.Equal(t, []cipher.PubKey{a}, reread.Pty.Whitelist)
	reread.Hypervisors = []cipher.PubKey{hv}
	reread.Common = v.conf.Common
	restarted := newPeerWhitelist(&reread)
	ok, err := restarted.Get(a)
	require.NoError(t, err)
	require.True(t, ok)
}

func TestPtyWhitelistNeedsPtyBlock(t *testing.T) {
	v, _, _ := newPtyWhitelistVisor(t)
	v.conf.Pty = nil
	_, err := v.PtyWhitelistEdit("add", []cipher.PubKey{v.conf.PK})
	require.ErrorIs(t, err, errPtyNotConfigured)
}
