package visor

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// ui2PtyWhitelistAPI answers the pty whitelist calls from a real visor.
type ui2PtyWhitelistAPI struct {
	visorapi.API
	v *Visor
}

func (a *ui2PtyWhitelistAPI) PtyWhitelist() (*visorapi.PtyWhitelist, error) {
	return a.v.PtyWhitelist()
}

func (a *ui2PtyWhitelistAPI) GetRuntimeConfig() ([]byte, error) { return a.v.GetRuntimeConfig() }

func (a *ui2PtyWhitelistAPI) SetConfigFields(f map[string]json.RawMessage) ([]visorapi.ConfigFieldChange, error) {
	return a.v.SetConfigFields(f)
}

func (a *ui2PtyWhitelistAPI) PtyWhitelistEdit(op string, pks []cipher.PubKey) (*visorapi.PtyWhitelist, error) {
	return a.v.PtyWhitelistEdit(op, pks)
}

// TestUI2PtyWhitelist lists, adds and removes keys from the terminal tab.
// Implicit keys are listed whole with no remove button.
func TestUI2PtyWhitelist(t *testing.T) {
	v, path, hv := newPtyWhitelistVisor(t)
	base := newUI2FakeServer(t, &ui2PtyWhitelistAPI{v: v})

	code, body := ui2Do(t, ui2Req(t, http.MethodGet, base+"/terminal", "", ""))
	require.Equal(t, http.StatusOK, code, body)
	require.Contains(t, body, `id="pty-whitelist"`)
	require.Contains(t, body, hv.Hex(), "the hypervisor is listed whole")
	require.Contains(t, body, v.conf.PK.Hex())
	require.Contains(t, body, "hypervisor config")
	require.NotContains(t, body, `hx-confirm`, "implicit keys have no remove button")

	a, _ := cipher.GenerateKeyPair()
	form := url.Values{"pk": {a.Hex()}}
	code, body = ui2HX(t, http.MethodPost, base+"/pty-whitelist/add", "application/x-www-form-urlencoded", form.Encode())
	require.Equal(t, http.StatusOK, code, body)
	require.Contains(t, body, a.Hex())
	require.Contains(t, body, "Key added.")
	require.Contains(t, body, `hx-confirm="Remove this key`, "a whitelisted key can be removed after a confirm")
	require.Equal(t, []cipher.PubKey{a}, ptyWhitelistOnDisk(t, path))
	require.True(t, ptyWhitelistAllowed(t, v, a))

	form.Set("pk", hv.Hex())
	_, body = ui2HX(t, http.MethodPost, base+"/pty-whitelist/rm", "application/x-www-form-urlencoded", form.Encode())
	require.Contains(t, body, `class="show err"`)
	require.Contains(t, body, "hv rm")
	require.True(t, ptyWhitelistAllowed(t, v, hv))

	form.Set("pk", a.Hex())
	_, body = ui2HX(t, http.MethodPost, base+"/pty-whitelist/rm", "application/x-www-form-urlencoded", form.Encode())
	require.Contains(t, body, "Key removed.")
	require.NotContains(t, body, a.Hex())
	require.False(t, ptyWhitelistAllowed(t, v, a))
	require.Empty(t, ptyWhitelistOnDisk(t, path))

	form.Set("pk", "nope")
	_, body = ui2HX(t, http.MethodPost, base+"/pty-whitelist/add", "application/x-www-form-urlencoded", form.Encode())
	require.Contains(t, body, `class="show err"`)
}

// TestUI2PtyFsMounts adds and removes a saved mount from the terminal tab.
func TestUI2PtyFsMounts(t *testing.T) {
	v, path, _ := newPtyWhitelistVisor(t)
	base := newUI2FakeServer(t, &ui2PtyWhitelistAPI{v: v})

	code, body := ui2Do(t, ui2Req(t, http.MethodGet, base+"/terminal", "", ""))
	require.Equal(t, http.StatusOK, code, body)
	require.Contains(t, body, `id="pty-fs-mounts"`)
	require.Contains(t, body, `name="local_user"`)
	require.Contains(t, body, "No saved mounts.")

	pk, _ := cipher.GenerateKeyPair()
	peerDir := ptyFsMountTestDir("peer")
	form := url.Values{"pk": {pk.Hex()}, "dir": {peerDir + string(filepath.Separator)}, "remote_root": {"/srv"}, "read_only": {"1"}, "local_user": {" alice "}}
	code, body = ui2HX(t, http.MethodPost, base+"/pty-fs-mounts/add", "application/x-www-form-urlencoded", form.Encode())
	require.Equal(t, http.StatusOK, code, body)
	require.Contains(t, body, "Mount saved.")
	require.Contains(t, body, pk.Hex())
	require.Contains(t, body, peerDir)
	require.Contains(t, body, ">alice</span>")
	require.Equal(t, []visorconfig.PtyFsMount{{PK: pk, Dir: peerDir, RemoteRoot: "/srv", ReadOnly: true, LocalUser: "alice"}}, ptyFsMountsOnDisk(t, path))

	form = url.Values{"pk": {pk.Hex()}, "dir": {"  "}}
	_, body = ui2HX(t, http.MethodPost, base+"/pty-fs-mounts/add", "application/x-www-form-urlencoded", form.Encode())
	require.Contains(t, body, `class="show err"`)

	// A bare name is resolved on the visor, as the CLI resolves its own.
	form = url.Values{"pk": {pk.Hex()}, "dir": {"pc"}}
	_, body = ui2HX(t, http.MethodPost, base+"/pty-fs-mounts/add", "application/x-www-form-urlencoded", form.Encode())
	require.Contains(t, body, "Mount saved.")
	pcDir, err := filepath.Abs("pc")
	require.NoError(t, err)
	require.Contains(t, body, pcDir)
	require.Equal(t, []visorconfig.PtyFsMount{
		{PK: pk, Dir: peerDir, RemoteRoot: "/srv", ReadOnly: true, LocalUser: "alice"},
		{PK: pk, Dir: pcDir},
	}, ptyFsMountsOnDisk(t, path))

	for _, dir := range []string{peerDir, pcDir} {
		form = url.Values{"dir": {dir}}
		_, body = ui2HX(t, http.MethodPost, base+"/pty-fs-mounts/rm", "application/x-www-form-urlencoded", form.Encode())
		require.Contains(t, body, "Mount removed.")
	}
	require.Empty(t, ptyFsMountsOnDisk(t, path))
}
