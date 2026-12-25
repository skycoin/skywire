// Package dmsgscp pkg/dmsg/dmsgscp/tree.go c3-net-dmsg
package dmsgscp

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// Tree copies several files, folders and what a wildcard pattern names. It
// uses one connection when the host keeps it open, and else one for each file.
type Tree struct {
	// Dial connects to the host.
	Dial   func(context.Context) (net.Conn, error)
	Remote cipher.PubKey
	// Idle ends the copy after this long without progress. 0 means
	// DefaultIdleTimeout.
	Idle time.Duration
	// Recursive copies folders with all that is in them.
	Recursive bool

	client     *Client
	clientStop func() bool
	// kept is set when the host answers more than one request a connection.
	kept   bool
	copied atomic.Int64

	mu      sync.Mutex
	current TreeProgress
}

// TreeProgress is how far a Tree is.
type TreeProgress struct {
	Copied, Size int64
	// File is the running file, the FileNumber-th of Files.
	File              string
	FileNumber, Files int
}

// TreeResult is what a Tree did.
type TreeResult struct {
	Files int
	Bytes int64
	// Skipped names links to folders, devices and the like, which are left out.
	Skipped []string
	// Failed says for each path that was not copied why.
	Failed []string
}

func (r *TreeResult) fail(p string, err error) {
	r.Failed = append(r.Failed, fmt.Sprintf("%s: %v", p, err))
}

var (
	errFolder     = errors.New("it is a folder, use -r to copy it")
	errUnreadable = errors.New("it cannot be read")
	errNoSuch     = errors.New(notFoundText)
)

// treeItem is a file or folder to copy from one side to the other.
type treeItem struct {
	entry    Entry
	from, to string
}

// treeSource is what one source names.
type treeSource struct {
	// contents means the inside of the folder, not the folder itself.
	contents bool
	pattern  string
	entries  []Entry
	// from gives the path of an entry on the side that has it.
	from func(entryPath string) string
}

// Progress returns how far the copy is. It may be called while it runs.
func (t *Tree) Progress() TreeProgress {
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.current
	p.Copied = t.copied.Load()
	return p
}

// Download copies what sources name on the host to localDst. That is the name
// of the copy, or a folder to copy into when it exists as one, ends with a
// separator, or there is more than one thing to copy.
func (t *Tree) Download(ctx context.Context, sources []string, localDst string) (TreeResult, error) {
	defer t.close()
	var res TreeResult
	var found []treeSource
	for _, source := range sources {
		s := treeSource{contents: folderInside(source), from: func(p string) string { return p }}
		var err error
		if s.pattern, err = wirePathClean(source); err != nil {
			res.fail(source, fmt.Errorf("%w (a path on the other side starts in the folder it serves)", err))
			continue
		}
		s.entries, err = t.list(ctx, s.pattern)
		var fatal *FatalError
		switch {
		case errors.Is(err, ErrPeerTooOld) && t.Recursive:
			return res, fmt.Errorf("cannot copy folders: %w", err)
		case errors.Is(err, ErrPeerTooOld):
			// It may still be the plain name of a file.
			s.entries = []Entry{{Kind: EntryFile, Size: -1, Path: s.pattern}}
		case errors.As(err, &fatal):
			res.fail(source, errors.New(fatal.Msg))
			continue
		case err != nil:
			return res, err
		}
		found = append(found, s)
	}

	info, err := os.Stat(localDst)
	into := folderNamed(filepath.ToSlash(localDst)) || err == nil && info.IsDir() || len(sources) > 1 || t.topsCount(found) > 1
	if into && err == nil && !info.IsDir() {
		return res, fmt.Errorf("%s is a file, several files need a folder", localDst)
	}
	items := t.items(found, into, &res, func(rel string) (string, error) {
		if rel == "" {
			return localDst, nil
		}
		local := filepath.FromSlash(rel)
		if !filepath.IsLocal(local) {
			return "", errors.New("this system does not allow the name")
		}
		return filepath.Join(localDst, local), nil
	})
	folderMake := func(p string) error {
		if err := os.MkdirAll(p, 0700); err != nil {
			return &LocalError{err}
		}
		return nil
	}
	err = t.run(ctx, items, &res, treeCopy{
		single: func(c *Client, it treeItem) error {
			if it.entry.Kind == EntryFolder {
				return folderMake(it.to)
			}
			err := c.Download(it.from, it.to)
			if it.entry.Size < 0 && PatternWild(it.from) && peerFailed(err) {
				return &LocalError{fmt.Errorf("wildcards: %w", ErrPeerTooOld)}
			}
			return err
		},
		request: func(c *Client, it treeItem) (*batchRequest, error) {
			if it.entry.Kind == EntryFolder {
				return nil, folderMake(it.to)
			}
			return c.getRequest(it.from, it.to)
		},
	})
	return res, err
}

