package ptyfswebdav

import (
	"bytes"
	"context"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/0magnet/sftp"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/ptyfsdocuments"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// driveTest is a drive over an sftp server that serves dir.
type driveTest struct {
	t     *testing.T
	dir   string
	url   string
	mu    sync.Mutex
	conns []net.Conn
}

func newDriveTest(t *testing.T, readOnly bool) *driveTest {
	dt := &driveTest{t: t, dir: t.TempDir()}
	pk, _ := cipher.GenerateKeyPair()
	p := ptyfsdocuments.NewProviderUnbounded()
	changed := make(chan struct{}, 4)
	p.RootsChangedNotify(func() { changed <- struct{}{} })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m := visorconfig.PtyFsMount{PK: pk, Dir: "/", RemoteRoot: filepath.ToSlash(dt.dir), ReadOnly: readOnly, Transport: "dmsg"}
	go func() {
		defer close(done)
		_ = p.RootRun(ctx, m, func() (io.ReadWriteCloser, error) { //nolint:errcheck
			client, server := net.Pipe()
			srv, err := sftp.NewServer(server)
			if err != nil {
				return nil, err
			}
			go srv.Serve() //nolint:errcheck
			dt.mu.Lock()
			dt.conns = append(dt.conns, client)
			dt.mu.Unlock()
			return client, nil
		})
	}()
	<-changed
	d := NewDrive(p, ptyfsdocuments.RootID("/"), readOnly)
	srv := httptest.NewServer(d)
	dt.url = d.URL(srv.Listener.Addr())
	t.Cleanup(func() {
		srv.Close()
		cancel()
		<-done
	})
	return dt
}

func (dt *driveTest) request(method, at, body string, headers ...string) (*http.Response, string) {
	dt.t.Helper()
	if !strings.HasPrefix(at, "http") {
		at = dt.url + at
	}
	r, err := http.NewRequest(method, at, strings.NewReader(body))
	require.NoError(dt.t, err)
	for i := 1; i < len(headers); i += 2 {
		if headers[i-1] == "Host" {
			r.Host = headers[i]
			continue
		}
		r.Header.Set(headers[i-1], headers[i])
	}
	resp, err := http.DefaultClient.Do(r)
	require.NoError(dt.t, err)
	defer resp.Body.Close() //nolint:errcheck
	b, err := io.ReadAll(resp.Body)
	require.NoError(dt.t, err)
	return resp, string(b)
}

func (dt *driveTest) status(want int, method, at, body string, headers ...string) string {
	dt.t.Helper()
	resp, b := dt.request(method, at, body, headers...)
	require.Equal(dt.t, want, resp.StatusCode, "%s %s: %s", method, at, b)
	return b
}

func (dt *driveTest) peerFileWrite(name string, b []byte) {
	dt.t.Helper()
	at := filepath.Join(dt.dir, filepath.FromSlash(name))
	require.NoError(dt.t, os.MkdirAll(filepath.Dir(at), 0o750))
	require.NoError(dt.t, os.WriteFile(at, b, 0o600))
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	r := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // test content
	for i := range b {
		b[i] = byte(r.Uint32()) //nolint:gosec // the low byte is meant
	}
	return b
}

func TestDriveReadsAndWrites(t *testing.T) {
	dt := newDriveTest(t, false)
	big := randomBytes(5<<20 + 17)
	dt.peerFileWrite("sub/big.bin", big)

	list := dt.status(http.StatusMultiStatus, "PROPFIND", "/sub", "", "Depth", "1")
	require.Contains(t, list, "/sub/big.bin")
	require.Contains(t, list, strconv.Itoa(len(big)))

	require.True(t, dt.status(http.StatusOK, "GET", "/sub/big.bin", "") == string(big), "the download differs")
	require.True(t, dt.status(http.StatusPartialContent, "GET", "/sub/big.bin", "", "Range", "bytes=1000000-1999999") == string(big[1000000:2000000]))

	dt.status(http.StatusCreated, "PUT", "/up ä.bin", string(big))
	got, err := os.ReadFile(filepath.Join(dt.dir, "up ä.bin"))
	require.NoError(t, err)
	require.True(t, bytes.Equal(big, got), "the upload differs")
	dt.status(http.StatusCreated, "PUT", "/up%20%C3%A4.bin", "short")
	got, err = os.ReadFile(filepath.Join(dt.dir, "up ä.bin"))
	require.NoError(t, err)
	require.Equal(t, "short", string(got))

	dt.status(http.StatusCreated, "MKCOL", "/new", "")
	dt.status(http.StatusMethodNotAllowed, "MKCOL", "/new", "")
	dt.status(http.StatusConflict, "MKCOL", "/none/new", "")
	dt.status(http.StatusCreated, "MOVE", "/sub/big.bin", "", "Destination", dt.url+"/new/moved.bin")
	require.NoFileExists(t, filepath.Join(dt.dir, "sub", "big.bin"))
	require.FileExists(t, filepath.Join(dt.dir, "new", "moved.bin"))
	dt.status(http.StatusCreated, "COPY", "/new", "", "Destination", dt.url+"/copied")
	got, err = os.ReadFile(filepath.Join(dt.dir, "copied", "moved.bin"))
	require.NoError(t, err)
	require.True(t, bytes.Equal(big, got), "the copy differs")
	dt.status(http.StatusNoContent, "DELETE", "/new", "")
	require.NoDirExists(t, filepath.Join(dt.dir, "new"))
	dt.status(http.StatusNotFound, "DELETE", "/new", "")
	dt.status(http.StatusNotFound, "GET", "/new/moved.bin", "")
}

// A listing answers for its files without asking the peer again, and what
// changes through the drive shows at once.
func TestDriveListingAnswersForItsFiles(t *testing.T) {
	dt := newDriveTest(t, false)
	dt.peerFileWrite("a.txt", []byte("a"))
	dt.status(http.StatusMultiStatus, "PROPFIND", "", "", "Depth", "1")

	require.NoError(t, os.Remove(filepath.Join(dt.dir, "a.txt")))
	dt.peerFileWrite("later.txt", []byte("b"))
	dt.status(http.StatusMultiStatus, "PROPFIND", "/a.txt", "", "Depth", "0")
	dt.status(http.StatusNotFound, "PROPFIND", "/later.txt", "", "Depth", "0")

	dt.status(http.StatusCreated, "PUT", "/mine.txt", "mine")
	list := dt.status(http.StatusMultiStatus, "PROPFIND", "", "", "Depth", "1")
	require.Contains(t, list, "/mine.txt")
	require.Contains(t, list, "/later.txt")
	require.NotContains(t, list, "/a.txt")
	dt.status(http.StatusCreated, "MOVE", "/mine.txt", "", "Destination", dt.url+"/yours.txt")
	dt.status(http.StatusNotFound, "PROPFIND", "/mine.txt", "", "Depth", "0")
	dt.status(http.StatusMultiStatus, "PROPFIND", "/yours.txt", "", "Depth", "0")
}

// A folder the peer may not list is refused, and its parent still lists it.
func TestDriveListingRefused(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder that refuses its owner")
	}
	dt := newDriveTest(t, false)
	closed := filepath.Join(dt.dir, "closed")
	require.NoError(t, os.Mkdir(closed, 0o000))
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) }) //nolint:errcheck,gosec
	require.Contains(t, dt.status(http.StatusMultiStatus, "PROPFIND", "", "", "Depth", "1"), "/closed/")
	dt.status(http.StatusMultiStatus, "PROPFIND", "/closed", "", "Depth", "0")
	dt.status(http.StatusForbidden, "PROPFIND", "/closed", "", "Depth", "1")
}

