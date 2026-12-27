// Package clidmsg cmd/skywire-cli/commands/dmsg/dmsg_fixes_test.go c4-vis-cli
package clidmsg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
)

func curlTestFetch(t *testing.T, out string, handler http.HandlerFunc) error {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	oldOut, oldReplace, oldTries := curlOutput, curlReplace, curlTries
	t.Cleanup(func() { curlOutput, curlReplace, curlTries = oldOut, oldReplace, oldTries })
	curlOutput, curlReplace, curlTries = out, true, 2
	return curlFetch(context.Background(), logging.MustGetLogger("test"), srv.Client(), srv.URL)
}

func TestCurlFailureKeepsOldFile(t *testing.T) {
	out := filepath.Join(t.TempDir(), "f")
	for name, handler := range map[string]http.HandlerFunc{
		"status": func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "gone", http.StatusNotFound) },
		"short body": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte("part")) //nolint:errcheck
		},
	} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(out, []byte("old"), 0o600))
			require.Error(t, curlTestFetch(t, out, handler))
			got, err := os.ReadFile(out) //nolint:gosec
			require.NoError(t, err)
			require.Equal(t, "old", string(got))
			left, err := os.ReadDir(filepath.Dir(out))
			require.NoError(t, err)
			require.Len(t, left, 1)
		})
	}
}

func TestCurlRetryStartsOver(t *testing.T) {
	out := filepath.Join(t.TempDir(), "f")
	var calls atomic.Int32
	require.NoError(t, curlTestFetch(t, out, func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Content-Length", "100")
		}
		_, _ = w.Write([]byte("body")) //nolint:errcheck
	}))
	got, err := os.ReadFile(out) //nolint:gosec
	require.NoError(t, err)
	require.Equal(t, "body", string(got))
}

func TestDmsgStartWithin(t *testing.T) {
	hang := func(ctx context.Context) (*dmsg.Client, func(), error) {
		<-ctx.Done()
		return nil, nil, ctx.Err()
	}
	_, _, err := dmsgStartWithin(context.Background(), 10*time.Millisecond, hang)
	require.ErrorContains(t, err, "no dmsg connection")

	var clientCtx context.Context
	_, stop, err := dmsgStartWithin(context.Background(), 20*time.Millisecond, func(ctx context.Context) (*dmsg.Client, func(), error) {
		clientCtx = ctx
		return nil, func() {}, nil
	})
	require.NoError(t, err)
	time.Sleep(50 * time.Millisecond)
	require.NoError(t, clientCtx.Err(), "the start limit ended a running client")
	stop()
	require.Error(t, clientCtx.Err())
}

func TestCatTimeoutDefaults(t *testing.T) {
	require.Equal(t, 60*time.Second, catTimeout)
	require.Equal(t, 5*time.Minute, catListenTimeout)
}

// catTestRun splices conn with stdin in an in-process run and returns stdout.
func catTestRun(t *testing.T, conn net.Conn, stdin io.Reader) string {
	t.Helper()
	var out bytes.Buffer
	c := &cobra.Command{Use: "x", RunE: func(*cobra.Command, []string) error { return spliceStdio(conn) }}
	done := make(chan int, 1)
	go func() { done <- cmdutil.Run(context.Background(), c, nil, stdin, &out, io.Discard) }()
	select {
	case code := <-done:
		require.Zero(t, code)
	case <-time.After(5 * time.Second):
		t.Fatal("cat did not end")
	}
	return out.String()
}

