package cliskychat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestPinsCall(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/pins", r.URL.Path)
		got = nil
		if r.Method == http.MethodPost {
			require.NoError(t, json.NewDecoder(r.Body).Decode(&got))
		}
		_, _ = w.Write([]byte(`{"pinned":["g1"]}`)) //nolint:errcheck
	}))
	defer srv.Close()
	prevAddr, prevChat := httpAddr, chatClient
	t.Cleanup(func() { httpAddr, chatClient = prevAddr, prevChat })
	httpAddr, chatClient = strings.TrimPrefix(srv.URL, "http://"), srv.Client()

	cmd := &cobra.Command{}
	require.Equal(t, []string{"g1"}, pinsCall(cmd, nil))
	require.Nil(t, got)
	require.Equal(t, []string{"g1"}, pinsCall(cmd, map[string]any{"key": pinKey("g1"), "pinned": true}))
	require.Equal(t, map[string]any{"key": "g1", "pinned": true}, got)
}
