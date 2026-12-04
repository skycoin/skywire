package clipty

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func TestWhitelistArgsParse(t *testing.T) {
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()

	op, pks, err := whitelistArgsParse(nil)
	require.NoError(t, err)
	require.Equal(t, "ls", op)
	require.Empty(t, pks)

	op, pks, err = whitelistArgsParse([]string{"add", a.Hex(), b.Hex()})
	require.NoError(t, err)
	require.Equal(t, "add", op)
	require.Equal(t, []cipher.PubKey{a, b}, pks)

	op, _, err = whitelistArgsParse([]string{"clear"})
	require.NoError(t, err)
	require.Equal(t, "clear", op)

	for _, bad := range [][]string{{"rm"}, {"add", "nope"}, {"clear", a.Hex()}, {"ls", a.Hex()}, {"flip", a.Hex()}} {
		_, _, err = whitelistArgsParse(bad)
		require.Error(t, err, bad)
	}
}

// Every key is printed whole, and implicit ones say where they come from.
func TestWhitelistRender(t *testing.T) {
	self, _ := cipher.GenerateKeyPair()
	hv, _ := cipher.GenerateKeyPair()
	a, _ := cipher.GenerateKeyPair()
	out := whitelistRender(&visorapi.PtyWhitelist{
		Whitelist: []cipher.PubKey{a},
		Entries: []visorapi.PtyWhitelistEntry{
			{PK: self, Sources: []visorapi.PtyWhitelistSource{visorapi.PtyWhitelistSourceVisor}, Implicit: true},
			{PK: hv, Sources: []visorapi.PtyWhitelistSource{visorapi.PtyWhitelistSourceHypervisor}, Implicit: true},
			{PK: a, Sources: []visorapi.PtyWhitelistSource{visorapi.PtyWhitelistSourceConfig}},
		},
	})
	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Equal(t, []string{
		self.Hex() + "  implicit (visor)",
		hv.Hex() + "  implicit (hypervisor)",
		a.Hex(),
	}, lines)

	out = whitelistRender(&visorapi.PtyWhitelist{})
	require.Contains(t, out, "pty.whitelist is empty")
}

func TestWhitelistCmdRegistered(t *testing.T) {
	c, _, err := RootCmd.Find([]string{"whitelist"})
	require.NoError(t, err)
	require.Same(t, whitelistCmd, c)
}
