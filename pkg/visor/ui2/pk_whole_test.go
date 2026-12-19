package ui2

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var (
	// pkSliceRE is a slice of a key variable or a helper that makes a short key.
	pkSliceRE = regexp.MustCompile(`(?i)\b(pk|key|peer|hex)\w*\[:\d+\]|\bshort(key|pk)\w*\(|\b(pk|key)\w*\.(slice|substr|substring)\(0,`)
	cssRuleRE = regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`)
	// pkSelectorRE is a selector for an element that shows a public key.
	pkSelectorRE = regexp.MustCompile(`pk-|fleet-pk|tg-member-key|tg-mention-key|tg-contact-pick-key|\.mono\b`)
)

// pkShortenAllowed lists "file: selector or line" entries that may still cut
// a key. It only shrinks.
var pkShortenAllowed = map[string]bool{}

// TestPKShownWhole fails when a ui2 template, helper, script or style cuts a
// public key short or ends it with an ellipsis.
func TestPKShownWhole(t *testing.T) {
	goFiles, err := filepath.Glob("*.go")
	require.NoError(t, err)
	templFiles, err := filepath.Glob("*.templ")
	require.NoError(t, err)
	jsFiles, err := filepath.Glob("static/*.js")
	require.NoError(t, err)
	for _, f := range append(append(goFiles, templFiles...), jsFiles...) {
		if strings.HasSuffix(f, "_templ.go") || strings.HasSuffix(f, "_test.go") || strings.HasSuffix(f, ".min.js") {
			continue
		}
		b, err := os.ReadFile(f) //nolint:gosec
		require.NoError(t, err)
		for i, line := range strings.Split(string(b), "\n") {
			if pkSliceRE.MatchString(line) && !pkShortenAllowed[f+": "+strings.TrimSpace(line)] {
				t.Errorf("%s:%d shortens a public key: %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
	css, err := os.ReadFile("static/ui2.css")
	require.NoError(t, err)
	for _, m := range cssRuleRE.FindAllStringSubmatch(string(css), -1) {
		if !strings.Contains(m[2], "text-overflow: ellipsis") {
			continue
		}
		for _, sel := range strings.Split(m[1], ",") {
			sel = strings.TrimSpace(sel)
			if pkSelectorRE.MatchString(sel) && !pkShortenAllowed["ui2.css: "+sel] {
				t.Errorf("ui2.css: ellipsis on a public key selector: %s", sel)
			}
		}
	}
}
