package commands

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCXOGroupHTTPHandlers(t *testing.T) {
	oldGroup, oldPair := cxoGroup, pairEnable
	t.Cleanup(func() { cxoGroup, pairEnable = oldGroup, oldPair })
	cxoGroup, pairEnable = "test-group", false

	mux := http.NewServeMux()
	registerGroupHTTPHandlers(mux)

	cases := []struct {
		method, path string
		want         int
	}{
		// The session is not open yet, so the page is told to retry.
		{http.MethodGet, "/group", http.StatusServiceUnavailable},
		{http.MethodPost, "/group/test-group/send", http.StatusServiceUnavailable},
		{http.MethodGet, "/group/other-group/history", http.StatusNotFound},
		{http.MethodPost, "/group", http.StatusMethodNotAllowed},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
		if rec.Code != c.want {
			t.Errorf("%s %s = %d, want %d", c.method, c.path, rec.Code, c.want)
		}
	}
}

func TestCXOGroupHTTPHandlersOffWithoutGroup(t *testing.T) {
	oldGroup, oldPair := cxoGroup, pairEnable
	t.Cleanup(func() { cxoGroup, pairEnable = oldGroup, oldPair })
	cxoGroup, pairEnable = "", false

	mux := http.NewServeMux()
	registerGroupHTTPHandlers(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/group", nil))
	// The page reads a 404 as "no groups here" and stays DM-only.
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /group = %d, want 404", rec.Code)
	}
}
