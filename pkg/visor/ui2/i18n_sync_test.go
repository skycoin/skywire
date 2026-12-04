package ui2

import (
	"bytes"
	"io/fs"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// angularI18nDir holds the Angular UI's translation files. Delete this test
// with that UI.
const angularI18nDir = "../../../static/skywire-manager-src/src/assets/i18n/"

// TestTranslationsMatchAngular keeps the Angular UI's translation files equal
// to ui2's, which are the ones to edit while both UIs exist.
func TestTranslationsMatchAngular(t *testing.T) {
	for _, l := range Langs {
		own, err := fs.ReadFile(Translations(), l.Code+".json")
		require.NoError(t, err)
		angular, err := os.ReadFile(angularI18nDir + l.Code + ".json") //nolint:gosec
		require.NoError(t, err)
		require.True(t, bytes.Equal(own, angular),
			"pkg/visor/ui2/i18n/%s.json and the Angular copy differ: edit the ui2 file, then cp pkg/visor/ui2/i18n/%[1]s.json static/skywire-manager-src/src/assets/i18n/", l.Code)
	}
}
