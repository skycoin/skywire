// Package presets pkg/router/policy/presets/presets.go c2-net-routing
//
// Embedded Starlark presets selected as "preset:<name>". Each *.star file here is one, named
// by its filename.
package presets

import (
	"embed"
	"io/fs"
	"slices"
	"strings"
)

//go:embed *.star
var fsys embed.FS

var registry = loadRegistry()

func loadRegistry() map[string]string {
	m := map[string]string{}
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return m
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".star") {
			continue
		}
		b, err := fsys.ReadFile(e.Name())
		if err != nil {
			continue
		}
		m[strings.TrimSuffix(e.Name(), ".star")] = string(b)
	}
	return m
}

// Source returns the embedded Starlark source for a preset name, if it exists.
func Source(name string) (string, bool) {
	s, ok := registry[name]
	return s, ok
}

// Names returns the available preset names, sorted.
func Names() []string {
	names := make([]string, 0, len(registry))
	for n := range registry {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}
