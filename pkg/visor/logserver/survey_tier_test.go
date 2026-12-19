// Package logserver pkg/visor/logserver/survey_tier_test.go
//
// The survey tier reads the node survey and nothing else: logs,
// pprof and heap dumps are not survey data (security review of
// mobile 0.0.16, finding 6).
package logserver

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func TestSurveyTierReadsNodeInfoOnly(t *testing.T) {
	dir := t.TempDir()
	logDir := filepath.Join(dir, "log")
	if err := os.MkdirAll(logDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logDir, "skywire.log"), []byte("log line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	own, _ := cipher.GenerateKeyPair()
	survey, _ := cipher.GenerateKeyPair()
	api := New(logging.MustGetLogger("logserver-test"), dir, "",
		[]cipher.PubKey{own}, []cipher.PubKey{survey}, &visorconfig.Survey{}, nil)

	get := func(path string, pk cipher.PubKey) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = pk.String() + ":49153"
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		return rec
	}

	require200 := func(name string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != http.StatusOK {
			t.Errorf("%s for a full-tier key: got %d, want 200", name, rec.Code)
		}
	}
	require401 := func(name string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s for a survey key: got %d, want 401", name, rec.Code)
		}
	}

	// The survey tier reads the survey...
	require200("node-info for a survey key", get("/node-info", survey))
	require200("node-info checksum for a survey key", get("/node-info/checksum", survey))
	// ...and nothing else on the auth'd surface.
	require401("skywire.log for a survey key", get("/skywire.log?raw=1", survey))
	require401("pprof for a survey key", get("/debug/pprof/", survey))
	require401("loglevel for a survey key", get("/debug/loglevel", survey))
	// The public routes stay open to everyone.
	require200("health for a survey key", get("/health", survey))

	// The full tier keeps every auth'd route.
	require200("node-info for own key", get("/node-info", own))
	require200("skywire.log for own key", get("/skywire.log?raw=1", own))
	require200("pprof for own key", get("/debug/pprof/", own))
}
