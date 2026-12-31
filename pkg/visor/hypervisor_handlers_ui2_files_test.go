//go:build !mobile

// Package visor pkg/visor/hypervisor_handlers_ui2_files_test.go c3-vis-core
package visor

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/0magnet/sftp"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func filesTestClient(t *testing.T) *sftp.Client {
	t.Helper()
	served, conn := net.Pipe()
	go func() { _ = pty.NewHost(nil, nil).SftpServeOwn(context.Background(), served, "") }() //nolint:errcheck
	client, err := sftp.NewClientPipe(conn, conn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() }) //nolint:errcheck
	return client
}

func TestUI2FilesApply(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix paths")
	}
	client, dir := filesTestClient(t), filepath.ToSlash(t.TempDir())
	outside := filepath.Join(t.TempDir(), "kept")
	require.NoError(t, os.WriteFile(outside, []byte("kept"), 0o600))

	require.NoError(t, ui2FilesApply(client, "mkdir", dir, "new ", ""))
	require.ErrorIs(t, ui2FilesApply(client, "mkdir", dir, "new", ""), errUI2FilesTaken)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "new", "a"), []byte("a"), 0o600))
	require.NoError(t, os.Symlink(filepath.Dir(outside), filepath.Join(dir, "new", "link")))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "b"), []byte("b"), 0o600))

	require.ErrorIs(t, ui2FilesApply(client, "rename", dir, "new", "b"), errUI2FilesTaken)
	require.NoError(t, ui2FilesApply(client, "rename", dir, "new", "old"))
	for _, name := range []string{"", ".", "..", "../x", "a/b"} {
		require.ErrorIs(t, ui2FilesApply(client, "delete", dir, name, ""), errUI2FilesName, name)
		require.ErrorIs(t, ui2FilesApply(client, "rename", dir, "b", name), errUI2FilesName, name)
	}
	require.ErrorIs(t, ui2FilesApply(client, "delete", "relative", "b", ""), errUI2FilesName)

	// A link in a deleted folder goes, and what it leads to stays.
	require.NoError(t, ui2FilesApply(client, "delete", dir, "old", ""))
	require.NoDirExists(t, filepath.Join(dir, "old"))
	require.FileExists(t, outside)
}

// A log file can grow between the header and the content.
func TestUI2FilesSend(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix paths")
	}
	client, at := filesTestClient(t), filepath.Join(t.TempDir(), "a")
	content := bytes.Repeat([]byte("0123456789abcdef"), 20000)
	require.NoError(t, os.WriteFile(at, content, 0o600))
	for _, size := range []int{1, 32768, 100000, len(content) - 1, len(content)} {
		file, err := client.Open(at)
		require.NoError(t, err)
		var sent bytes.Buffer
		require.NoError(t, ui2FilesSend(&sent, file, int64(size)))
		require.True(t, bytes.Equal(content[:size], sent.Bytes()), size)
		require.NoError(t, file.Close())
	}
	file, err := client.Open(at)
	require.NoError(t, err)
	defer file.Close() //nolint:errcheck
	require.ErrorIs(t, ui2FilesSend(failingWriter{}, file, int64(len(content))), io.ErrClosedPipe)
}

// failingWriter is a browser that went away.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestUI2FilesWrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix paths")
	}
	client, dir := filesTestClient(t), filepath.ToSlash(t.TempDir())
	at := filepath.Join(dir, "a")
	content := func() string {
		b, err := os.ReadFile(at) //nolint:gosec // a test file
		require.NoError(t, err)
		return string(b)
	}
	large := strings.Repeat("x", 300_000)
	require.NoError(t, ui2FilesWrite(client, dir, "a", false, strings.NewReader(large)))
	require.Equal(t, large, content())
	require.NoError(t, os.Chmod(at, 0o640)) //nolint:gosec
	require.ErrorIs(t, ui2FilesWrite(client, dir, "a", false, strings.NewReader("two")), errUI2FilesTaken)

	// An upload that breaks off leaves the file as it was, and nothing beside it.
	broken := io.MultiReader(strings.NewReader("half"), iotest.ErrReader(errors.New("cut off")))
	require.ErrorContains(t, ui2FilesWrite(client, dir, "a", true, broken), "cut off")
	require.Equal(t, large, content())
	found, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, found, 1)

	require.NoError(t, ui2FilesWrite(client, dir, "a", true, strings.NewReader("two")))
	require.Equal(t, "two", content())
	stat, err := os.Stat(at)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o640), stat.Mode().Perm())
	require.ErrorIs(t, ui2FilesWrite(client, dir, "../a", true, strings.NewReader("")), errUI2FilesName)
}

