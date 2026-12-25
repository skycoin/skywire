package dmsgscp

import (
	"bufio"
	"context"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
)

// treeTo returns a Tree that copies to and from a host serving root. An older
// host has only the first two roles and answers one request a connection.
func treeTo(t *testing.T, root string, older bool) (tree *Tree, dials *int) {
	h := &Host{rootDir: root}
	log := logging.MustGetLogger("test")
	dials = new(int)
	return &Tree{Dial: func(ctx context.Context) (net.Conn, error) {
		*dials++
		ours, theirs := net.Pipe()
		t.Cleanup(func() { theirs.Close() }) //nolint:errcheck,gosec
		if !older {
			go h.serve(ctx, log, theirs)
			return ours, nil
		}
		go func() {
			defer theirs.Close() //nolint:errcheck
			r := bufio.NewReader(theirs)
			line, err := lineRead(r)
			if err != nil {
				return
			}
			if role, _, _ := strings.Cut(line, " "); role != RoleSource && role != RoleSink {
				_ = WriteFatal(theirs, `unknown role "`+role+`"`) //nolint:errcheck
				return
			}
			h.serveRole(ctx, log, theirs, r, line)
		}()
		return ours, nil
	}}, dials
}

// filesWrite makes files with their own path as the content. A path that ends
// with a slash is an empty folder.
func filesWrite(t *testing.T, root string, paths ...string) {
	for _, p := range paths {
		full := filepath.Join(root, p)
		if strings.HasSuffix(p, "/") {
			require.NoError(t, os.MkdirAll(full, 0o700))
			continue
		}
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o700))
		require.NoError(t, os.WriteFile(full, []byte(p), 0o600))
	}
}

// filesFound lists the files and empty folders in root.
func filesFound(t *testing.T, root string) []string {
	found := []string{}
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if !d.IsDir() {
			found = append(found, filepath.ToSlash(rel))
		} else if in, err := os.ReadDir(p); err == nil && len(in) == 0 && p != root {
			found = append(found, filepath.ToSlash(rel)+"/")
		}
		return nil
	}))
	sort.Strings(found)
	return found
}

var treeFiles = []string{"a.txt", "b.txt", ".hidden.txt", "c.log", "dir/x.txt", "dir/sub/y.txt", "dir/empty/", "a[1].txt"}

type treeCase struct {
	name      string
	recursive bool
	sources   []string
	dst       string
	// there is what the destination has before.
	there  []string
	want   []string
	failed string
	// dials is 0 when it does not matter.
	dials int
}

var treeCases = []treeCase{
	{name: "several", sources: []string{"a.txt", "c.log"}, dst: "to", want: []string{"to/a.txt", "to/c.log"}, dials: 1},
	{name: "wildcard", sources: []string{"*.txt"}, dst: "to", want: []string{"to/a.txt", "to/a[1].txt", "to/b.txt"}, dials: 1},
	{name: "wildcard for hidden", sources: []string{".*.txt"}, dst: "to/", want: []string{"to/.hidden.txt"}},
	{name: "wildcard in a folder", sources: []string{"d*/?.txt"}, dst: "to/", want: []string{"to/x.txt"}},
	{name: "name that looks like a wildcard", sources: []string{"a[1].txt"}, dst: "one", want: []string{"one"}},
	{name: "wildcard with a folder", sources: []string{"*"}, dst: "to", want: []string{"to/a.txt", "to/a[1].txt", "to/b.txt", "to/c.log"}, failed: "use -r"},
	{name: "nothing matches", sources: []string{"*.zip", "a.txt"}, dst: "to", want: []string{"to/a.txt"}, failed: "no such file"},
	{name: "folder to a new name", recursive: true, sources: []string{"dir"}, dst: "new", want: []string{"new/empty/", "new/sub/y.txt", "new/x.txt"}, dials: 1},
	{name: "folder into a folder", recursive: true, sources: []string{"dir"}, dst: "old", there: []string{"old/z"}, want: []string{"old/dir/empty/", "old/dir/sub/y.txt", "old/dir/x.txt", "old/z"}},
	{name: "folder into a new folder", recursive: true, sources: []string{"dir"}, dst: "to/", want: []string{"to/dir/empty/", "to/dir/sub/y.txt", "to/dir/x.txt"}},
	{name: "inside of a folder", recursive: true, sources: []string{"dir/."}, dst: "old", there: []string{"old/z"}, want: []string{"old/empty/", "old/sub/y.txt", "old/x.txt", "old/z"}},
	{name: "folder and file", recursive: true, sources: []string{"dir/sub", "a.txt"}, dst: "", want: []string{"a.txt", "sub/y.txt"}},
	{name: "one file is the way of a folder", recursive: true, sources: []string{"dir", "a.txt"}, dst: "to", there: []string{"to/dir"}, want: []string{"to/a.txt", "to/dir"}, failed: "dir"},
}

func TestTreeDownload(t *testing.T) {
	for _, c := range treeCases {
		t.Run(c.name, func(t *testing.T) {
			remote, local := t.TempDir(), t.TempDir()
			filesWrite(t, remote, treeFiles...)
			filesWrite(t, local, c.there...)
			tree, dials := treeTo(t, remote, false)
			tree.Recursive = c.recursive
			dst := filepath.Join(local, c.dst)
			if strings.HasSuffix(c.dst, "/") {
				dst += string(filepath.Separator)
			}
			res, err := tree.Download(context.Background(), c.sources, dst)
			require.NoError(t, err)
			treeResultCheck(t, c, res, filesFound(t, local), *dials)
		})
	}
}

