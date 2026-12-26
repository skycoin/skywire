package dmsghttp

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRequestRepeatable(t *testing.T) {
	timeout := errors.New("i/o timeout")
	post, err := http.NewRequest(http.MethodPost, "http://x", strings.NewReader("b"))
	require.NoError(t, err)
	require.False(t, requestRepeatable(post, timeout), "the server may have handled it")
	require.True(t, requestRepeatable(post, io.ErrUnexpectedEOF), "the server had closed the stream")

	get, err := http.NewRequest(http.MethodGet, "http://x", nil)
	require.NoError(t, err)
	require.True(t, requestRepeatable(get, timeout))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.False(t, requestRepeatable(get.WithContext(ctx), timeout))
}

// endlessResponse answers one request with a body that never ends.
func endlessResponse(t *testing.T) *pooledStream {
	near, far := net.Pipe()
	t.Cleanup(func() { near.Close(); far.Close() }) //nolint:errcheck,gosec
	go func() {
		if _, err := http.ReadRequest(bufio.NewReader(far)); err != nil {
			return
		}
		if _, err := io.WriteString(far, "HTTP/1.1 200 OK\r\nContent-Length: 99999999999\r\n\r\n"); err != nil {
			return
		}
		for {
			if _, err := far.Write(make([]byte, 4096)); err != nil {
				return
			}
		}
	}()
	return &pooledStream{s: near, br: bufio.NewReader(near)}
}

func TestBodyEndsWithItsContextAndCloseIsBounded(t *testing.T) {
	tr := MakeHTTPTransport(context.Background(), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://x", nil)
	require.NoError(t, err)
	resp, err := tr.do(endlessResponse(t), req, false)
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, resp.Body)
	require.Error(t, err)
	resp.Body.Close() //nolint:errcheck,gosec // may report the cut

	req, err = http.NewRequest(http.MethodGet, "http://x", nil)
	require.NoError(t, err)
	resp, err = tr.do(endlessResponse(t), req, false)
	require.NoError(t, err)
	closed := make(chan struct{})
	go func() {
		resp.Body.Close() //nolint:errcheck,gosec
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("closing an unread body must not read all of it")
	}
	require.Zero(t, tr.idleLen())
}
