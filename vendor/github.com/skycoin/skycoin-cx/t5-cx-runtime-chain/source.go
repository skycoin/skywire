package chain

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/skycoin/skycoin-cx/t3-cx-core-ast"
)

// Source is one source file of a chain program: the path it is read
// from, its place in the paths given and the name the compiled program
// stores for it.
type Source struct {
	SourcePath  ast.CXSourceFilePathText
	SourceIndex int
	SourceName  ast.CXSourceFilePathText
}

// SourcesCanonical names each file of paths by its path relative to the
// deepest directory that holds them all, with / between directories, and
// returns them sorted by that name, the order a chain compiles them in. The
// files of one directory keep their base names, as cx chain gave them
// before packages could sit in directories of their own (docs/Chain.md).
func SourcesCanonical(paths []ast.CXSourceFilePathText) ([]Source, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("the source files of the program are missing")
	}
	absolutes := make([]ast.CXSourceFilePathText, len(paths))
	for index, path := range paths {
		absolute, err := filepath.Abs(string(path))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		absolutes[index] = ast.CXSourceFilePathText(absolute)
	}
	root := filepath.Dir(string(absolutes[0]))
	for _, absolute := range absolutes[1:] {
		for filepath.Dir(root) != root {
			relative, err := filepath.Rel(root, string(absolute))
			if err == nil && filepath.IsLocal(relative) {
				break
			}
			root = filepath.Dir(root)
		}
	}
	sources := make([]Source, len(paths))
	for index, absolute := range absolutes {
		canonicalPath, err := filepath.Rel(root, string(absolute))
		if err != nil || !filepath.IsLocal(canonicalPath) {
			return nil, fmt.Errorf("%s: no directory holds every source file", paths[index])
		}
		sources[index] = Source{SourcePath: paths[index], SourceIndex: index, SourceName: ast.CXSourceFilePathText(filepath.ToSlash(canonicalPath))}
	}
	slices.SortStableFunc(sources, func(a, b Source) int { return cmp.Compare(a.SourceName, b.SourceName) })
	for index := 1; index < len(sources); index++ {
		if sources[index].SourceName == sources[index-1].SourceName {
			return nil, fmt.Errorf("%s is given twice", sources[index].SourceName)
		}
	}
	return sources, nil
}
