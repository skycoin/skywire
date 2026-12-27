package dmsgscp

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// delayConn hands over what it reads only after a delay, as a distant peer.
type delayConn struct {
	net.Conn
	parts chan delayPart
	rest  []byte
}

type delayPart struct {
	b  []byte
	at time.Time
}

func delayConnNew(conn net.Conn, delay time.Duration) *delayConn {
	c := &delayConn{Conn: conn, parts: make(chan delayPart, 1<<16)}
	go func() {
		defer close(c.parts)
		for {
			b := make([]byte, 32<<10)
			n, err := conn.Read(b)
			if err != nil {
				return
			}
			c.parts <- delayPart{b[:n], time.Now().Add(delay)}
		}
	}()
	return c
}

func (c *delayConn) Read(b []byte) (int, error) {
	if len(c.rest) == 0 {
		p, ok := <-c.parts
		if !ok {
			return 0, net.ErrClosed
		}
		time.Sleep(time.Until(p.at))
		c.rest = p.b
	}
	n := copy(b, c.rest)
	c.rest = c.rest[n:]
	return n, nil
}

func TestTreeManySmallFilesDoNotWait(t *testing.T) {
	const delay = 50 * time.Millisecond
	remote, local := t.TempDir(), t.TempDir()
	names := make([]string, 300)
	for i := range names {
		names[i] = fmt.Sprintf("dir/%d/f%d", i%7, i)
	}
	filesWrite(t, local, names...)
	large := strings.Repeat("large", batchFileSize/5+1)
	require.NoError(t, os.WriteFile(filepath.Join(local, "dir/3/large"), []byte(large), 0o600))
	want := filesFound(t, local)

	tree, dials := treeTo(t, remote, false)
	dial := tree.Dial
	tree.Dial = func(ctx context.Context) (net.Conn, error) {
		conn, err := dial(ctx)
		if err != nil {
			return nil, err
		}
		return delayConnNew(conn, delay), nil
	}
	tree.Recursive = true
	for _, run := range []func() (TreeResult, error){
		func() (TreeResult, error) {
			return tree.Upload(context.Background(), []string{filepath.Join(local, "dir")}, "")
		},
		func() (TreeResult, error) {
			return tree.Download(context.Background(), []string{"dir"}, filepath.Join(local, "back"))
		},
	} {
		start := time.Now()
		res, err := run()
		require.NoError(t, err)
		require.Empty(t, res.Failed)
		require.Equal(t, 301, res.Files)
		require.Less(t, time.Since(start), 200*delay, "waited for the answer of each file")
	}
	require.Equal(t, 2, *dials)
	require.Equal(t, want, filesFound(t, remote))
	for i := range want {
		want[i] = strings.TrimPrefix(want[i], "dir/")
	}
	require.Equal(t, want, filesFound(t, filepath.Join(local, "back")))
	got, err := os.ReadFile(filepath.Join(local, "back/3/large")) //nolint:gosec
	require.NoError(t, err)
	require.Equal(t, large, string(got))
}

// What the host refuses in a batch must not shift the answers after it.
func TestBatchRefusals(t *testing.T) {
	remote, local := t.TempDir(), t.TempDir()
	filesWrite(t, remote, "a", "folder/", "b")
	filesWrite(t, local, "x", "way/")
	tree, _ := treeTo(t, remote, false)
	conn, err := tree.Dial(context.Background())
	require.NoError(t, err)
	c := NewClient(conn, tree.Remote)
	defer c.Close() //nolint:errcheck

	var requests []batchRequest
	add := func(q *batchRequest, err error) {
		require.NoError(t, err)
		requests = append(requests, *q)
	}
	at := func(p string) string { return filepath.Join(local, p) }
	add(c.getRequest("missing", at("no1")))
	add(c.getRequest("a", at("way")))
	add(c.getRequest("folder", at("no2")))
	add(c.getRequest("b", at("got/b")))
	add(c.putRequest(at("x"), "folder"))
	add(c.putRequest(at("x"), "../x"))
	add(c.putRequest(at("x"), "a/x"))
	add(c.mkdirRequest("a"))
	add(c.mkdirRequest("new"))
	add(c.putRequest(at("x"), "with space/x"))
	var failed []int
	require.NoError(t, c.batchRun(requests, func(i int, err error) error {
		if err != nil {
			failed = append(failed, i)
		}
		return nil
	}))
	require.Equal(t, []int{0, 1, 2, 4, 5, 6, 7}, failed)
	require.Equal(t, []string{"got/b", "way/", "x"}, filesFound(t, local))
	require.Equal(t, []string{"a", "b", "folder/", "new/", "with space/x"}, filesFound(t, remote))
	_, err = c.getRequest("a\nPUT 600 0 b", at("n"))
	require.ErrorIs(t, err, ErrInvalidName)
}

// A lost connection ends the copy with an error and leaves no partial file.
func TestTreeBatchConnectionLost(t *testing.T) {
	remote, local := t.TempDir(), t.TempDir()
	names := make([]string, 400)
	for i := range names {
		names[i] = fmt.Sprintf("dir/f%d", i)
	}
	filesWrite(t, remote, names...)
	tree, _ := treeTo(t, remote, false)
	dial := tree.Dial
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tree.Dial = func(ctx context.Context) (net.Conn, error) {
		conn, err := dial(ctx)
		return delayConnNew(conn, 20*time.Millisecond), err
	}
	tree.Recursive = true
	time.AfterFunc(50*time.Millisecond, cancel)
	_, err := tree.Download(ctx, []string{"dir"}, filepath.Join(local, "back"))
	require.Error(t, err)
	for _, p := range filesFound(t, local) {
		if strings.HasSuffix(p, "/") {
			continue // a folder nothing arrived in yet
		}
		got, err := os.ReadFile(filepath.Join(local, p)) //nolint:gosec
		require.NoError(t, err)
		require.Equal(t, strings.Replace(p, "back", "dir", 1), string(got))
	}
}
