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
	pkInputTagRE   = regexp.MustCompile(`<input\b[^>]*>`)
	pkInputClassRE = regexp.MustCompile(`class="([^"]*)"`)
	// pkInputHintRE is a tag that asks for one public key: 66 characters, or
	// a name or label key naming a public key.
	pkInputHintRE = regexp.MustCompile(`minlength="66"|name="(remote_pk|dst)"|"[a-z0-9.-]*(-pk|-pk-label|public-key|remote-key|dst-placeholder|skychat\.to)"`)
)

// TestTemplPKInputsShowWholeKey fails when an input for a public key lacks
// the pk-input class, which makes it wide enough for all 66 characters.
func TestTemplPKInputsShowWholeKey(t *testing.T) {
	files, err := filepath.Glob("*.templ")
	require.NoError(t, err)
	n := 0
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec
		require.NoError(t, err)
		for _, tag := range pkInputTagRE.FindAllString(string(b), -1) {
			if strings.Contains(tag, `type="hidden"`) || !pkInputHintRE.MatchString(tag) {
				continue
			}
			n++
			m := pkInputClassRE.FindStringSubmatch(tag)
			if m == nil || !strings.Contains(" "+m[1]+" ", " pk-input ") {
				t.Errorf("%s: public key input without class pk-input: %s", f, tag)
			}
		}
	}
	require.GreaterOrEqual(t, n, 7)
}