// TestUI2FilesPages goes through the routes of a hypervisor for its own visor.
func TestUI2FilesPages(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix paths")
	}
	pk, sk := cipher.GenerateKeyPair()
	hv := &Hypervisor{c: visorconfig.HypervisorConfig{PK: pk, SK: sk}, logger: logging.MustGetLogger("test"), mu: new(sync.RWMutex)}
	hv.selfConn.Addr.PK = pk
	hv.visor = &Visor{dmsgPty: pty.NewHost(nil, nil)}
	token, err := newCSRFToken()
	require.NoError(t, err)
	dir := filepath.ToSlash(t.TempDir())
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sub", "<b>.txt"), []byte("content"), 0o600))

	serve := func(f http.HandlerFunc, r *http.Request, op string) *httptest.ResponseRecorder {
		r.SetPathValue("pk", pk.Hex())
		r.SetPathValue("op", op)
		r.Header.Set(CSRFHeaderName, token)
		w := httptest.NewRecorder()
		f(w, r)
		return w
	}
	query := func(at string) string { return "/?" + url.Values{"path": {at}}.Encode() }
	post := func(op, name string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(url.Values{"path": {dir}, "name": {name}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return serve(hv.ui2FilesEdit(), r, op)
	}

	page := post("list", "").Body.String()
	require.Contains(t, page, "sub")
	require.Contains(t, post("mkdir", "made").Body.String(), "Folder created.")
	require.Contains(t, post("rename-open", "made").Body.String(), `name="to" value="made"`)
	require.Contains(t, post("delete", "made").Body.String(), "Deleted.")
	require.Equal(t, http.StatusNotFound, post("other", "made").Code)
	require.Len(t, hv.fileSessions.open, 1)

	places := serve(hv.withCtx(hv.ui2VisorCtx, hv.ui2FilesPlaces), httptest.NewRequest(http.MethodGet, query(dir), nil), "").Body.String()
	require.Contains(t, places, "Start folder")
	require.Contains(t, places, `hx-trigger="refresh"`, "the list does not load itself again")

	w := serve(hv.ui2FilesDownload, httptest.NewRequest(http.MethodGet, query(dir+"/sub/<b>.txt"), nil), "")
	require.Equal(t, "content", w.Body.String())
	require.Contains(t, w.Header().Get("Content-Disposition"), "attachment")
	require.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))

	w = serve(hv.ui2FilesDownload, httptest.NewRequest(http.MethodGet, query(dir+"/sub"), nil), "")
	archive, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	require.NoError(t, err)
	var names []string
	for _, file := range archive.File {
		names = append(names, file.Name)
	}
	require.Equal(t, []string{"sub/", "sub/<b>.txt"}, names)

	// The picked entries of a folder come as one zip, and only names in it are taken.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.log"), []byte("aaa"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "left.log"), []byte("l"), 0o600))
	require.NoError(t, os.Symlink("a.log", filepath.Join(dir, "link")))
	pick := func(names ...string) *httptest.ResponseRecorder {
		return serve(hv.ui2FilesDownload, httptest.NewRequest(http.MethodGet, "/?"+url.Values{"path": {dir}, "name": names}.Encode(), nil), "")
	}
	w = pick("sub", "a.log", "link", "gone")
	archive, err = zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	require.NoError(t, err)
	names = nil
	for _, file := range archive.File {
		names = append(names, strings.TrimPrefix(file.Name, filepath.Base(dir)+"/"))
	}
	require.Equal(t, []string{"sub/", "sub/<b>.txt", "a.log", "NOT-INCLUDED.txt"}, names)
	for _, name := range []string{"../x", "..", "a/b"} {
		require.Equal(t, http.StatusBadRequest, pick("a.log", name).Code, name)
	}

	// The order is kept for the next folder in a cookie.
	pages := hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, ctx *httpCtx) {
		hv.render(w, r, ui2.FilesSection(hv.ui2FilesOf(r, ctx, dir, "")))
	})
	bySize := httptest.NewRequest(http.MethodGet, query(dir), nil)
	bySize.Header.Set("Cookie", ui2FilesSortCookie+"=-size")
	list := serve(pages, bySize, "").Body.String()
	require.Less(t, strings.Index(list, `value="a.log"`), strings.Index(list, `value="left.log"`))
	list = serve(pages, httptest.NewRequest(http.MethodGet, query(dir)+"&sort=size", nil), "").Body.String()
	require.Greater(t, strings.Index(list, `value="a.log"`), strings.Index(list, `value="left.log"`))

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	require.NoError(t, form.WriteField("path", dir))
	for _, name := range []string{"one", "two"} {
		part, err := form.CreateFormFile("file", name)
		require.NoError(t, err)
		_, err = part.Write([]byte(name))
		require.NoError(t, err)
	}
	require.NoError(t, form.Close())
	r := httptest.NewRequest(http.MethodPost, "/", &body)
	r.Header.Set("Content-Type", form.FormDataContentType())
	require.Contains(t, serve(hv.ui2FilesUpload, r, "").Body.String(), "2 uploaded.")
	require.FileExists(t, filepath.Join(dir, "two"))

	require.Contains(t, post("list", "").Body.String(), "two")
	require.NotContains(t, page, "<b>.txt")
}

