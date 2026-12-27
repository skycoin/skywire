package clihv

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestOriginSame(t *testing.T) {
	page, err := url.Parse("http://localhost:8000/x")
	require.NoError(t, err)
	require.True(t, originSame("http://localhost:8000/#/y", page))
	for _, other := range []string{"http://localhost:80001/", "https://localhost:8000/", "https://a.example/?u=localhost:8000"} {
		require.False(t, originSame(other, page), other)
	}
	page, err = url.Parse("https://a.example:443/")
	require.NoError(t, err)
	require.True(t, originSame("https://a.example/", page))
}

func TestCDPEvalReportsThrow(t *testing.T) {
	var result string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		for {
			_, b, err := c.Read(r.Context())
			if err != nil {
				return
			}
			var m struct{ ID int }
			if json.Unmarshal(b, &m) == nil && m.ID == 2 {
				_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"id":2,`+result+`}`)) //nolint:errcheck
			}
		}
	}))
	defer srv.Close()
	ws := "ws" + strings.TrimPrefix(srv.URL, "http")
	result = `"result":{"result":{"type":"number","value":1}}`
	require.NoError(t, cdpEval(ws, "1", 5*time.Second))
	result = `"result":{"result":{},"exceptionDetails":{"text":"Uncaught"}}`
	require.Error(t, cdpEval(ws, "x", 5*time.Second))
	result = `"error":{"message":"no"}`
	require.Error(t, cdpEval(ws, "x", 5*time.Second))
}

// TestNotifyLogsInAgain drops the session after the first login.
func TestNotifyLogsInAgain(t *testing.T) {
	var logins atomic.Int32
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/login":
			logins.Add(1)
		case logins.Load() < 2:
			w.WriteHeader(http.StatusUnauthorized)
		default:
			cancel()
		}
	}))
	defer srv.Close()
	addr, user, only := notifyAddr, notifyUser, notifyPrintOnly
	defer func() { notifyAddr, notifyUser, notifyPrintOnly = addr, user, only }()
	notifyAddr, notifyUser, notifyPrintOnly = srv.URL, "u", true
	c := &cobra.Command{}
	c.SetOut(io.Discard)
	c.SetErr(io.Discard)
	c.SetContext(ctx)
	require.NoError(t, notifyCmd.RunE(c, nil))
	require.EqualValues(t, 2, logins.Load())
}
