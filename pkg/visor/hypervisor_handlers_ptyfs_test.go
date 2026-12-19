package visor

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/ptyfsdocuments"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// TestPtyFsRoutes saves a mount through the API, as the Android app does,
// and works its files through the document routes, served from a local
// sftp server in place of the peer.
func TestPtyFsRoutes(t *testing.T) {
	conf, _ := newTestConfig(t)
	docs := ptyfsdocuments.NewProvider()
	mountRun := func(ctx context.Context, m visorconfig.PtyFsMount, _ func() (net.Conn, error)) error {
		return docs.RootRun(ctx, m, func() (io.ReadWriteCloser, error) {
			client, server := net.Pipe()
			srv, err := sftp.NewServer(server)
			if err != nil {
				return nil, err
			}
			go srv.Serve() //nolint:errcheck
			return client, nil
		})
	}
	v := &Visor{conf: conf, log: logging.MustGetLogger("test"), initLock: new(sync.RWMutex),
		opts: Options{NoCSRF: true, PtyFsMountRun: mountRun, PtyFsDocuments: docs}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, initPtyFsMounts(ctx, v, logging.MustGetLogger("test")))

	pk := conf.PK
	hv := &Hypervisor{
		c:        visorconfig.HypervisorConfig{PK: pk},
		visor:    v,
		mu:       new(sync.RWMutex),
		selfConn: Conn{API: v},
	}
	r := httputil.NewRouter()
	hv.ptyFsRoutes(r)
	srv := httptest.NewServer(r)
	defer srv.Close()

	do := func(method, path, body string, out any) int {
		req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		require.NoError(t, err)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close() //nolint:errcheck,gosec
		b, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		if out != nil && resp.StatusCode == http.StatusOK {
			if raw, ok := out.(*[]byte); ok {
				*raw = b
			} else {
				require.NoError(t, json.Unmarshal(b, out), string(b))
			}
		}
		return resp.StatusCode
	}
	q := url.QueryEscape

	remote := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(remote, "a.txt"), []byte("hello world"), 0o600))
	peer, _ := cipher.GenerateKeyPair()
	dir := ptyFsMountTestDir("peer")
	mounts := "/visors/" + pk.Hex() + "/pty-fs/mounts"
	body := string(mustJSON(t, map[string]any{"pk": peer.Hex(), "dir": dir, "remote_root": filepath.ToSlash(remote), "transport": "auto"}))
	require.Equal(t, http.StatusOK, do(http.MethodPost, mounts, body, nil))

	var roots ptyFsRoots
	require.Eventually(t, func() bool {
		return do(http.MethodGet, "/pty-fs/roots", "", &roots) == http.StatusOK && len(roots.Roots) == 1
	}, 5*time.Second, 10*time.Millisecond)
	top := roots.Roots[0].DocumentID

	var saved []ptyFsMountState
	require.Equal(t, http.StatusOK, do(http.MethodGet, mounts, "", &saved))
	require.Len(t, saved, 1)
	require.True(t, saved[0].Served)
	require.Empty(t, saved[0].Transport, "auto is saved as empty")

	var kids []ptyFsDocument
	require.Equal(t, http.StatusOK, do(http.MethodGet, "/pty-fs/children?id="+q(top), "", &kids))
	require.Len(t, kids, 1)
	require.Equal(t, "a.txt", kids[0].Name)
	require.Equal(t, int64(11), kids[0].Size)

	var opened ptyFsOpenReply
	require.Equal(t, http.StatusOK, do(http.MethodPost, "/pty-fs/files", `{"id":"`+kids[0].ID+`","mode":"rw"}`, &opened))
	require.Equal(t, int64(11), opened.Size)
	file := "/pty-fs/files/" + strconv.FormatUint(opened.File, 10)
	var got []byte
	require.Equal(t, http.StatusOK, do(http.MethodGet, file+"?offset=6&length=100", "", &got))
	require.Equal(t, "world", string(got))
	require.Equal(t, http.StatusOK, do(http.MethodPut, file+"?offset=11", "!", nil))
	var size ptyFsSizeReply
	require.Equal(t, http.StatusOK, do(http.MethodGet, file+"/size", "", &size))
	require.Equal(t, int64(12), size.Size)
	require.Equal(t, http.StatusOK, do(http.MethodPost, file+"/sync", "", nil))
	require.Equal(t, http.StatusOK, do(http.MethodDelete, file, "", nil))
	require.Equal(t, http.StatusNotFound, do(http.MethodDelete, file, "", nil))
	b, err := os.ReadFile(filepath.Join(remote, "a.txt")) //nolint:gosec
	require.NoError(t, err)
	require.Equal(t, "hello world!", string(b))

	// A file larger than one block reads back whole, block by block.
	big := make([]byte, 3<<20+5)
	_, err = rand.Read(big)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(remote, "big.bin"), big, 0o600))
	require.Equal(t, http.StatusOK, do(http.MethodPost, "/pty-fs/files", `{"id":"`+top+`big.bin","mode":"r"}`, &opened))
	file = "/pty-fs/files/" + strconv.FormatUint(opened.File, 10)
	var whole []byte
	for off := 0; ; off += 1 << 20 {
		var block []byte
		require.Equal(t, http.StatusOK, do(http.MethodGet, file+"?offset="+strconv.Itoa(off)+"&length=1048576", "", &block))
		whole = append(whole, block...)
		if len(block) < 1<<20 {
			break
		}
	}
	require.Equal(t, big, whole)
	require.Equal(t, http.StatusOK, do(http.MethodDelete, file, "", nil))

	var made ptyFsDocumentIDReply
	require.Equal(t, http.StatusOK, do(http.MethodPost, "/pty-fs/create", `{"parent_id":"`+top+`","name":"sub","dir":true}`, &made))
	require.Equal(t, http.StatusConflict, do(http.MethodPost, "/pty-fs/create", `{"parent_id":"`+top+`","name":"sub","dir":true}`, nil))
	var child bool
	require.Equal(t, http.StatusOK, do(http.MethodGet, "/pty-fs/child?parent_id="+q(top)+"&id="+q(made.ID), "", &child))
	require.True(t, child)
	var renamed ptyFsDocumentIDReply
	require.Equal(t, http.StatusOK, do(http.MethodPost, "/pty-fs/rename", `{"id":"`+made.ID+`","name":"sub2"}`, &renamed))
	var d ptyFsDocument
	require.Equal(t, http.StatusOK, do(http.MethodGet, "/pty-fs/document?id="+q(renamed.ID), "", &d))
	require.True(t, d.Dir)
	require.Equal(t, http.StatusOK, do(http.MethodPost, "/pty-fs/delete", `{"id":"`+renamed.ID+`"}`, nil))
	require.Equal(t, http.StatusNotFound, do(http.MethodGet, "/pty-fs/document?id="+q(renamed.ID), "", nil))

	require.Equal(t, http.StatusOK, do(http.MethodDelete, mounts+"?dir="+q(dir), "", nil))
	require.Eventually(t, func() bool {
		return do(http.MethodGet, "/pty-fs/roots", "", &roots) == http.StatusOK && len(roots.Roots) == 0
	}, 5*time.Second, 10*time.Millisecond)
	require.Equal(t, uint64(2), roots.Generation)
	require.Equal(t, http.StatusNotFound, do(http.MethodDelete, mounts+"?dir="+q(dir), "", nil))
}

// Without a document provider the document routes answer 503.
func TestPtyFsRoutesNoDocuments(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	hv := &Hypervisor{c: visorconfig.HypervisorConfig{PK: pk}, visor: &Visor{}, mu: new(sync.RWMutex)}
	r := httputil.NewRouter()
	hv.ptyFsRoutes(r)
	srv := httptest.NewServer(r)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/pty-fs/roots") //nolint:noctx
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)

	resp, err = http.Get(srv.URL + "/pty-fs/status") //nolint:noctx
	require.NoError(t, err)
	var st ptyFsStatus
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&st))
	require.NoError(t, resp.Body.Close())
	require.False(t, st.Documents)
	require.Equal(t, "skywire cli pty whitelist add "+pk.Hex(), st.WhitelistCommand)
}

func mustJSON(t *testing.T, v any) []byte {
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}
