// Package commands cmd/skywire/commands/doc_links_test.go c4-vis-cli
package commands

import (
	"bytes"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/skycoin/skywire/cmd/skywire/commands/doc"
	skydocs "github.com/skycoin/skywire/docs"
)

// mdLink matches a markdown link target. Reference-style definitions and bare
// autolinks are not used in this prose, so the inline form is the whole of it.
var mdLink = regexp.MustCompile(`]\(([^)]+)\)`)

// TestEveryProseLinkResolves requests every internal prose link. It lives here because
// generated reference links need the real command tree.
func TestEveryProseLinkResolves(t *testing.T) {
	srv := httptest.NewServer(doc.Handler(RootCmd))
	defer srv.Close()

	var broken []string
	err := fs.WalkDir(skydocs.Prose(), ".", func(p string, d fs.DirEntry, err error) error {
		// Site chrome is not served, so its links are not this site's to keep.
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") || doc.SiteChrome(p) {
			return err
		}
		b, err := fs.ReadFile(skydocs.Prose(), p)
		if err != nil {
			return err
		}
		for _, m := range mdLink.FindAllStringSubmatch(string(b), -1) {
			target, frag := m[1], ""
			// Check fragments against goldmark's heading ids, since a renamed heading fails silently.
			if i := strings.IndexByte(target, '#'); i >= 0 {
				target, frag = target[:i], target[i+1:]
			}
			switch {
			case target == "": // a pure fragment — the same page
				continue
			case strings.Contains(target, "://"), strings.HasPrefix(target, "mailto:"):
				continue
			}
			url := srv.URL + "/prose/" + path.Join(path.Dir(p), target)
			if strings.HasPrefix(target, "/") {
				url = srv.URL + "/prose" + target
			}
			// A trailing slash is the difference between a document and a
			// directory listing, and path.Join eats it.
			if strings.HasSuffix(target, "/") {
				url += "/"
			}
			resp, err := http.Get(url) //nolint:gosec,noctx
			if err != nil {
				broken = append(broken, p+" -> "+m[1]+": "+err.Error())
				continue
			}
			body, _ := io.ReadAll(resp.Body) //nolint:errcheck
			_ = resp.Body.Close()            //nolint:errcheck
			if resp.StatusCode != http.StatusOK {
				broken = append(broken, p+" -> "+m[1]+" ("+resp.Status+")")
				continue
			}
			// Reference page anchors come from the command tree, so only prose fragments are checked.
			if frag != "" && !bytes.Contains(body, []byte(`id="`+frag+`"`)) {
				broken = append(broken, p+" -> "+m[1]+" (no such heading)")
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk prose: %v", err)
	}
	slices.Sort(broken)
	for _, b := range broken {
		t.Errorf("dead link: %s", b)
	}
}
