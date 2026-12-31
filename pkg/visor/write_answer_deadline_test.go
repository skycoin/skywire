// Package visor pkg/visor/write_answer_deadline_test.go c3-vis-core
package visor

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/httputil"
)

// A stcpr transport that took over 10s was dialed three times and ended in "csrf token expired".
func TestWriteAnswerDeadline(t *testing.T) {
	r := httputil.NewRouter()
	r.Use(httputil.RequestID, writeAnswerDeadline, httputil.CompressMin(httputil.CompressMinBytes, 5))
	slow := func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.WriteHeader(http.StatusTeapot)
	}
	r.Post("/slow", slow)
	r.Get("/slow", slow)
	server := httptest.NewUnstartedServer(r)
	server.Config.WriteTimeout = 100 * time.Millisecond
	server.Start()
	defer server.Close()

	answer, err := http.Post(server.URL+"/slow", "text/plain", nil) //nolint:gosec,noctx // a local test server
	require.NoError(t, err)
	require.NoError(t, answer.Body.Close())
	require.Equal(t, http.StatusTeapot, answer.StatusCode)

	answer, err = http.Get(server.URL + "/slow") //nolint:gosec,noctx // a local test server
	if err == nil {
		_ = answer.Body.Close() //nolint:errcheck
	}
	require.Error(t, err, "a read keeps the WriteTimeout of the server")
}
