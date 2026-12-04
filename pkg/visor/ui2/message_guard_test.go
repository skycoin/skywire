package ui2

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// messageLiteralRE finds a string literal handed to a helper whose text a
// user reads: a toast, an error box, an error answer or an error value.
var messageLiteralRE = regexp.MustCompile(
	`(Toast\(|ErrorBox\(|ui2MailRender\(w, r, m,|http\.Error\(w,|errors\.New\(|ui2Err\(|fmt\.Errorf\(|toast\(|window\.(?:alert|confirm|prompt)\()\s*("[^"]*"|'[^']*')`)

// messageSentinelRE finds an error value named at package level, which the
// handlers translate through ui2ErrorKeys.
var messageSentinelRE = regexp.MustCompile(`(\w+)\s*=\s*(?:errors\.New|ui2Err)\("`)

// messageLiteralAllowed are "file: literal" pairs that may stay. The list
// only shrinks.
var messageLiteralAllowed = map[string]bool{
	`static/ui2.js: '✓'`: true,
}

// messageWordsRE is a literal with a word in it, leaving out format verbs.
var messageWordsRE = regexp.MustCompile(`[A-Za-z]{2,}`)

func messageSources(t *testing.T) []string {
	t.Helper()
	gos, err := filepath.Glob("*.go")
	require.NoError(t, err)
	handlers, err := filepath.Glob("../hypervisor_handlers_ui2*.go")
	require.NoError(t, err)
	var out []string
	for _, f := range append(gos, handlers...) {
		if !strings.HasSuffix(f, "_templ.go") && !strings.HasSuffix(f, "_test.go") {
			out = append(out, f)
		}
	}
	return append(out, "static/ui2.js")
}

// TestUI2MessagesTranslated fails when a ui2 handler, page helper or script
// shows a user a hard coded English message instead of one from T.
func TestUI2MessagesTranslated(t *testing.T) {
	keys, err := os.ReadFile("../hypervisor_handlers_ui2.go")
	require.NoError(t, err)
	seen := map[string]bool{}
	for _, f := range messageSources(t) {
		b, err := os.ReadFile(f) //nolint:gosec
		require.NoError(t, err)
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			if m := messageSentinelRE.FindStringSubmatch(line); m != nil {
				name := m[1]
				if !strings.Contains(string(keys), "{"+name+", \"") && !strings.Contains(string(keys), "{ui2."+name+", \"") {
					t.Errorf("%s: error %s has no translation key in ui2ErrorKeys", f, name)
				}
				continue
			}
			for _, m := range messageLiteralRE.FindAllStringSubmatch(line, -1) {
				lit := m[2]
				entry := f + ": " + lit
				if messageLiteralAllowed[entry] {
					seen[entry] = true
					continue
				}
				words := regexp.MustCompile(`%[a-z]`).ReplaceAllString(lit, "")
				if messageWordsRE.MatchString(words) {
					t.Errorf("%s: hard coded message %s, use T with a key", f, lit)
				}
			}
		}
	}
	for entry := range messageLiteralAllowed {
		if !seen[entry] {
			t.Errorf("allowlist entry %q no longer matches, remove it", entry)
		}
	}
}

func TestUI2MessagesTranslatedFinds(t *testing.T) {
	var found []string
	for _, line := range []string{
		`hv.render(w, r, ui2.Toast("Saved", false))`,
		`http.Error(w, "bad form", http.StatusBadRequest)`,
		`return errors.New("nothing to forward")`,
		`toast('Copied')`,
		`hv.render(w, r, ui2.Toast(hv.ui2T(r, "contacts.saved"), false))`,
		`return fmt.Errorf("%q: %w", l, err)`,
	} {
		for _, m := range messageLiteralRE.FindAllStringSubmatch(line, -1) {
			if messageWordsRE.MatchString(regexp.MustCompile(`%[a-z]`).ReplaceAllString(m[2], "")) {
				found = append(found, m[2])
			}
		}
	}
	require.Equal(t, []string{`"Saved"`, `"bad form"`, `"nothing to forward"`, `'Copied'`}, found)
}
