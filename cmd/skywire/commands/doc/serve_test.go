// Package doc cmd/skywire/commands/doc/serve_test.go c4-vis-cli
package doc

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// TestRelRoot guards the nav hrefs, since one level off still renders but navigates
// elsewhere.
func TestRelRoot(t *testing.T) {
	for _, c := range []struct{ url, want string }{
		{"/", "./"},
		{"/prose/", "../"},
		{"/prose/README.md", "../"},
		{"/prose/guides/pairing.md", "../../"},
		{"/cli/README.md", "../"},
		{"/cli/dmsg/cat/README.md", "../../../"},
	} {
		if got := relRoot(c.url); got != c.want {
			t.Errorf("relRoot(%q) = %q, want %q", c.url, got, c.want)
		}
	}
}

// TestCommandURLAcceptsFileLayout checks the server answers README.md URLs, or relative
// links resolve one level too high.
func TestCommandURLAcceptsFileLayout(t *testing.T) {
	root := &cobra.Command{Use: "skywire"}
	root.AddCommand(&cobra.Command{Use: "cli", Short: "cli", Run: func(*cobra.Command, []string) {}})
	h := docHandler(root)
	for _, u := range []string{"/cli/README.md", "/cli/", "/cli"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, u, nil))
		if rec.Code != http.StatusOK && rec.Code != http.StatusMovedPermanently {
			t.Errorf("GET %s = %d, want 200 (or a redirect to one)", u, rec.Code)
		}
	}
}

// TestNoAbsoluteNavHrefs checks no href starts with "/", which would leave a prefixed
// mount for the host origin.
func TestNoAbsoluteNavHrefs(t *testing.T) {
	root := &cobra.Command{Use: "skywire"}
	root.AddCommand(&cobra.Command{Use: "cli", Short: "cli", Run: func(*cobra.Command, []string) {}})
	h := docHandler(root)
	for _, u := range []string{"/", "/cli/README.md", "/prose/"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, u, nil))
		if strings.Contains(rec.Body.String(), `href="/`) {
			t.Errorf("GET %s emitted an absolute href — it would leave the desk", u)
		}
	}
}

// TestTitleIsEscaped checks the request-derived title is escaped in <title> (CodeQL
// reflected XSS).
func TestTitleIsEscaped(t *testing.T) {
	rec := httptest.NewRecorder()
	writeHTML(rec, "/prose/x.md", `</title><script>alert(1)</script>`, []byte("body"))
	if strings.Contains(rec.Body.String(), "<script>") {
		t.Error("writeHTML passed markup through the title unescaped")
	}
	if !strings.Contains(rec.Body.String(), "&lt;script&gt;") {
		t.Error("the title was not escaped")
	}
}
