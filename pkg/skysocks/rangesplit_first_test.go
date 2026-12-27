// Package skysocks pkg/skysocks/rangesplit_first_test.go c4-app-proxy
package skysocks

import (
	"bufio"
	"bytes"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0magnet/yamux"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/skysocks/skysettings"
)

func firstTestBody(size int) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(i*7 + i>>9)
	}
	return b
}

func firstTestGet(t *testing.T, origin http.HandlerFunc) []byte {
	t.Helper()
	srv := httptest.NewServer(origin)
	t.Cleanup(srv.Close)
	resp := socks5Get(t, newRSTestClient(t, srv.Listener.Addr().String(), 4, 1<<20), "/file")
	defer resp.Body.Close() //nolint:errcheck
	require.Equal(t, http.StatusOK, resp.StatusCode)
	got, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return got
}

// A 206 that is chunked, or that covers another range than the one asked for,
// cannot be the first chunk. The browser gets the file of its own request.
func TestRangeSplitUnusableProbeReply(t *testing.T) {
	body := firstTestBody(5 << 20)
	for name, reply := range map[string]http.HandlerFunc{
		"chunked": func(w http.ResponseWriter, r *http.Request) {
			var end int
			_, _ = fmt.Sscanf(r.Header.Get("Range"), "bytes=0-%d", &end) //nolint:errcheck
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", end, len(body)))
			w.WriteHeader(http.StatusPartialContent)
			w.(http.Flusher).Flush()              //nolint:errcheck
			_, _ = w.Write(body[: end+1 : end+1]) //nolint:errcheck
		},
		"other range": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 10-1033/%d", len(body)))
			w.Header().Set("Content-Length", "1024")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(body[10:1034]) //nolint:errcheck
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := firstTestGet(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Range") != "" {
					reply(w, r)
					return
				}
				w.Header().Set("Content-Length", fmt.Sprint(len(body)))
				_, _ = w.Write(body) //nolint:errcheck
			})
			require.True(t, bytes.Equal(body, got), "the file is damaged (%d bytes)", len(got))
		})
	}
}

// The first chunk's stream stalls half way. The rest must come over another one.
func TestRangeSplitFirstChunkStall(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	skysettings.Apply(map[string]int64{skysettings.ChunkIdleTimeout: int64(300 * time.Millisecond)})
	body := firstTestBody(5 << 20)
	var stalled atomic.Bool
	release := make(chan struct{})
	defer close(release)
	got := firstTestGet(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("Range"), "bytes=0-") && !stalled.Swap(true) {
			var end int
			_, _ = fmt.Sscanf(r.Header.Get("Range"), "bytes=0-%d", &end) //nolint:errcheck
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", end, len(body)))
			w.Header().Set("Content-Length", fmt.Sprint(end+1))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(body[:100<<10]) //nolint:errcheck
			w.(http.Flusher).Flush()       //nolint:errcheck
			<-release
			return
		}
		http.ServeContent(w, r, "f", time.Time{}, bytes.NewReader(body))
	})
	require.True(t, bytes.Equal(body, got), "the file is damaged (%d bytes)", len(got))
}

// An origin that is quiet for longer than a chunk may be is still answered.
func TestRangeSplitSlowOriginIsNotCut(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	skysettings.Apply(map[string]int64{skysettings.ChunkIdleTimeout: int64(100 * time.Millisecond)})
	got := firstTestGet(t, func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = io.WriteString(w, "one ") //nolint:errcheck
		w.(http.Flusher).Flush()         //nolint:errcheck
		time.Sleep(300 * time.Millisecond)
		_, _ = io.WriteString(w, "two") //nolint:errcheck
	})
	require.Equal(t, "one two", string(got))
}

// The browser keeps the connection after an upload and sends its next request.
func TestUploadThenNextRequest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)                                      //nolint:errcheck
		_, _ = fmt.Fprintf(w, "%s %s %d", r.Method, r.URL.Path, len(b)) //nolint:errcheck,gosec // plain text for the test
	}))
	t.Cleanup(srv.Close)
	c := rsBrowserConnect(t, newRSTestClient(t, srv.Listener.Addr().String(), 4, 1<<20))
	require.NoError(t, c.SetDeadline(time.Now().Add(10*time.Second)))
	_, err := readSocks5Reply(c)
	require.NoError(t, err)
	br := bufio.NewReader(c)
	for i := range 2 {
		body := strings.Repeat("x", 100<<10+i)
		_, err := fmt.Fprintf(c, "POST /p%d HTTP/1.1\r\nHost: example.com\r\nContent-Length: %d\r\n\r\n", i, len(body))
		require.NoError(t, err)
		time.Sleep(50 * time.Millisecond) // the body comes after the head, as from a browser
		_, err = io.WriteString(c, body)
		require.NoError(t, err)
		resp, err := http.ReadResponse(br, nil)
		require.NoError(t, err, "request %d", i)
		got, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, fmt.Sprintf("POST /p%d %d", i, len(body)), string(got))
	}
}

