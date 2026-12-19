package visor

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// TestPtyWhitelistPhone: with hypervisor_rpc_restricted a hypervisor may
// drive the visor, but only a key in pty.whitelist gets the shell and files.
func TestPtyWhitelistPhone(t *testing.T) {
	v, path, hv := newPtyWhitelistVisor(t)
	v.conf.HypervisorRPCRestricted = true
	v.ptyWhitelist = newPtyWhitelist(v.conf, v.peerWhitelist)
	wl := v.ptyWhitelist // the pty host keeps this one from start
	allowed := func(pk cipher.PubKey) bool {
		ok, err := wl.Get(pk)
		require.NoError(t, err)
		return ok
	}
	a, _ := cipher.GenerateKeyPair()
	vouched, _ := cipher.GenerateKeyPair()
	require.NoError(t, v.AddPtyWhitelist([]cipher.PubKey{vouched}))

	require.True(t, ptyWhitelistAllowed(t, v, hv), "the hypervisor keeps RPC access")
	require.False(t, allowed(hv), "a hypervisor gets no shell")
	require.False(t, allowed(vouched), "a key a hypervisor vouched for gets no shell")
	require.False(t, allowed(v.conf.PK), "the visor dialing itself gets no shell")

	got, err := v.PtyWhitelist()
	require.NoError(t, err)
	require.Empty(t, got.Entries)

	// A key the user adds is allowed at once, a hypervisor too, and both can be removed.
	got, err = v.PtyWhitelistEdit("add", []cipher.PubKey{a, hv})
	require.NoError(t, err)
	require.Len(t, got.Entries, 2)
	for _, e := range got.Entries {
		require.False(t, e.Implicit)
		require.Equal(t, []visorapi.PtyWhitelistSource{visorapi.PtyWhitelistSourceConfig}, e.Sources)
	}
	require.True(t, allowed(a))
	require.True(t, allowed(hv))

	_, err = v.PtyWhitelistEdit("rm", []cipher.PubKey{a, hv})
	require.NoError(t, err)
	require.False(t, allowed(a))
	require.False(t, allowed(hv))
	require.True(t, ptyWhitelistAllowed(t, v, hv), "the hypervisor still has RPC access")
	require.Empty(t, ptyWhitelistOnDisk(t, path))
}

// TestPtyWhitelistDesktop: without the flag the pty uses the shared whitelist as before.
func TestPtyWhitelistDesktop(t *testing.T) {
	v, _, hv := newPtyWhitelistVisor(t)
	ok, err := newPtyWhitelist(v.conf, v.peerWhitelist).Get(hv)
	require.NoError(t, err)
	require.True(t, ok)
}
