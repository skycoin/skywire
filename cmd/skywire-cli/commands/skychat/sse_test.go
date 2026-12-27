// Package cliskychat cmd/skywire-cli/commands/skychat/sse_test.go c4-vis-cli
package cliskychat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// chatApp serves h as the chat app of this test.
func chatApp(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(h)
	prevAddr, prevTransport, prevClient := httpAddr, chatTransport, chatClient
	t.Cleanup(func() {
		srv.Close()
		httpAddr, chatTransport, chatClient = prevAddr, prevTransport, prevClient
	})
	httpAddr = strings.TrimPrefix(srv.URL, "http://")
	chatTransport = &visorTransport{next: http.DefaultTransport}
	chatClient = &http.Client{Transport: chatTransport}
	return httpAddr
}

// The screen follows the chat app over a restart, knows its own messages, and
// shows a stored message once.
func TestStreamSSE(t *testing.T) {
	var connects atomic.Int32
	addr := chatApp(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "data: "+`{"sender":"self","message":"old","peer":"bob","ts":"2026-01-02T03:04:05Z","history":"true"}`+"\n\n") //nolint:errcheck
		if connects.Add(1) > 1 {
			fmt.Fprint(w, "data: "+`{"sender":"me","message":"new","dir":"out","to":"bob"}`+"\n\n") //nolint:errcheck
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, errs := make(chan chatMsg), make(chan error, 16)
	go streamSSE(ctx, addr, out, errs)
	first, second := <-out, <-out
	require.Equal(t, "old", first.Body)
	require.True(t, first.Self)
	require.Equal(t, "bob", first.Peer)
	require.Equal(t, 2026, first.When.Year())
	require.Equal(t, "new", second.Body, "the stored message was shown before")
	require.True(t, second.Self)
	require.Equal(t, "bob", second.Peer)
	require.NoError(t, <-errs, "nil says that the stream is open")
	require.Error(t, <-errs)
	require.NoError(t, <-errs)
}

func TestListenHistory(t *testing.T) {
	addr := chatApp(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "data: "+`{"sender":"self","message":"old","peer":"bob","ts":"2026-01-02T03:04:05Z","history":"true"}`+"\n\n") //nolint:errcheck
	})
	var out bytes.Buffer
	var until time.Time
	listen := func(jsonMode bool) string {
		out.Reset()
		require.NoError(t, streamSSEOnce(context.Background(), &out, "http://"+addr+"/sse", "", "", jsonMode, false, &until))
		return out.String()
	}
	require.Equal(t, "[history 2026-01-02T03:04:05Z >self] old\n", listen(false))
	require.Empty(t, listen(false), "a reconnect must not repeat it")
	until = time.Time{}
	var ev listenEvent
	require.NoError(t, json.Unmarshal([]byte(listen(true)), &ev))
	require.True(t, ev.History)
	require.Equal(t, "out", ev.Dir)
	require.Equal(t, "bob", ev.To)
	require.Equal(t, 2026, ev.TS.Year())
}

func TestSentEchoes(t *testing.T) {
	var s sentEchoes
	s.add("bob", "hi", 1)
	require.False(t, s.take("ann", "hi"))
	require.True(t, s.take("bob", "hi"))
	require.False(t, s.take("bob", "hi"), "the same text sent from elsewhere is shown")
}

// After a restart skychat counts from 1 again, and what it sent before the
// reconnect must not be skipped.
func TestEventsStreamAfterRestart(t *testing.T) {
	chatApp(t, func(w http.ResponseWriter, r *http.Request) {
		since := r.URL.Query().Get("since")
		if r.URL.Query().Get("wait") != "" {
			fmt.Fprint(w, `{"head":2,"events":[]}`) //nolint:errcheck
			return
		}
		if since == "0" {
			fmt.Fprint(w, "data: "+`{"seq":1,"id":"a"}`+"\n\ndata: "+`{"seq":2,"id":"b"}`+"\n\n") //nolint:errcheck
		}
	})
	var out bytes.Buffer
	lastSeq := uint64(90)
	require.NoError(t, streamEventsOnce(context.Background(), &out, true, "", &lastSeq, newIDDedupe(16)))
	require.Equal(t, 2, strings.Count(out.String(), "\n"))
	require.Equal(t, uint64(2), lastSeq)
}

func TestSendRepeatable(t *testing.T) {
	addr := chatApp(t, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no route", http.StatusBadRequest) })
	_, err := postMessage(addr, "pk", "hi", "skynet", 0)
	require.True(t, sendRepeatable(err), "the chat app says that it did not send")
	require.True(t, sendRepeatable(fmt.Errorf("post: %w", &net.OpError{Op: "dial", Err: errors.New("refused")})))
	require.False(t, sendRepeatable(fmt.Errorf("post: %w", context.DeadlineExceeded)))
	require.False(t, sendRepeatable(&net.OpError{Op: "read", Err: errors.New("reset")}))
}