func TestTreeUpload(t *testing.T) {
	for _, c := range treeCases {
		t.Run(c.name, func(t *testing.T) {
			remote, local := t.TempDir(), t.TempDir()
			filesWrite(t, local, treeFiles...)
			filesWrite(t, remote, c.there...)
			tree, dials := treeTo(t, remote, false)
			tree.Recursive = c.recursive
			t.Chdir(local)
			res, err := tree.Upload(context.Background(), c.sources, c.dst)
			require.NoError(t, err)
			treeResultCheck(t, c, res, filesFound(t, remote), *dials)
		})
	}
}

func treeResultCheck(t *testing.T, c treeCase, res TreeResult, found []string, dials int) {
	require.Equal(t, c.want, found, res)
	if c.failed == "" {
		require.Empty(t, res.Failed)
	} else {
		require.Contains(t, strings.Join(res.Failed, "\n"), c.failed)
	}
	if c.dials != 0 {
		require.Equal(t, c.dials, dials)
	}
}

func TestTreeProgress(t *testing.T) {
	remote, local := t.TempDir(), t.TempDir()
	filesWrite(t, remote, treeFiles...)
	tree, _ := treeTo(t, remote, false)
	tree.Recursive = true
	res, err := tree.Download(context.Background(), []string{"dir"}, filepath.Join(local, "to"))
	require.NoError(t, err)
	size := int64(len("dir/x.txt") + len("dir/sub/y.txt"))
	require.Equal(t, TreeResult{Files: 2, Bytes: size}, res)
	p := tree.Progress()
	require.Equal(t, TreeProgress{Copied: size, Size: size, File: "x.txt", FileNumber: 2, Files: 2}, p)
}

func TestTreeWithAnOlderHost(t *testing.T) {
	ctx := context.Background()
	remote, local := t.TempDir(), t.TempDir()
	filesWrite(t, local, treeFiles...)
	t.Chdir(local)

	tree, _ := treeTo(t, remote, true)
	res, err := tree.Upload(ctx, []string{"*.txt"}, "to")
	require.NoError(t, err)
	require.Empty(t, res.Failed)

	tree.Recursive = true
	res, err = tree.Upload(ctx, []string{"dir"}, "to/")
	require.NoError(t, err)
	require.Len(t, res.Failed, 1)
	require.Contains(t, res.Failed[0], "empty folder")
	require.Equal(t, []string{"to/a.txt", "to/a[1].txt", "to/b.txt", "to/dir/sub/y.txt", "to/dir/x.txt"}, filesFound(t, remote))
	_, err = tree.Upload(ctx, []string{"dir"}, "to")
	require.ErrorContains(t, err, "Write to/")

	_, err = tree.Download(ctx, []string{"to"}, "back")
	require.ErrorIs(t, err, ErrPeerTooOld)
	tree.Recursive = false
	res, err = tree.Download(ctx, []string{"to/a.txt", "to/a[1].txt", "to/*.txt"}, "back")
	require.NoError(t, err)
	require.Equal(t, 2, res.Files)
	require.Len(t, res.Failed, 1)
	require.Contains(t, res.Failed[0], "wildcards")
}

func TestTreeLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a right on Windows")
	}
	remote, local := t.TempDir(), t.TempDir()
	filesWrite(t, remote, "dir/f")
	require.NoError(t, os.Symlink("f", filepath.Join(remote, "dir/file")))
	require.NoError(t, os.Symlink("..", filepath.Join(remote, "dir/up")))
	require.NoError(t, os.Symlink("nowhere", filepath.Join(remote, "dir/lost")))
	tree, _ := treeTo(t, remote, false)
	tree.Recursive = true
	res, err := tree.Download(context.Background(), []string{"dir"}, local)
	require.NoError(t, err)
	require.Equal(t, []string{"dir/f", "dir/file"}, filesFound(t, local))
	require.Equal(t, []string{"dir/lost", "dir/up"}, res.Skipped)
}

// A host must not choose which files a download writes (CVE-2019-6111).
func TestListRefusesUnaskedPaths(t *testing.T) {
	for _, c := range []struct {
		pattern   string
		recursive bool
		answer    string
	}{
		{"*.txt", false, "F1 .bashrc"},
		{"*", false, "F1 .bashrc"},
		{"*", false, "F1 a/b"},
		{"a", false, "F1 b"},
		{"a", true, "F1 b/a"},
		{"a", true, "F1 a/../../b"},
		{"*", true, "F1 ../b"},
		{"*", true, "F1 /etc/passwd"},
		{"a", true, "F1 a//b"},
		{"a", false, "F-1 a"},
	} {
		ours, host := net.Pipe()
		go func() {
			defer host.Close()                                     //nolint:errcheck
			_, _ = lineRead(bufio.NewReader(host))                 //nolint:errcheck
			_, _ = host.Write([]byte("\x00" + c.answer + "\nE\n")) //nolint:errcheck
		}()
		entries, err := NewClient(ours, [33]byte{}).List(c.pattern, c.recursive)
		require.Error(t, err, c)
		require.Empty(t, entries)
	}
}

// A single upload to an existing folder goes into it, and an older client
// still gets an error.
func TestUploadIntoAFolder(t *testing.T) {
	remote, local := t.TempDir(), t.TempDir()
	filesWrite(t, remote, "to/")
	filesWrite(t, local, "f", "to")
	tree, _ := treeTo(t, remote, false)
	upload := func(from, to string) error {
		conn, err := tree.Dial(context.Background())
		require.NoError(t, err)
		c := NewClient(conn, tree.Remote)
		defer c.Close() //nolint:errcheck
		return c.Upload(filepath.Join(local, from), to)
	}
	require.NoError(t, upload("f", "to"))
	require.NoError(t, upload("f", "new/"))
	require.Error(t, upload("to", "to"))
	require.Equal(t, []string{"new/f", "to/f"}, filesFound(t, remote))
}
