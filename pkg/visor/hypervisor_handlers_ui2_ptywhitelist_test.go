package visor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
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
	v.opts.PtyFsMountRun = (&ptyFsMountsFake{}).run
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

	// Where the visor keeps no mounts, saved ones can only be removed.
	v.opts.PtyFsMountRun = nil
	form = url.Values{"pk": {pk.Hex()}, "dir": {"new"}}
	_, body = ui2HX(t, http.MethodPost, base+"/pty-fs-mounts/add", "application/x-www-form-urlencoded", form.Encode())
	require.Contains(t, body, "cannot keep mounts")
	require.Len(t, ptyFsMountsOnDisk(t, path), 2)

	for _, dir := range []string{peerDir, pcDir} {
		form = url.Values{"dir": {dir}}
		_, body = ui2HX(t, http.MethodPost, base+"/pty-fs-mounts/rm", "application/x-www-form-urlencoded", form.Encode())
		require.Contains(t, body, "Mount removed.")
	}
	require.Empty(t, ptyFsMountsOnDisk(t, path))
}

// TestUI2PtyFsMountsEdit replaces a saved mount in place from the terminal
// tab, unmounts the old one, and refuses a dir another mount uses.
func TestUI2PtyFsMountsEdit(t *testing.T) {
	v, path, _ := newPtyWhitelistVisor(t)
	base := newUI2FakeServer(t, &ui2PtyWhitelistAPI{v: v})

	fake := &ptyFsMountsFake{calls: map[string]int{}, live: map[string]bool{}}
	var mu sync.Mutex
	var cleared []string
	v.initLock = new(sync.RWMutex)
	v.opts.PtyFsMountRun = fake.run
	v.opts.PtyFsMountClear = func(dir string) error {
		mu.Lock()
		defer mu.Unlock()
		cleared = append(cleared, dir)
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, initPtyFsMounts(ctx, v, logging.MustGetLogger("test")))

	pk, _ := cipher.GenerateKeyPair()
	pk2, _ := cipher.GenerateKeyPair()
	a, b, c := ptyFsMountTestDir("ea"), ptyFsMountTestDir("eb"), ptyFsMountTestDir("ec")
	for _, d := range []string{a, b} {
		form := url.Values{"pk": {pk.Hex()}, "dir": {d}}
		_, body := ui2HX(t, http.MethodPost, base+"/pty-fs-mounts/add", "application/x-www-form-urlencoded", form.Encode())
		require.Contains(t, body, "Mount saved.")
	}
	require.Eventually(t, func() bool { _, live := fake.state(a); return live }, 5*time.Second, 5*time.Millisecond)

	_, body := ui2HX(t, http.MethodPost, base+"/pty-fs-mounts/edit-open", "application/x-www-form-urlencoded", url.Values{"dir": {a}}.Encode())
	require.Contains(t, body, `name="old_dir"`)
	require.Contains(t, body, `value="`+pk.Hex()+`"`)

	_, body = ui2HX(t, http.MethodPost, base+"/pty-fs-mounts/edit-cancel", "application/x-www-form-urlencoded", "")
	require.NotContains(t, body, `name="old_dir"`)
	require.Equal(t, []visorconfig.PtyFsMount{{PK: pk, Dir: a}, {PK: pk, Dir: b}}, ptyFsMountsOnDisk(t, path))

	form := url.Values{"old_dir": {a}, "pk": {pk2.Hex()}, "dir": {c}, "remote_root": {"/srv"}, "read_only": {"1"}, "local_user": {"alice"}}
	_, body = ui2HX(t, http.MethodPost, base+"/pty-fs-mounts/edit", "application/x-www-form-urlencoded", form.Encode())
	require.Contains(t, body, "Mount updated.")
	require.Equal(t, []visorconfig.PtyFsMount{
		{PK: pk2, Dir: c, RemoteRoot: "/srv", ReadOnly: true, LocalUser: "alice"},
		{PK: pk, Dir: b},
	}, ptyFsMountsOnDisk(t, path), "replaced in place")
	mu.Lock()
	require.Equal(t, []string{a}, cleared, "the old mount is unmounted")
	mu.Unlock()
	_, live := fake.state(a)
	require.False(t, live)
	require.Eventually(t, func() bool { _, live := fake.state(c); return live }, 5*time.Second, 5*time.Millisecond)

	form = url.Values{"old_dir": {c}, "pk": {pk.Hex()}, "dir": {b}}
	_, body = ui2HX(t, http.MethodPost, base+"/pty-fs-mounts/edit", "application/x-www-form-urlencoded", form.Encode())
	require.Contains(t, body, `class="show err"`)
	require.Contains(t, body, "Another saved mount already uses that local directory.")
	require.Equal(t, pk2, ptyFsMountsOnDisk(t, path)[0].PK, "a refused edit changes nothing")
	_, live = fake.state(c)
	require.True(t, live)
}