// Windows may write to a file it locked without naming the lock.
func TestDriveLocksRefuseNothing(t *testing.T) {
	dt := newDriveTest(t, false)
	const lockInfo = `<?xml version="1.0"?><D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype><D:owner><D:href>PC\user</D:href></D:owner></D:lockinfo>`
	dt.status(http.StatusCreated, "PUT", "/a.zip", "")
	resp, body := dt.request("LOCK", "/a.zip", lockInfo, "Timeout", "Second-3600")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	token := resp.Header.Get("Lock-Token")
	require.Contains(t, body, strings.Trim(token, "<>"))

	dt.status(http.StatusCreated, "PUT", "/a.zip", "without the lock")
	dt.status(http.StatusCreated, "PUT", "/a.zip", "another lock", "If", "(<opaquelocktoken:other>)")
	dt.status(http.StatusCreated, "PUT", "/a.zip", "another host", "If", "<http://other/a.zip> ("+token+")")
	dt.status(http.StatusCreated, "PUT", "/a.zip", "content", "If", "("+token+")")
	require.Equal(t, "content", dt.status(http.StatusOK, "GET", "/a.zip", ""))

	dt.status(http.StatusOK, "LOCK", "/a.zip", "", "If", "("+token+")", "Timeout", "Second-60")
	dt.status(http.StatusOK, "LOCK", "/a.zip", lockInfo)
	dt.status(http.StatusNoContent, "UNLOCK", "/a.zip", "", "Lock-Token", token)
	dt.status(http.StatusConflict, "UNLOCK", "/a.zip", "", "Lock-Token", token)
	dt.status(http.StatusPreconditionFailed, "LOCK", "/a.zip", "", "If", "("+token+")")
	dt.status(http.StatusNoContent, "DELETE", "/a.zip", "")
}

