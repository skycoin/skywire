// Package dmsgscp pkg/dmsg/dmsgscp/list.go c3-net-dmsg
package dmsgscp

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// EntryKind says what a listed path is.
type EntryKind byte

// Entry kinds, as they are written on the wire.
const (
	EntryFile   EntryKind = 'F'
	EntryFolder EntryKind = 'D'
	// EntrySkipped is a link to a folder, a link to nothing, or a device.
	EntrySkipped EntryKind = 'S'
	// EntryUnreadable is a path the lister may not read.
	EntryUnreadable EntryKind = 'X'

	listEnd = 'E'
)

// listEntriesMax bounds the memory a list takes.
const listEntriesMax = 1_000_000

// Entry is one listed path. Path has forward slashes and is relative to the
// folder the host serves.
type Entry struct {
	Kind EntryKind
	// Size is the file size, and -1 when it is not known.
	Size int64
	Path string
}

// ErrPeerTooOld means the other visor does not know a request.
var ErrPeerTooOld = errors.New("the visor on the other side is too old for this, it needs an update")

var errListUnexpected = errors.New("dmsgscp: the other side listed a path that was not asked for")

// PatternWild reports whether p has wildcard characters.
func PatternWild(p string) bool { return strings.ContainsAny(p, `*?[`) }

// wirePathClean checks a path relative to the served folder and cleans it.
func wirePathClean(p string) (string, error) {
	if p == "" {
		return ".", nil
	}
	if err := validatePath(p); err != nil {
		return "", err
	}
	p = path.Clean(p)
	if !fs.ValidPath(p) {
		return "", ErrPathTraversal
	}
	return p, nil
}

// patternPaths returns the paths a pattern names. A path that exists as it is
// written is taken as it is, so a file called a[1] needs no escaping.
func patternPaths(fsys fs.FS, pattern string) ([]string, error) {
	_, err := fs.Stat(fsys, pattern)
	if err == nil {
		return []string{pattern}, nil
	}
	if !PatternWild(pattern) {
		return nil, err
	}
	found, err := fs.Glob(fsys, pattern)
	if err != nil {
		return nil, err
	}
	var matched []string
	for _, p := range found {
		if patternShows(pattern, p) {
			matched = append(matched, p)
		}
	}
	if len(matched) == 0 {
		return nil, fs.ErrNotExist
	}
	return matched, nil
}

// patternShows reports whether p matches pattern as in a shell, where a
// wildcard does not match the dot a hidden name starts with.
func patternShows(pattern, p string) bool {
	if matched, err := path.Match(pattern, p); err != nil || !matched {
		return false
	}
	names := strings.Split(p, "/")
	for i, part := range strings.Split(pattern, "/") {
		if PatternWild(part[:min(1, len(part))]) && strings.HasPrefix(names[i], ".") {
			return false
		}
	}
	return true
}

// entriesWalk calls add for top and, when recursive, for all that is in it. A
// link to a folder is not followed, as it could lead back to where it is.
func entriesWalk(fsys fs.FS, top string, recursive bool, add func(Entry) error) error {
	info, err := fs.Stat(fsys, top)
	switch {
	case err != nil:
		return add(Entry{Kind: EntryUnreadable, Path: top})
	case info.Mode().IsRegular():
		return add(Entry{Kind: EntryFile, Size: info.Size(), Path: top})
	case !info.IsDir():
		return add(Entry{Kind: EntrySkipped, Path: top})
	}
	if err := add(Entry{Kind: EntryFolder, Path: top}); err != nil || !recursive {
		return err
	}
	return fs.WalkDir(fsys, top, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return add(Entry{Kind: EntryUnreadable, Path: p})
		}
		if p == top {
			return nil
		}
		if d.IsDir() {
			return add(Entry{Kind: EntryFolder, Path: p})
		}
		info, err := fs.Stat(fsys, p)
		if err != nil || !info.Mode().IsRegular() {
			return add(Entry{Kind: EntrySkipped, Path: p})
		}
		return add(Entry{Kind: EntryFile, Size: info.Size(), Path: p})
	})
}

func entryWrite(w io.Writer, e Entry) error {
	if err := validatePath(e.Path); err != nil {
		// Such a name cannot be asked for either.
		e = Entry{Kind: EntryUnreadable, Path: strings.Map(func(r rune) rune {
			if r < ' ' || r == '\\' {
				return '?'
			}
			return r
		}, e.Path)}
		if validatePath(e.Path) != nil {
			return nil
		}
	}
	_, err := fmt.Fprintf(w, "%c%d %s\n", e.Kind, e.Size, e.Path)
	return err
}