// Upload copies what the local sources name to remoteDst, which means the same
// as localDst does for Download.
func (t *Tree) Upload(ctx context.Context, sources []string, remoteDst string) (TreeResult, error) {
	defer t.close()
	var res TreeResult
	dst, err := wirePathClean(remoteDst)
	if err != nil {
		return res, fmt.Errorf("%s: %w (a path on the other side starts in the folder it serves)", remoteDst, err)
	}
	var found []treeSource
	for _, source := range sources {
		abs, err := filepath.Abs(source)
		if err != nil {
			return res, err
		}
		root, pattern := localPattern(abs)
		s := treeSource{
			contents: folderInside(filepath.ToSlash(source)),
			pattern:  pattern,
			from:     func(p string) string { return filepath.Join(root, filepath.FromSlash(p)) },
		}
		fsys := os.DirFS(root)
		tops, err := patternPaths(fsys, pattern)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				err = errNoSuch
			}
			res.fail(source, err)
			continue
		}
		for _, top := range tops {
			if err := ctx.Err(); err != nil {
				return res, err
			}
			if err := entriesWalk(fsys, top, t.Recursive, func(e Entry) error {
				s.entries = append(s.entries, e)
				return nil
			}); err != nil {
				return res, err
			}
		}
		found = append(found, s)
	}
	if len(found) == 0 {
		return res, nil
	}

	several := len(sources) > 1 || t.topsCount(found) > 1
	into := folderNamed(remoteDst) || several
	there, err := t.list1(ctx, dst)
	switch {
	case errors.Is(err, ErrPeerTooOld):
		if s := found[0]; !into && !s.contents && len(s.entries) > 0 && s.entries[0].Kind == EntryFolder && t.Recursive {
			return res, fmt.Errorf("the visor on the other side is too old to say whether %s is a folder there. Write %s/ to copy into it", dst, dst)
		}
	case err != nil && !peerFailed(err):
		return res, err
	case there != nil && there.Kind == EntryFolder:
		into = true
	case there != nil && several:
		return res, fmt.Errorf("%s is a file on the other side, several files need a folder", dst)
	}
	items := t.items(found, into, &res, func(rel string) (string, error) { return path.Join(dst, rel), nil })
	filled := map[string]bool{}
	for _, it := range items {
		filled[path.Dir(it.to)] = true
	}
	err = t.run(ctx, items, &res, treeCopy{
		single: func(c *Client, it treeItem) error {
			if it.entry.Kind != EntryFolder {
				return c.Upload(it.from, it.to)
			}
			// An older host makes a folder with the first file in it.
			if filled[it.to] {
				return nil
			}
			return &LocalError{fmt.Errorf("empty folder: %w", ErrPeerTooOld)}
		},
		request: func(c *Client, it treeItem) (*batchRequest, error) {
			if it.entry.Kind == EntryFolder {
				return c.mkdirRequest(it.to)
			}
			return c.putRequest(it.from, it.to)
		},
	})
	return res, err
}

// folderInside reports whether source means the inside of a folder.
func folderInside(source string) bool {
	return source == "" || source == "." || strings.HasSuffix(source, "/.")
}

func (t *Tree) topsCount(found []treeSource) int {
	tops := map[string]bool{}
	for i, s := range found {
		for _, e := range s.entries {
			if top, ok := entryTop(s.pattern, e.Path, t.Recursive); ok {
				tops[fmt.Sprint(i, top)] = true
			}
		}
	}
	return len(tops)
}

// items gives each found entry its place under the destination, and notes what
// is not copied.
func (t *Tree) items(found []treeSource, into bool, res *TreeResult, place func(rel string) (string, error)) []treeItem {
	var items []treeItem
	for _, s := range found {
		for _, e := range s.entries {
			from := s.from(e.Path)
			switch {
			case e.Kind == EntryFolder && !t.Recursive:
				res.fail(from, errFolder)
				continue
			case e.Kind == EntryUnreadable:
				res.fail(from, errUnreadable)
				continue
			case e.Kind == EntrySkipped:
				res.Skipped = append(res.Skipped, from)
				continue
			}
			top, _ := entryTop(s.pattern, e.Path, t.Recursive)
			rel := strings.TrimPrefix(strings.TrimPrefix(e.Path, top), "/")
			if top == "." {
				rel = strings.TrimPrefix(e.Path, ".")
				if e.Path != "." {
					rel = e.Path
				}
			}
			if into && !s.contents && top != "." {
				rel = path.Join(path.Base(top), rel)
			}
			to, err := place(rel)
			if err != nil {
				res.fail(from, err)
				continue
			}
			items = append(items, treeItem{entry: e, from: from, to: to})
		}
	}
	return items
}

// treeCopy is how one direction copies.
type treeCopy struct {
	// single copies an item and waits for it.
	single func(*Client, treeItem) error
	// request makes the request for an item. It is nil when the item is done.
	request func(*Client, treeItem) (*batchRequest, error)
}

