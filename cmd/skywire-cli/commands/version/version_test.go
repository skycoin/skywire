package cliversion

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/buildinfo"
)

func TestCompareStatus(t *testing.T) {
	r := &report{
		Local:   &buildinfo.Info{Version: "v1.0.0-5-gabc"},
		Release: &modVersion{Version: "v1.0.0"},
		Branch:  &modVersion{Commit: "aaaaaaaaaaaaaaaa", Time: "2026-06-01T00:00:00Z"},
	}
	for _, tc := range []struct{ commit, date, want string }{
		{"aaaaaaaaaaaa", "", "up to date with develop"},
		{"bbbbbbbbbbbb", "2026-05-01T00:00:00Z", "behind develop — update available"},
		{"bbbbbbbbbbbb", "2026-07-01T00:00:00Z", "not the tip of develop"},
		{"bbbbbbbbbbbb", "unknown", "not the tip of develop"},
		{"unknown", "", "unknown (local build commit not embedded)"},
	} {
		if got := r.compareStatus(tc.commit, tc.date, "develop"); got != tc.want {
			t.Errorf("%s built %s: %q, want %q", tc.commit, tc.date, got, tc.want)
		}
	}
	r.Local.Version = "v1.0.0"
	if got := r.compareStatus("bbbbbbbbbbbb", "2026-05-01T00:00:00Z", "develop"); got != "the latest release, develop has newer commits" {
		t.Errorf("release: %q", got)
	}
}

// TestResolveFallbackHasItsOwnLimit gives go list a program that never answers.
func TestResolveFallbackHasItsOwnLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"Version":"v1.2.3"}`)) //nolint:errcheck
	}))
	defer srv.Close()
	slowGo(t)
	oldTimeout, oldProxy := timeout, proxyBase
	defer func() { timeout, proxyBase = oldTimeout, oldProxy }()
	timeout, proxyBase = 300*time.Millisecond, srv.URL
	mv, err := resolveVersion(context.Background(), "example.com/m", "latest")
	if err != nil || mv.Version != "v1.2.3" {
		t.Fatalf("got %+v, %v", mv, err)
	}
}

// slowGo puts a go command that never answers first on PATH.
func slowGo(t *testing.T) {
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep command")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte("#!/bin/sh\nexec "+sleep+" 30\n"), 0o700); err != nil { //nolint:gosec
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}
