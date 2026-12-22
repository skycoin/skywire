package accesslog

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/logstore"
)

// testLog returns a Log and what the runtime log at its default level holds.
func testLog(t *testing.T) (*Log, func() []map[string]any) {
	t.Helper()
	master := logging.NewMasterLogger()
	master.SetOutput(io.Discard)
	master.SetLevel(logging.InfoLevel)
	store, hook := logstore.MakeStore(300)
	master.AddHook(hook)
	return New(master.PackageLogger(Module)), func() []map[string]any {
		raw, _ := store.GetLogs()
		var out []map[string]any
		for _, r := range raw {
			var m map[string]any
			require.NoError(t, json.Unmarshal([]byte(r), &m))
			require.Equal(t, Module, m["_module"])
			out = append(out, m)
		}
		return out
	}
}

func TestRequestLine(t *testing.T) {
	l, lines := testLog(t)
	pk, _ := cipher.GenerateKeyPair()
	h := l.RequestHandler(Visit{Port: 8080, Peer: PeerName(pk, true), Transport: "dmsg"}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = io.WriteString(w, "short and stout") //nolint:errcheck
	}))
	req := httptest.NewRequest(http.MethodPost, "/pot%0Aline?token=secretquery", strings.NewReader("secretbody"))
	req.Header.Set("Cookie", "secretcookie")
	req.RemoteAddr = "203.0.113.9:1234"
	h.ServeHTTP(httptest.NewRecorder(), req)

	got := lines()
	require.Len(t, got, 1)
	require.Equal(t, "request", got[0]["msg"])
	require.Equal(t, pk.Hex(), got[0]["peer"])
	require.InDelta(t, 8080, got[0]["port"], 0)
	require.Equal(t, "dmsg", got[0]["transport"])
	require.Equal(t, http.MethodPost, got[0]["method"])
	require.Equal(t, "/pot%0Aline", got[0]["path"])
	require.InDelta(t, http.StatusTeapot, got[0]["status"], 0)
	require.InDelta(t, len("short and stout"), got[0]["bytes"], 0)
	require.NotEmpty(t, got[0]["duration"])
	all, err := json.Marshal(got)
	require.NoError(t, err)
	require.NotContains(t, string(all), "secret")
	require.NotContains(t, string(all), "203.0.113.9")
}

// A visitor who leaves in the middle of an answer makes the reverse proxy
// panic, and still gets a line.
func TestRequestLineOfAbortedAnswer(t *testing.T) {
	l, lines := testLog(t)
	h := l.RequestHandler(Visit{Port: 80}, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	require.Panics(t, func() { h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil)) })
	require.Len(t, lines(), 1)
}

func TestRequestLineOfUpgrade(t *testing.T) {
	l, lines := testLog(t)
	served := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(served)
		l.RequestServe(Visit{Port: 80, Vhost: "chat"}, w, r, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				return
			}
			_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\n\r\n") //nolint:errcheck
			_ = conn.Close()                                                        //nolint:errcheck
		}))
	}))
	defer srv.Close()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	require.NoError(t, err)
	defer c.Close() //nolint:errcheck
	_, err = io.WriteString(c, "GET / HTTP/1.1\r\nHost: chat\r\n\r\n")
	require.NoError(t, err)
	_, err = bufio.NewReader(c).ReadString('\n')
	require.NoError(t, err)
	<-served
	got := lines()
	require.Len(t, got, 1)
	require.InDelta(t, http.StatusSwitchingProtocols, got[0]["status"], 0)
	require.InDelta(t, len("HTTP/1.1 101 Switching Protocols\r\n\r\n"), got[0]["bytes"], 0)
}

// A busy site writes a bounded number of lines and one count of the rest, and
// does not use up the lines of another site.
func TestLinesLimited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, lines := testLog(t)
		busy := Visit{Port: 80, Vhost: "busy", Peer: PeerUnknown}
		for range 1000 {
			l.ConnEnded(busy, 1, 2, time.Second)
		}
		for range 5 {
			l.Refused(busy)
		}
		require.Len(t, lines(), linesBurst)
		l.ConnEnded(Visit{Port: 8080}, 1, 2, time.Second)
		require.Len(t, lines(), linesBurst+1)

		time.Sleep(summaryInterval)
		synctest.Wait()
		got := lines()
		require.Len(t, got, linesBurst+2)
		last := got[len(got)-1]
		require.Equal(t, "busy", last["vhost"])
		require.InDelta(t, 1000-linesBurst+5, last["left_out"], 0)
		require.InDelta(t, 5, last["refused"], 0)

		// An hour of steady load stays near seven lines a minute.
		wrote := 0
		for range 3600 {
			time.Sleep(time.Second)
			if l.lineAllowed(busy, false) {
				wrote++
			}
		}
		require.LessOrEqual(t, wrote, int(time.Hour/lineInterval)+linesBurst)
		time.Sleep(summaryInterval)
		synctest.Wait()
	})
}

func TestNilLogServes(t *testing.T) {
	var l *Log
	l.Refused(Visit{})
	l.ConnEnded(Visit{}, 0, 0, 0)
	rec := httptest.NewRecorder()
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	l.RequestHandler(Visit{}, h).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusNoContent, rec.Code)
}

// An early 103 is not the answer's status.
func TestRequestLineAfterEarlyHints(t *testing.T) {
	l, lines := testLog(t)
	srv := httptest.NewServer(l.RequestHandler(Visit{Port: 80}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusEarlyHints)
		w.WriteHeader(http.StatusNotFound)
	})))
	resp, err := http.Get(srv.URL)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	srv.Close() // waits for the handler
	got := lines()
	require.Len(t, got, 1)
	require.InDelta(t, http.StatusNotFound, got[0]["status"], 0)
}
