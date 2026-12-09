package ui2

import (
	"encoding/json"
	"io/fs"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"
)

// translationKeys flattens a translation file to its dotted keys.
func translationKeys(t *testing.T, lang string) map[string]bool {
	t.Helper()
	b, err := fs.ReadFile(Translations(), lang+".json")
	require.NoError(t, err)
	var tree map[string]any
	require.NoError(t, json.Unmarshal(b, &tree), "%s.json", lang)
	keys := map[string]bool{}
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		m, ok := v.(map[string]any)
		if !ok {
			keys[prefix] = true
			return
		}
		for k, c := range m {
			if prefix != "" {
				k = prefix + "." + k
			}
			walk(k, c)
		}
	}
	walk("", tree)
	return keys
}

// TestTranslationsZhComplete fails when zh.json lacks a key en.json has. It
// replaces the Angular UI's `make check-lang-zh`.
func TestTranslationsZhComplete(t *testing.T) {
	zh := translationKeys(t, "zh")
	var missing []string
	for k := range translationKeys(t, "en") {
		if !zh[k] {
			missing = append(missing, k)
		}
	}
	sort.Strings(missing)
	require.Empty(t, missing, "keys in pkg/visor/ui2/i18n/en.json that zh.json lacks")
}
