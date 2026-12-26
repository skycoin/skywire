// Package commands cmd/apps/skychat/commands/app_stop_test.go c4-app-chat
package commands

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/xfer"
)

// TestStreamsEndWithTheApp: an open chat page must not keep a stopped app alive.
func TestStreamsEndWithTheApp(t *testing.T) {
	withXferEnv(t)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	for name, h := range map[string]http.HandlerFunc{"sse": sseHandler, "events": eventsHandler} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			handlerUntil(ctx, h).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
		}()
		select {
		case <-done:
			t.Fatalf("%s ended by itself", name)
		case <-time.After(50 * time.Millisecond):
		}
		defer func() {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Errorf("%s still runs after the app stopped", name)
			}
		}()
	}
	stop()
}

// TestReceivedFilesKeepTheirContent: a second file of the same name is saved
// beside the first, and each id leads to its own.
func TestReceivedFilesKeepTheirContent(t *testing.T) {
	withXferEnv(t)
	withCleanDownloads(t)
	from, _ := cipher.GenerateKeyPair()
	establishPeer(t, from)
	paths := map[string]string{}
	for _, id := range []string{"00000000000000a1", "00000000000000a2"} {
		w, ok := acceptInbound(from, xfer.Offer{ID: id, Name: "same-name.txt", Size: 16})
		if !ok {
			t.Fatal("refused")
		}
		if _, err := w.Write([]byte(id)); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		paths[id] = w.(*namedFile).path
	}
	if paths["00000000000000a1"] == paths["00000000000000a2"] {
		t.Fatal("both files were saved at one path")
	}
	if got, ok := findFileByID("00000000000000a2", "same-name.txt"); !ok || got != paths["00000000000000a2"] {
		t.Errorf("the second id leads to %q", got)
	}
}