// entryRead reads one entry. done is true at the end of the list.
func entryRead(r *bufio.Reader) (e Entry, done bool, err error) {
	line, err := lineRead(r)
	if err != nil {
		return Entry{}, false, err
	}
	if line == string(rune(listEnd)) {
		return Entry{}, true, nil
	}
	if len(line) < 4 {
		return Entry{}, false, ErrShortHeader
	}
	switch e.Kind = EntryKind(line[0]); e.Kind {
	case EntryFile, EntryFolder, EntrySkipped, EntryUnreadable:
	default:
		return Entry{}, false, fmt.Errorf("%w: %q", ErrUnknownRecord, line[:1])
	}
	size, p, _ := strings.Cut(line[1:], " ")
	if e.Size, err = strconv.ParseInt(size, 10, 64); err != nil || e.Size < 0 {
		return Entry{}, false, fmt.Errorf("%w: %q", ErrBadSize, size)
	}
	if err := validatePath(p); err != nil {
		return Entry{}, false, err
	}
	if !fs.ValidPath(p) {
		return Entry{}, false, ErrPathTraversal
	}
	e.Path = p
	return e, false, nil
}

// entryTop returns the part of p that pattern names, and false when p is not
// what was asked for. A host must not choose which files a download writes.
func entryTop(pattern, p string, recursive bool) (string, bool) {
	if pattern == "." {
		return ".", recursive || p == "."
	}
	depth := strings.Count(pattern, "/") + 1
	names := strings.Split(p, "/")
	if len(names) < depth || (len(names) > depth && !recursive) {
		return "", false
	}
	top := strings.Join(names[:depth], "/")
	return top, top == pattern || patternShows(pattern, top)
}

// List asks the host what a path or pattern names, with all that is in the
// folders when recursive. A host that does not know the request gives
// ErrPeerTooOld.
func (c *Client) List(pattern string, recursive bool) ([]Entry, error) {
	if c.conn == nil {
		return nil, errClientClosed
	}
	pattern, err := wirePathClean(pattern)
	if err != nil {
		return nil, err
	}
	role := RoleList
	if recursive {
		role = RoleTree
	}
	if err := c.roleWrite(role, pattern); err != nil {
		return nil, err
	}
	if _, err := ReadAck(c.reader); err != nil {
		return nil, peerErrorNamed(err)
	}
	var entries []Entry
	for {
		c.deadlineArm()
		e, done, err := entryRead(c.reader)
		if err != nil {
			return nil, fmt.Errorf("dmsgscp: read list: %w", err)
		}
		if done {
			return entries, nil
		}
		if _, expected := entryTop(pattern, e.Path, recursive); !expected {
			return nil, fmt.Errorf("%w: %q", errListUnexpected, e.Path)
		}
		if len(entries) == listEntriesMax {
			return nil, fmt.Errorf("dmsgscp: more than %d files", listEntriesMax)
		}
		entries = append(entries, e)
	}
}

func (c *Client) roleWrite(role, p string) error {
	// The host checks the rest of the path.
	if err := wireLineCheck(p); err != nil {
		return err
	}
	c.deadlineArm()
	if _, err := fmt.Fprintf(c.conn, "%s %s\n", role, p); err != nil {
		return fmt.Errorf("dmsgscp: write role line: %w", err)
	}
	return nil
}

func (c *Client) deadlineArm() {
	if c.idle > 0 {
		_ = c.conn.SetDeadline(time.Now().Add(c.idle)) //nolint:errcheck // a failure shows on the next read or write
	}
}

// peerErrorNamed turns the answer of a host without a role into ErrPeerTooOld.
func peerErrorNamed(err error) error {
	var fatal *FatalError
	if errors.As(err, &fatal) && strings.HasPrefix(fatal.Msg, roleUnknownText) {
		return ErrPeerTooOld
	}
	return err
}

// LocalError is a failure on this side that leaves the connection usable.
type LocalError struct{ Err error }

// Error implements error.
func (e *LocalError) Error() string { return e.Err.Error() }

// Unwrap returns the failure.
func (e *LocalError) Unwrap() error { return e.Err }

// localPattern splits an absolute path into a file system and a path in it.
func localPattern(abs string) (root, pattern string) {
	root = filepath.VolumeName(abs) + string(filepath.Separator)
	pattern = strings.Trim(filepath.ToSlash(strings.TrimPrefix(abs, root)), "/")
	if pattern == "" {
		pattern = "."
	}
	return root, pattern
}