func TestDriveWindowsTimes(t *testing.T) {
	dt := newDriveTest(t, false)
	dt.peerFileWrite("a.txt", []byte("a"))
	patch := func(space, name string) string {
		return `<?xml version="1.0"?><D:propertyupdate xmlns:D="DAV:" xmlns:Z="` + space + `"><D:set><D:prop><Z:Win32FileAttributes>00000020</Z:Win32FileAttributes><Z:` + name + `>Fri, 01 May 2026 10:20:30 GMT</Z:` + name + `></D:prop></D:set></D:propertyupdate>`
	}
	b := dt.status(http.StatusMultiStatus, "PROPPATCH", "/a.txt", patch("urn:schemas-microsoft-com:", "Win32LastModifiedTime"))
	require.Contains(t, b, "200 OK")
	fi, err := os.Stat(filepath.Join(dt.dir, "a.txt"))
	require.NoError(t, err)
	require.True(t, fi.ModTime().Equal(time.Date(2026, 5, 1, 10, 20, 30, 0, time.UTC)), fi.ModTime())
	b = dt.status(http.StatusMultiStatus, "PROPPATCH", "/a.txt", patch("urn:other", "Color"))
	require.Contains(t, b, "403 Forbidden")
}

func TestDriveRefusesOthers(t *testing.T) {
	dt := newDriveTest(t, false)
	dt.peerFileWrite("a.txt", []byte("a"))
	top := dt.url[:strings.LastIndex(dt.url, "/")]
	dt.status(http.StatusOK, "GET", "/a.txt", "")
	dt.status(http.StatusForbidden, "GET", "/a.txt", "", "Host", "evil.example")
	dt.status(http.StatusForbidden, "GET", "/a.txt", "", "Origin", "https://evil.example")
	dt.status(http.StatusForbidden, "GET", "/a.txt", "", "Sec-Fetch-Site", "cross-site")
	dt.status(http.StatusNotFound, "GET", top+"/a.txt", "")
	dt.status(http.StatusNotFound, "GET", top+"/wrong/a.txt", "")
	dt.status(http.StatusNotFound, "PROPFIND", top+"/wrong", "", "Depth", "1")
	dt.status(http.StatusForbidden, "PROPFIND", "", "", "Depth", "infinity")
	dt.status(http.StatusForbidden, "PROPFIND", "", "")
	require.NotContains(t, dt.status(http.StatusMultiStatus, "PROPFIND", top+"/", "", "Depth", "1"), dt.url[len(top)+1:])

	for _, addr := range []string{":0", "0.0.0.0:0", "192.168.1.2:0"} {
		_, err := Listen(addr)
		require.Error(t, err, addr)
	}
}

func TestDriveReadOnly(t *testing.T) {
	dt := newDriveTest(t, true)
	dt.peerFileWrite("a.txt", []byte("a"))
	resp, _ := dt.request("OPTIONS", "", "")
	require.Equal(t, "1", resp.Header.Get("DAV"))
	require.Equal(t, "a", dt.status(http.StatusOK, "GET", "/a.txt", ""))
	for _, method := range []string{"PUT", "DELETE", "MKCOL", "MOVE", "COPY", "PROPPATCH", "LOCK"} {
		dt.status(http.StatusForbidden, method, "/a.txt", "x", "Destination", dt.url+"/b.txt")
	}
	require.FileExists(t, filepath.Join(dt.dir, "a.txt"))
}

// A download goes on over a new session when the first one drops.
func TestDriveDownloadSurvivesReconnect(t *testing.T) {
	dt := newDriveTest(t, false)
	big := randomBytes(24 << 20)
	dt.peerFileWrite("big.bin", big)
	resp, err := http.Get(dt.url + "/big.bin")
	require.NoError(t, err)
	defer resp.Body.Close() //nolint:errcheck
	got := make([]byte, 1<<20)
	_, err = io.ReadFull(resp.Body, got)
	require.NoError(t, err)
	dt.mu.Lock()
	require.Len(t, dt.conns, 1)
	require.NoError(t, dt.conns[0].Close())
	dt.mu.Unlock()
	rest, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.True(t, bytes.Equal(big, append(got, rest...)), "the download differs")
}
