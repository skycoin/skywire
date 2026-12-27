package charts

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
)

// A failed render is a 503 to the client and a logged reason on the server.
func TestPageLogsRenderFailure(t *testing.T) {
	var buf bytes.Buffer
	log := logging.New()
	log.SetOutput(&buf)
	p := &Page{
		Title: "t",
		Store: NewMemoryStore(),
		Log:   log,
		Build: func(context.Context, Range, time.Time) (Content, error) {
			return Content{}, errors.New("redis timeout")
		},
	}
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", rec.Code)
	}
	if !strings.Contains(buf.String(), "redis timeout") {
		t.Fatalf("render error not logged: %q", buf.String())
	}
}

// A reader who leaves does not spoil the copy that everybody gets.
func TestPageRendersWhenItsReaderLeaves(t *testing.T) {
	p := &Page{Title: "t", Store: NewMemoryStore(), Build: func(ctx context.Context, _ Range, _ time.Time) (Content, error) {
		return Content{}, ctx.Err()
	}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestVersionLabel(t *testing.T) {
	for in, want := range map[string]string{"v1.3.143": "v1.3.143", "1.3.143-12-gabc+dirty": "1.3.143-12-gabc+dirty", "none": "none", "x": "other", "": "other", "v1.3 <b>": "other"} {
		if got := VersionLabel(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
