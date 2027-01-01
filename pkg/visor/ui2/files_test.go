// Package ui2 pkg/visor/ui2/files_test.go c3-vis-core
package ui2

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFilesSort(t *testing.T) {
	day := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	entries := []FilesEntry{
		{Name: "b.JPG", Size: 3, Modified: day}, {Name: "a.txt", Size: 1, Modified: day.Add(time.Hour)},
		{Name: "Z", Folder: true, Size: 4096, Modified: day}, {Name: "y", Folder: true, Modified: day.Add(time.Hour)},
		{Name: ".profile", Size: 3, Modified: day.Add(-time.Hour)},
	}
	for sort, want := range map[FilesSort][]string{
		"name":      {"y", "Z", ".profile", "a.txt", "b.JPG"},
		"-name":     {"Z", "y", "b.JPG", "a.txt", ".profile"},
		"kind":      {"y", "Z", ".profile", "b.JPG", "a.txt"},
		"-size":     {"y", "Z", ".profile", "b.JPG", "a.txt"},
		"size":      {"y", "Z", "a.txt", ".profile", "b.JPG"},
		"-modified": {"y", "Z", "a.txt", "b.JPG", ".profile"},
	} {
		sort.Apply(entries)
		var names []string
		for _, e := range entries {
			names = append(names, e.Name)
		}
		require.Equal(t, want, names, sort)
	}
}

func TestFilesSortNext(t *testing.T) {
	require.Equal(t, FilesSort("-name"), FilesSort("name").next("name"))
	require.Equal(t, FilesSort("name"), FilesSort("-name").next("name"))
	require.Equal(t, FilesSort("-size"), FilesSort("name").next("size"), "large files first")
	require.Equal(t, FilesSort("size"), FilesSort("-size").next("size"))
	require.Equal(t, FilesSort("kind"), FilesSort("-size").next("kind"))
	require.True(t, FilesSort("-kind").Valid())
	require.False(t, FilesSort("").Valid())
	require.False(t, FilesSort("--name").Valid())
}

// The icon and the name share one flex row, so a long name cannot push its icon to a line
// of its own.
func TestFilesIconBesideName(t *testing.T) {
	out := renderString(t, func(ctx context.Context, b *strings.Builder) error {
		return filesRow(Files{PK: "pk", Path: "/"}, FilesEntry{Name: "sub", Path: "/sub", Folder: true}).Render(ctx, b)
	})
	require.Regexp(t, `<div class="files-entry"><span class="mi">folder</span>\s*<a [^>]*>sub</a>\s*</div>`, out)
}
