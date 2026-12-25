package commands

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestDownloadedFileRunsNoScript checks that a received file cannot act as a
// page of the server that hands it out.
func TestDownloadedFileRunsNoScript(t *testing.T) {
	for name, disposition := range map[string]string{"a.html": "attachment", "a.SVG": "attachment", "a.pdf": "attachment", "a.png": ""} {
		rec := httptest.NewRecorder()
		downloadFileHandler(rec, httptest.NewRequest(http.MethodGet, "/files/"+name, nil))
		h := rec.Header()
		if h.Get("Content-Security-Policy") != "sandbox" || h.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: headers %v", name, h)
		}
		if got := h.Get("Content-Disposition"); got != disposition {
			t.Errorf("%s: Content-Disposition = %q, want %q", name, got, disposition)
		}
	}
}