// errOutgrown means that a file is too large for a batch by now.
var errOutgrown = errors.New("dmsgscp: file grew")

// run copies the items. A file one side refuses does not stop the rest, and a
// lost connection does.
func (t *Tree) run(ctx context.Context, items []treeItem, res *TreeResult, how treeCopy) error {
	var files, number int
	var size, before int64
	for _, it := range items {
		if it.entry.Kind == EntryFile {
			files++
			size += max(it.entry.Size, 0)
		}
	}
	begin := func(it treeItem) {
		if it.entry.Kind == EntryFile {
			number++
		}
		before = t.copied.Load()
		t.mu.Lock()
		t.current = TreeProgress{Size: size, File: path.Base(it.entry.Path), FileNumber: number, Files: files}
		t.mu.Unlock()
	}
	settle := func(it treeItem, err error) error {
		copied := t.copied.Load() - before
		if it.entry.Size < 0 {
			size += copied
		}
		var local *LocalError
		switch {
		case err == nil && it.entry.Kind == EntryFile:
			res.Files++
			res.Bytes += copied
		case err == nil:
		case peerFailed(err), errors.As(err, &local):
			res.fail(it.from, err)
		default:
			return treeStopped(fmt.Errorf("%s: %w", it.from, err), res.Files, files)
		}
		return nil
	}
	single := func(it treeItem) error {
		var c *Client
		if it.entry.Kind == EntryFile {
			var err error
			if c, err = t.connected(ctx); err != nil {
				return treeStopped(err, res.Files, files)
			}
		}
		begin(it)
		err := settle(it, how.single(c, it))
		if !t.kept {
			t.close()
		}
		return err
	}
	for len(items) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := 0
		if t.kept {
			n = batchLen(items)
		}
		if n == 0 {
			if err := single(items[0]); err != nil {
				return err
			}
			items = items[1:]
			continue
		}
		c, err := t.connected(ctx)
		if err != nil {
			return treeStopped(err, res.Files, files)
		}
		var requests []batchRequest
		var asked, outgrown []treeItem
		for _, it := range items[:n] {
			q, err := how.request(c, it)
			switch {
			case errors.Is(err, errOutgrown):
				outgrown = append(outgrown, it)
			case err != nil || q == nil:
				begin(it)
				if err := settle(it, err); err != nil {
					return err
				}
			default:
				requests, asked = append(requests, *q), append(asked, it)
			}
		}
		if len(asked) > 0 {
			begin(asked[0])
		}
		if err := c.batchRun(requests, func(i int, err error) error {
			if err := settle(asked[i], err); err != nil {
				return err
			}
			if i+1 < len(asked) {
				begin(asked[i+1])
			}
			return nil
		}); err != nil {
			return err
		}
		for _, it := range outgrown {
			if err := single(it); err != nil {
				return err
			}
		}
		items = items[n:]
	}
	return nil
}

// batchLen is how many of the next items go in one batch.
func batchLen(items []treeItem) int {
	var size int64
	for i, it := range items {
		size += it.entry.Size
		if i == batchItems || it.entry.Size > batchFileSize || size > batchSize {
			return i
		}
	}
	return len(items)
}

func treeStopped(err error, done, files int) error {
	if files < 2 {
		return err
	}
	return fmt.Errorf("stopped after %d of %d files: %w", done, files, err)
}

func peerFailed(err error) bool {
	var fatal *FatalError
	return errors.As(err, &fatal)
}

// list asks the host for entries, and learns whether it keeps a connection.
func (t *Tree) list(ctx context.Context, pattern string) ([]Entry, error) {
	c, err := t.connected(ctx)
	if err != nil {
		return nil, err
	}
	entries, err := c.List(pattern, t.Recursive)
	if t.kept = !errors.Is(err, ErrPeerTooOld); !t.kept {
		t.close()
	}
	return entries, err
}

// list1 asks what p itself is on the host. It is nil when only a pattern
// matched.
func (t *Tree) list1(ctx context.Context, p string) (*Entry, error) {
	c, err := t.connected(ctx)
	if err != nil {
		return nil, err
	}
	entries, err := c.List(p, false)
	if t.kept = !errors.Is(err, ErrPeerTooOld); !t.kept {
		t.close()
	}
	if err != nil || len(entries) == 0 || entries[0].Path != p {
		return nil, err
	}
	return &entries[0], nil
}

func (t *Tree) connected(ctx context.Context) (*Client, error) {
	if t.client != nil {
		return t.client, nil
	}
	conn, err := t.Dial(ctx)
	if err != nil {
		return nil, err
	}
	c := NewClient(conn, t.Remote)
	c.SetIdleTimeout(t.Idle)
	c.copied = &t.copied
	t.client, t.clientStop = c, c.CloseOnDone(ctx)
	return c, nil
}

func (t *Tree) close() {
	if t.client != nil {
		t.clientStop()
		_ = t.client.Close() //nolint:errcheck
		t.client = nil
	}
}