// The web server limits a whole request to seconds, and a large file takes longer.
func TestUI2FilesOutlastServerTimeouts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix paths")
	}
	pk, sk := cipher.GenerateKeyPair()
	hv := &Hypervisor{c: visorconfig.HypervisorConfig{PK: pk, SK: sk}, logger: logging.MustGetLogger("test"), mu: new(sync.RWMutex)}
	hv.selfConn.Addr.PK = pk
	hv.visor = &Visor{dmsgPty: pty.NewHost(nil, nil)}
	dir := filepath.ToSlash(t.TempDir())
	const size = 32 << 20
	require.NoError(t, os.WriteFile(filepath.Join(dir, "large"), make([]byte, size), 0o600))

	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("pk", pk.Hex())
		if r.Method == http.MethodPost {
			hv.ui2FilesUpload(w, r)
			return
		}
		hv.ui2FilesDownload(w, r)
	}))
	server.Config.ReadTimeout, server.Config.WriteTimeout = 200*time.Millisecond, 200*time.Millisecond
	server.Start()
	defer server.Close()

	answer, err := http.Get(server.URL + "/?" + url.Values{"path": {dir + "/large"}}.Encode())
	require.NoError(t, err)
	defer answer.Body.Close() //nolint:errcheck
	read := 0
	for piece := make([]byte, 1<<20); ; time.Sleep(20 * time.Millisecond) {
		n, err := io.ReadFull(answer.Body, piece)
		read += n
		if read == 1<<20 {
			running := hv.fileDownloads.Of(pk, time.Now())
			require.Len(t, running, 1)
			require.Equal(t, "large", running[0].Name)
			require.EqualValues(t, size, running[0].Size)
			// The count follows the write, so the bytes can be here before it.
			require.Eventually(t, func() bool { return hv.fileDownloads.Of(pk, time.Now())[0].Sent >= int64(read) }, time.Second, time.Millisecond)
		}
		if err != nil {
			require.ErrorIs(t, err, io.EOF)
			break
		}
	}
	require.Equal(t, size, read)
	require.Eventually(t, func() bool { return len(hv.fileDownloads.Of(pk, time.Now())) == 0 }, 5*time.Second, 10*time.Millisecond)

	body, sent := io.Pipe()
	form := multipart.NewWriter(sent)
	go func() {
		_ = form.WriteField("path", dir)               //nolint:errcheck
		part, _ := form.CreateFormFile("file", "sent") //nolint:errcheck
		for range 6 {
			time.Sleep(100 * time.Millisecond)
			_, _ = part.Write([]byte("0123456789")) //nolint:errcheck
		}
		_ = sent.CloseWithError(form.Close()) //nolint:errcheck
	}()
	token, err := newCSRFToken()
	require.NoError(t, err)
	upload, err := http.NewRequest(http.MethodPost, server.URL, body)
	require.NoError(t, err)
	upload.Header.Set("Content-Type", form.FormDataContentType())
	upload.Header.Set(CSRFHeaderName, token)
	answer, err = http.DefaultClient.Do(upload)
	require.NoError(t, err)
	defer answer.Body.Close() //nolint:errcheck
	page, err := io.ReadAll(answer.Body)
	require.NoError(t, err)
	require.Contains(t, string(page), "1 uploaded.")
	uploaded, err := os.ReadFile(filepath.Join(dir, "sent")) //nolint:gosec // a test file
	require.NoError(t, err)
	require.Len(t, uploaded, 60)
}

// filesDelayConn delivers what is written to it after delay, in order.
type filesDelayConn struct {
	net.Conn
	delay   time.Duration
	pending chan filesDelayWrite
}