func TestCatSplice(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close() //nolint:errcheck
	t.Run("reply after stdin ends", func(t *testing.T) {
		go func() {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			b, _ := io.ReadAll(c)                              //nolint:errcheck
			_, _ = c.Write([]byte(strings.ToUpper(string(b)))) //nolint:errcheck
			_ = c.Close()                                      //nolint:errcheck
		}()
		conn, err := net.Dial("tcp", ln.Addr().String())
		require.NoError(t, err)
		require.Equal(t, "HELLO", catTestRun(t, conn, strings.NewReader("hello")))
	})
	t.Run("late reply on a stream", func(t *testing.T) {
		here, there := net.Pipe() // has no CloseWrite, like a dmsg stream
		go func() {
			_, _ = there.Read(make([]byte, 5)) //nolint:errcheck
			time.Sleep(200 * time.Millisecond)
			_, _ = there.Write([]byte("late")) //nolint:errcheck
			_ = there.Close()                  //nolint:errcheck
		}()
		require.Equal(t, "late", catTestRun(t, here, strings.NewReader("hello")))
	})
	t.Run("silent peer on a stream", func(t *testing.T) {
		defer func(wait time.Duration) { catReplyWait = wait }(catReplyWait)
		catReplyWait = 100 * time.Millisecond
		here, there := net.Pipe()
		go func() { _, _ = io.Copy(io.Discard, there) }() //nolint:errcheck
		require.Empty(t, catTestRun(t, here, strings.NewReader("hello")))
	})
	t.Run("peer closes while stdin waits", func(t *testing.T) {
		stdin, w := io.Pipe()
		defer w.Close() //nolint:errcheck
		here, there := net.Pipe()
		go func() {
			_, _ = there.Write([]byte("bye")) //nolint:errcheck
			_ = there.Close()                 //nolint:errcheck
		}()
		require.Equal(t, "bye", catTestRun(t, here, stdin))
	})
}

// addrConn is a conn with a remote address and a count of writes.
type addrConn struct {
	net.Conn
	remote net.Addr
	in     io.Reader
	writes int
}

func (c *addrConn) RemoteAddr() net.Addr       { return c.remote }
func (c *addrConn) Read(b []byte) (int, error) { return c.in.Read(b) }
func (c *addrConn) Close() error               { return nil }
func (c *addrConn) Write(b []byte) (int, error) {
	c.writes++
	return len(b), nil
}

func TestChatSenderIsTheConnection(t *testing.T) {
	peer, _ := cipher.GenerateKeyPair()
	other, _ := cipher.GenerateKeyPair()
	payload, err := json.Marshal(outgoingChatMsg{SenderPK: other.String(), Message: "hi"})
	require.NoError(t, err)
	frame := append([]byte{0, 0, 0, byte(len(payload))}, payload...) //nolint:gosec // under 256 bytes
	out := make(chan incomingChatMsg, 1)
	readInbound(context.Background(), &addrConn{remote: dmsg.Addr{PK: peer, Port: 1}, in: bytes.NewReader(frame)},
		logging.MustGetLogger("test"), out)
	require.Equal(t, peer.String(), (<-out).SenderPK)

	c := &addrConn{}
	require.NoError(t, writeFrame(c, payload))
	require.Equal(t, 1, c.writes)
}

func TestPtyPortParse(t *testing.T) {
	for _, bad := range []string{"", "x", "0", "70000", "-1"} {
		_, err := ptyPortParse(bad)
		require.Error(t, err, bad)
	}
	port, err := ptyPortParse("22")
	require.NoError(t, err)
	require.EqualValues(t, 22, port)
}

// TestIperfRTTManyProbes sends more probes than the old sample buffer held.
func TestIperfRTTManyProbes(t *testing.T) {
	here, there := net.Pipe()
	defer there.Close()                          //nolint:errcheck
	go func() { _, _ = io.Copy(there, there) }() //nolint:errcheck
	done := make(chan struct{})
	go func() {
		defer close(done)
		c := &cobra.Command{Use: "x", Run: func(*cobra.Command, []string) {
			runIperfRTT(context.Background(), here, 500*time.Millisecond, 50000)
		}}
		cmdutil.Run(context.Background(), c, nil, strings.NewReader(""), io.Discard, io.Discard)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal(errors.New("rtt run did not end"))
	}
}
