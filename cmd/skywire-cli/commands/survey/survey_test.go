package clisurvey

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"
)

func TestFetchIPEnds(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	old := ipFetchTimeout
	defer func() { ipFetchTimeout = old }()
	ipFetchTimeout = 200 * time.Millisecond
	done := make(chan error, 1)
	go func() {
		_, err := FetchIP(srv.URL)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("no error")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("FetchIP did not end")
	}
}

func TestSurveyConfigWithoutSections(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(p, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	defer func() { conf = nil }()
	var out bytes.Buffer
	if code := cmdutil.Run(context.Background(), RootCmd, []string{"--config", p}, strings.NewReader(""), &out, &out); code != 0 {
		t.Fatalf("exit %d, panic at %q", code, regexp.MustCompile(`(?s)panic: .{0,900}`).FindString(out.String()))
	}
}
