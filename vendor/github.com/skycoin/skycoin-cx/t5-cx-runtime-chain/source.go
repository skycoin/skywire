package chain

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// Source is one source file of a chain program: the path it is read
// from, its place in the paths given and the name the compiled program
// stores for it.
type Source struct {
	SourcePath  string
	SourceIndex int
	SourceName  string
}

// SourcesCanonical names each file of paths by its path relative to the
// deepest directory that holds them all, with / between directories, and
// returns them sorted by that name, the order a chain compiles them in. The
// files of one directory keep their base names, as cx chain gave them
// before packages could sit in directories of their own (docs/Chain.md).
func SourcesCanonical(paths []string) ([]Source, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("the source files of the program are missing")
	}
	directories := make([][]string, len(paths))
	absolutes := make([]string, len(paths))
	for index, path := range paths {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		absolutes[index] = absolute
		directories[index] = strings.Split(filepath.Dir(absolute), string(filepath.Separator))
	}
	common := directories[0]
	for _, directory := range directories[1:] {
		length := 0
		for length < len(common) && length < len(directory) && common[length] == directory[length] {
			length++
		}
		common = common[:length]
	}
	root := strings.Join(common, string(filepath.Separator))
	if len(common) == 1 {
		root += string(filepath.Separator)
	}
	sources := make([]Source, len(paths))
	for index, absolute := range absolutes {
		name, err := filepath.Rel(root, absolute)
		if err != nil || !filepath.IsLocal(name) {
			return nil, fmt.Errorf("%s: no directory holds every source file", paths[index])
		}
		sources[index] = Source{SourcePath: paths[index], SourceIndex: index, SourceName: filepath.ToSlash(name)}
	}
	slices.SortStableFunc(sources, func(a, b Source) int { return strings.Compare(a.SourceName, b.SourceName) })
	for index := 1; index < len(sources); index++ {
		if sources[index].SourceName == sources[index-1].SourceName {
			return nil, fmt.Errorf("%s is given twice", sources[index].SourceName)
		}
	}
	return sources, nil
}
