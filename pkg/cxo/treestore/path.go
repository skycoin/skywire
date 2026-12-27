// Package treestore pkg/cxo/treestore/path.go c2-net-cxo
//
// Paths are slash separated and "" is the root. Segments are non-empty and cannot hold "/",
// with no escaping, which keeps the parser simple.
package treestore

import (
	"errors"
	"slices"
	"strings"
)

// ErrInvalidPath is returned by SplitPath / JoinPath when a path
// contains an empty segment (e.g. leading/trailing slash, or "//").
var ErrInvalidPath = errors.New("treestore: invalid path (empty segment)")

// SplitPath splits a path into segments, nil for "". One trailing slash is allowed, and
// any other empty segment returns ErrInvalidPath.
func SplitPath(path string) ([]string, error) {
	if path == "" {
		return nil, nil
	}
	path = strings.TrimSuffix(path, "/")
	if path == "" {
		// The original was just "/" — also valid, equivalent to root.
		return nil, nil
	}
	segs := strings.Split(path, "/")
	if slices.Contains(segs, "") {
		return nil, ErrInvalidPath
	}
	return segs, nil
}

// JoinPath joins segments back into a path. Inverse of SplitPath.
// Returns ErrInvalidPath if any segment is empty or contains '/'.
func JoinPath(segs ...string) (string, error) {
	for _, s := range segs {
		if s == "" || strings.Contains(s, "/") {
			return "", ErrInvalidPath
		}
	}
	return strings.Join(segs, "/"), nil
}

// HasPrefix reports whether path is at or under prefix, matching whole segments. A trailing
// slash on the prefix is ignored, and an invalid prefix matches nothing.
func HasPrefix(path, prefix string) bool {
	if prefix == "" {
		return true
	}
	if prefix[len(prefix)-1] == '/' {
		prefix = prefix[:len(prefix)-1]
	}
	if prefix == "" {
		// Caller passed "/" — treat as "match anything".
		return true
	}
	if path == prefix {
		return true
	}
	// Segment-aware: require the next char after the prefix to be
	// the path separator so "tiers/d" doesn't match "tiers/dmsg".
	return len(path) > len(prefix) && path[len(prefix)] == '/' && path[:len(prefix)] == prefix
}