type filesDelayWrite struct {
	due   time.Time
	bytes []byte
}

func filesDelayConnNew(conn net.Conn, delay time.Duration) *filesDelayConn {
	c := &filesDelayConn{Conn: conn, delay: delay, pending: make(chan filesDelayWrite, 4096)}
	go func() {
		for write := range c.pending {
			time.Sleep(time.Until(write.due))
			if _, err := conn.Write(write.bytes); err != nil {
				return
			}
		}
	}()
	return c
}

func (c *filesDelayConn) Write(b []byte) (int, error) {
	c.pending <- filesDelayWrite{due: time.Now().Add(c.delay), bytes: bytes.Clone(b)}
	return len(b), nil
}

// TestUI2FilesWriteDelay uploads a form part, whose size is not known, over a slow connection.
func TestUI2FilesWriteDelay(t *testing.T) {
	const delay, blocks = 20 * time.Millisecond, 100
	served, conn := net.Pipe()
	go func() { _ = pty.NewHost(nil, nil).SftpServeOwn(context.Background(), served, "") }() //nolint:errcheck
	delayed := filesDelayConnNew(conn, delay)
	client, err := sftp.NewClientPipe(delayed, delayed, sftp.UseConcurrentWrites(true))
	require.NoError(t, err)
	defer client.Close() //nolint:errcheck

	content := bytes.Repeat([]byte("0123456789abcdef"), blocks*32<<10/16)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("file", "large")
	require.NoError(t, err)
	_, err = file.Write(content)
	require.NoError(t, err)
	require.NoError(t, form.Close())
	part, err := multipart.NewReader(&body, form.Boundary()).NextPart()
	require.NoError(t, err)

	dir := t.TempDir()
	at := filepath.ToSlash(dir)
	if runtime.GOOS == "windows" {
		at = "/" + at
	}
	started := time.Now()
	require.NoError(t, ui2FilesWrite(client, at, "large", false, part))
	elapsed := time.Since(started)
	t.Log("elapsed", elapsed)
	require.Less(t, elapsed, blocks*delay/2, "each block waited for the one before")
	written, err := os.ReadFile(filepath.Join(dir, "large")) //nolint:gosec
	require.NoError(t, err)
	require.True(t, bytes.Equal(content, written))
}

// A browser reads the answer only after it has sent the whole file.
func TestUI2FilesUploadAnswers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix paths")
	}
	pk, sk := cipher.GenerateKeyPair()
	hv := &Hypervisor{c: visorconfig.HypervisorConfig{PK: pk, SK: sk}, logger: logging.MustGetLogger("test"), mu: new(sync.RWMutex)}
	hv.selfConn.Addr.PK = pk
	hv.visor = &Visor{dmsgPty: pty.NewHost(nil, nil)}
	dir := filepath.ToSlash(t.TempDir())
	require.NoError(t, os.WriteFile(filepath.Join(dir, "taken"), []byte("old"), 0o600))
	done := make(chan struct{}, 2)
	token, err := newCSRFToken()
	require.NoError(t, err)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("pk", pk.Hex())
		hv.ui2FilesUpload(w, r)
		done <- struct{}{}
	}))
	defer server.Close()

	const size = 24 << 20
	send := func(name string, sent int) net.Conn {
		var head bytes.Buffer
		form := multipart.NewWriter(&head)
		require.NoError(t, form.WriteField("path", dir))
		_, err := form.CreateFormFile("file", name)
		require.NoError(t, err)
		tail := "\r\n--" + form.Boundary() + "--\r\n"
		conn, err := net.Dial("tcp", server.Listener.Addr().String())
		require.NoError(t, err)
		_, err = fmt.Fprintf(conn, "POST / HTTP/1.1\r\nHost: test\r\n%s: %s\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n%s",
			CSRFHeaderName, token, form.FormDataContentType(), head.Len()+size+len(tail), head.String())
		require.NoError(t, err)
		_, err = conn.Write(make([]byte, sent))
		require.NoError(t, err)
		if sent == size {
			_, err = io.WriteString(conn, tail)
			require.NoError(t, err)
		}
		return conn
	}

	conn := send("taken", size)
	answer, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	page, err := io.ReadAll(answer.Body)
	require.NoError(t, err)
	require.Contains(t, string(page), "already there")
	require.NoError(t, answer.Body.Close())
	require.NoError(t, conn.Close())
	<-done

	conn = send("canceled", size/2)
	require.NoError(t, conn.Close())
	<-done
	left, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, left, 1, "a canceled upload leaves nothing behind")
}
