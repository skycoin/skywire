package ui2

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
)

// angularAssetRefRE matches a URL into the Angular build's assets/ tree.
var angularAssetRefRE = regexp.MustCompile(`["'(](?:\.\./|\./|/)?assets/`)

// TestStaticNoAngularAssets fails when a page source or a static file names
// a URL in the Angular build, which ui2 must not load.
func TestStaticNoAngularAssets(t *testing.T) {
	require.NoError(t, fs.WalkDir(Static(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || (filepath.Ext(p) != ".js" && filepath.Ext(p) != ".css") {
			return err
		}
		b, err := fs.ReadFile(Static(), p)
		require.NoError(t, err)
		require.NotRegexp(t, angularAssetRefRE, string(b), "static/%s", p)
		return nil
	}))
	files, err := filepath.Glob("*.templ")
	require.NoError(t, err)
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec
		require.NoError(t, err)
		require.NotRegexp(t, angularAssetRefRE, string(b), f)
	}
}