// Over HTTPS too, a 206 that cannot be used is fetched again as a whole.
func TestHTTPSRangeSplitUnusableProbeReply(t *testing.T) {
	body := firstTestBody(3 << 20)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 10-1033/%d", len(body)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(body[10:1034]) //nolint:errcheck
			return
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(body)))
		_, _ = w.Write(body) //nolint:errcheck
	}))
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	proxy, _, browserRoots := newHTTPSRSTestClient(t, srv.Listener.Addr().String(), roots, 4, 1<<20)
	resp := socks5GetTLS(t, proxy, "example.com", "/file", browserRoots)
	defer resp.Body.Close() //nolint:errcheck
	got, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.True(t, bytes.Equal(body, got), "the file is damaged (%d bytes)", len(got))
}

// A body that takes longer than the ack may is not a missing ack.
func TestPutChunkSlowBodyKeepsItsAckTime(t *testing.T) {
	t.Cleanup(func() { skysettings.Reset() })
	skysettings.Apply(map[string]int64{skysettings.UploadAckTimeout: int64(300 * time.Millisecond)})
	buf := firstTestBody(2 << 20)
	s := newUploadStripeOnExit(t, int64(len(buf)), func(st net.Conn) {
		defer st.Close() //nolint:errcheck
		if err := readSocks5ConnectRequest(st); err != nil {
			return
		}
		_, _ = st.Write([]byte{0x05, 0x00}) //nolint:errcheck
		_, _ = st.Write(socks5OKReply)      //nolint:errcheck
		req, err := http.ReadRequest(bufio.NewReader(st))
		if err != nil {
			return
		}
		part := make([]byte, 256<<10)
		for {
			if _, err := io.ReadFull(req.Body, part); err != nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		_, _ = fmt.Fprintf(st, "HTTP/1.1 202 Accepted\r\nX-Upload-Received: %d\r\nContent-Length: 0\r\n\r\n", len(buf)) //nolint:errcheck
	})
	ack, err := s.putChunk(0, int64(len(buf))-1, buf)
	require.NoError(t, err)
	require.Equal(t, http.StatusAccepted, ack.status)
}

func TestStreamsOfTwoTunnelsAreKeptApart(t *testing.T) {
	c := &Client{}
	first, second := streamKey{id: 1}, streamKey{tunnel: new(yamux.Session), id: 1}
	c.addStream(first, "a:80")
	c.addStream(second, "b:80")
	require.Len(t, c.streamSnapshot(), 2)
	c.removeStream(first)
	left := c.streamSnapshot()
	require.Len(t, left, 1)
	require.Equal(t, "b:80", left[0].Target)
}

func TestServerCloseBeforeServe(t *testing.T) {
	s, err := NewServer(nil, nil)
	require.NoError(t, err)
	require.NoError(t, s.Close())
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, s.Serve(l))
	_, err = l.Accept()
	require.ErrorIs(t, err, net.ErrClosed)
}

// Datagrams in one direction keep the association, and it ends when both are quiet.
func TestUDPIdleCountsBothDirections(t *testing.T) {
	pc, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer pc.Close() //nolint:errcheck
	idle := newUDPIdle(200 * time.Millisecond)
	ended := make(chan time.Time, 1)
	go func() {
		_ = idle.receive(pc, func([]byte, *net.UDPAddr) error { return nil }) //nolint:errcheck
		ended <- time.Now()
	}()
	var last time.Time
	for range 10 {
		time.Sleep(60 * time.Millisecond)
		last = time.Now()
		idle.touch()
	}
	select {
	case end := <-ended:
		require.GreaterOrEqual(t, end.Sub(last), 190*time.Millisecond)
	case <-time.After(5 * time.Second):
		t.Fatal("an idle association never ended")
	}
}
