// Package ptyfsdocuments pkg/ptyfsdocuments/provider.go c3-vis-pty
//
// Serves pty fs mounts to a document provider, such as an Android
// DocumentsProvider, where no FUSE mount is possible. Each mount is one root.
// Document IDs are the escaped mount dir followed by the path under the
// remote root, so a root's top directory is "<escaped dir>/".
//
// The package is plain Go. A platform bridge (Gio JNI, or the mobile app's
// own provider) calls the Provider methods and learns of root changes
// through RootsChangedNotify.
package ptyfsdocuments

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"

	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// Root is one mount as a document provider root.
type Root struct {
	ID string
	// DocumentID is the ID of the root's top directory.
	DocumentID string
	Title      string
	// Summary names the peer and the remote directory.
	Summary  string
	Writable bool
}

// Document is a file or directory under a root.
type Document struct {
	ID       string
	Name     string
	Dir      bool
	Size     int64
	ModTime  time.Time
	Writable bool
}

// Provider holds the mounts being served. The zero value is not usable; use
// NewProvider.
type Provider struct {
	mu           sync.Mutex
	roots        map[string]*root
	rootsChanged func()
	// rootsGeneration counts root additions and removals, for callers that
	// poll instead of taking the single RootsChangedNotify callback.
	rootsGeneration uint64
}

// RootsGeneration returns a number that changes whenever a root is added or
// removed.
func (p *Provider) RootsGeneration() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rootsGeneration
}

// NewProvider returns a Provider with no roots.
func NewProvider() *Provider {
	return &Provider{roots: map[string]*root{}}
}

// RootsChangedNotify sets f to be called after a root is added or removed.
func (p *Provider) RootsChangedNotify(f func()) {
	p.mu.Lock()
	p.rootsChanged = f
	p.mu.Unlock()
}

// root is one mount and its sftp session, opened on first use and opened
// again after it drops.
type root struct {
	id         string
	mount      visorconfig.PtyFsMount
	remoteRoot string
	dial       func() (io.ReadWriteCloser, error)

	mu     sync.Mutex
	client *sftp.Client
}

// RootRun serves m as a root until ctx ends. dial opens the peer's sftp
// subsystem. The root is listed at once; the peer is dialed on first use,
// so an unreachable peer shows as an error when browsed.
func (p *Provider) RootRun(ctx context.Context, m visorconfig.PtyFsMount, dial func() (io.ReadWriteCloser, error)) error {
	remoteRoot := path.Clean(m.RemoteRoot)
	if m.RemoteRoot == "" {
		remoteRoot = "/"
	}
	r := &root{id: RootID(m.Dir), mount: m, remoteRoot: remoteRoot, dial: dial}
	p.mu.Lock()
	if _, ok := p.roots[r.id]; ok {
		p.mu.Unlock()
		return fmt.Errorf("ptyfs documents: %s is served already", m.Dir)
	}
	p.roots[r.id] = r
	p.rootsGeneration++
	p.mu.Unlock()
	p.rootsChangedCall()

	<-ctx.Done()

	p.mu.Lock()
	delete(p.roots, r.id)
	p.rootsGeneration++
	p.mu.Unlock()
	r.sessionDrop(nil)
	p.rootsChangedCall()
	return nil
}

func (p *Provider) rootsChangedCall() {
	p.mu.Lock()
	f := p.rootsChanged
	p.mu.Unlock()
	if f != nil {
		f()
	}
}

// Roots lists the roots, sorted by ID.
func (p *Provider) Roots() []Root {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]Root, 0, len(p.roots))
	for _, r := range p.roots {
		out = append(out, Root{
			ID:         r.id,
			DocumentID: r.id + "/",
			Title:      "Skywire " + path.Base(r.mount.Dir),
			Summary:    r.mount.PK.String() + ":" + r.remoteRoot,
			Writable:   !r.mount.ReadOnly,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// resolve splits a document ID into its root and its path under the root,
// which starts with "/".
func (p *Provider) resolve(id string) (*root, string, error) {
	i := strings.IndexByte(id, '/')
	if i < 0 {
		return nil, "", fmt.Errorf("ptyfs documents: bad document id %q", id)
	}
	p.mu.Lock()
	r := p.roots[id[:i]]
	p.mu.Unlock()
	if r == nil {
		return nil, "", fmt.Errorf("ptyfs documents: no root for %q: %w", id, fs.ErrNotExist)
	}
	return r, path.Clean(id[i:]), nil
}

func (r *root) remote(rel string) string { return path.Join(r.remoteRoot, rel) }

func (r *root) documentID(rel string) string {
	if rel == "/" {
		return r.id + "/"
	}
	return r.id + rel
}

func (r *root) document(rel string, fi os.FileInfo) Document {
	name := path.Base(rel)
	if rel == "/" {
		name = path.Base(r.mount.Dir)
	}
	return Document{
		ID:       r.documentID(rel),
		Name:     name,
		Dir:      fi.IsDir(),
		Size:     fi.Size(),
		ModTime:  fi.ModTime(),
		Writable: !r.mount.ReadOnly,
	}
}

func (r *root) session() (*sftp.Client, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client != nil {
		return r.client, nil
	}
	rwc, err := r.dial()
	if err != nil {
		return nil, fmt.Errorf("ptyfs documents: dial %s: %w", r.mount.PK, err)
	}
	c, err := sftp.NewClientPipe(rwc, rwc)
	if err != nil {
		_ = rwc.Close() //nolint:errcheck
		return nil, fmt.Errorf("ptyfs documents: sftp handshake with %s: %w", r.mount.PK, err)
	}
	r.client = c
	return c, nil
}

// sessionDrop closes the session if it is still c, or whatever it is when c
// is nil.
func (r *root) sessionDrop(c *sftp.Client) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client != nil && (c == nil || r.client == c) {
		_ = r.client.Close() //nolint:errcheck
		r.client = nil
	}
}

// sessionLost reports whether err means the session is gone rather than
// that the operation failed.
func sessionLost(err error) bool {
	if err == nil {
		return false
	}
	var se *sftp.StatusError
	if errors.As(err, &se) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) || errors.Is(err, fs.ErrExist) {
		return false
	}
	return true
}

// do runs op on the session, once more on a new session when it dropped.
func (r *root) do(op func(c *sftp.Client) error) error {
	for attempt := 0; ; attempt++ {
		c, err := r.session()
		if err != nil {
			return err
		}
		err = op(c)
		if !sessionLost(err) || attempt > 0 {
			return err
		}
		r.sessionDrop(c)
	}
}

// Document describes the document id.
func (p *Provider) Document(id string) (Document, error) {
	r, rel, err := p.resolve(id)
	if err != nil {
		return Document{}, err
	}
	var d Document
	err = r.do(func(c *sftp.Client) error {
		fi, err := c.Stat(r.remote(rel))
		if err != nil {
			return err
		}
		d = r.document(rel, fi)
		return nil
	})
	return d, err
}

// Children lists the directory id.
func (p *Provider) Children(id string) ([]Document, error) {
	r, rel, err := p.resolve(id)
	if err != nil {
		return nil, err
	}
	var out []Document
	err = r.do(func(c *sftp.Client) error {
		fis, err := c.ReadDir(r.remote(rel))
		if err != nil {
			return err
		}
		out = make([]Document, 0, len(fis))
		for _, fi := range fis {
			if fi.Mode()&fs.ModeSymlink != 0 {
				// Show what the link points at, as a file manager expects.
				if st, err := c.Stat(r.remote(path.Join(rel, fi.Name()))); err == nil {
					fi = st
				}
			}
			out = append(out, r.document(path.Join(rel, fi.Name()), fi))
		}
		return nil
	})
	return out, err
}

// File is an open document.
type File struct {
	f        *sftp.File
	writable bool
}

// Size returns the file's current size.
func (f *File) Size() (int64, error) {
	fi, err := f.f.Stat()
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

// ReadAt reads at off. It returns io.EOF at the end, as io.ReaderAt does.
func (f *File) ReadAt(b []byte, off int64) (int, error) { return f.f.ReadAt(b, off) }

// WriteAt writes at off.
func (f *File) WriteAt(b []byte, off int64) (int, error) {
	if !f.writable {
		return 0, fs.ErrPermission
	}
	return f.f.WriteAt(b, off)
}

// Writable reports whether the file was opened for writing.
func (f *File) Writable() bool { return f.writable }

// Sync flushes the file on the peer. A peer without fsync support is not an
// error, there is nothing more to do there.
func (f *File) Sync() error {
	err := f.f.Sync()
	var se *sftp.StatusError
	if errors.As(err, &se) && se.FxCode() == sftp.ErrSSHFxOpUnsupported {
		return nil
	}
	return err
}

// Close closes the file.
func (f *File) Close() error { return f.f.Close() }

// openFlags maps an Android open mode ("r", "w", "wt", "wa", "rw", "rwt") to
// os flags. "w" alone truncates, as the platform's own providers do.
func openFlags(mode string) (int, bool, error) {
	read := strings.Contains(mode, "r")
	write := strings.Contains(mode, "w")
	var flags int
	switch {
	case read && write:
		flags = os.O_RDWR
	case write:
		flags = os.O_WRONLY
	case read:
		flags = os.O_RDONLY
	default:
		return 0, false, fmt.Errorf("ptyfs documents: bad open mode %q", mode)
	}
	if strings.Contains(mode, "t") || mode == "w" {
		flags |= os.O_TRUNC
	}
	if strings.Contains(mode, "a") {
		flags |= os.O_APPEND
	}
	return flags, write, nil
}

// Open opens the document id with an Android open mode.
func (p *Provider) Open(id, mode string) (*File, error) {
	r, rel, err := p.resolve(id)
	if err != nil {
		return nil, err
	}
	flags, write, err := openFlags(mode)
	if err != nil {
		return nil, err
	}
	if write && r.mount.ReadOnly {
		return nil, fmt.Errorf("ptyfs documents: %s is read only: %w", r.mount.Dir, fs.ErrPermission)
	}
	var f *sftp.File
	err = r.do(func(c *sftp.Client) error {
		var err error
		f, err = c.OpenFile(r.remote(rel), flags)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &File{f: f, writable: write}, nil
}

func nameCheck(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsRune(name, '/') {
		return fmt.Errorf("ptyfs documents: bad name %q", name)
	}
	return nil
}

// Create makes a file, or a directory when dir is set, named name in the
// directory parentID, and returns its ID.
func (p *Provider) Create(parentID, name string, dir bool) (string, error) {
	r, rel, err := p.resolve(parentID)
	if err != nil {
		return "", err
	}
	if err := nameCheck(name); err != nil {
		return "", err
	}
	if r.mount.ReadOnly {
		return "", fmt.Errorf("ptyfs documents: %s is read only: %w", r.mount.Dir, fs.ErrPermission)
	}
	child := path.Join(rel, name)
	err = r.do(func(c *sftp.Client) error {
		// sftp reports mkdir over an existing name as a generic failure.
		if _, err := c.Lstat(r.remote(child)); err == nil {
			return fmt.Errorf("ptyfs documents: %s: %w", name, fs.ErrExist)
		}
		if dir {
			return c.Mkdir(r.remote(child))
		}
		f, err := c.OpenFile(r.remote(child), os.O_WRONLY|os.O_CREATE|os.O_EXCL)
		if err != nil {
			return err
		}
		return f.Close()
	})
	if err != nil {
		return "", err
	}
	return r.documentID(child), nil
}

// Delete removes the document id, a directory with all it holds.
func (p *Provider) Delete(id string) error {
	r, rel, err := p.resolve(id)
	if err != nil {
		return err
	}
	if rel == "/" {
		return errors.New("ptyfs documents: the root itself cannot be deleted")
	}
	if r.mount.ReadOnly {
		return fmt.Errorf("ptyfs documents: %s is read only: %w", r.mount.Dir, fs.ErrPermission)
	}
	return r.do(func(c *sftp.Client) error { return c.RemoveAll(r.remote(rel)) })
}

// Rename gives the document id a new name in the same directory and returns
// its new ID.
func (p *Provider) Rename(id, name string) (string, error) {
	r, rel, err := p.resolve(id)
	if err != nil {
		return "", err
	}
	if err := nameCheck(name); err != nil {
		return "", err
	}
	if rel == "/" {
		return "", errors.New("ptyfs documents: the root itself cannot be renamed")
	}
	if r.mount.ReadOnly {
		return "", fmt.Errorf("ptyfs documents: %s is read only: %w", r.mount.Dir, fs.ErrPermission)
	}
	to := path.Join(path.Dir(rel), name)
	err = r.do(func(c *sftp.Client) error { return c.Rename(r.remote(rel), r.remote(to)) })
	if err != nil {
		return "", err
	}
	return r.documentID(to), nil
}

// IsChild reports whether id is inside the directory parentID, at any depth.
func (p *Provider) IsChild(parentID, id string) bool {
	pr, prel, err := p.resolve(parentID)
	if err != nil {
		return false
	}
	r, rel, err := p.resolve(id)
	if err != nil || r != pr {
		return false
	}
	if prel == "/" {
		return true
	}
	return strings.HasPrefix(rel, prel+"/")
}

// RootID returns the ID of the root that serves the mount at dir.
func RootID(dir string) string { return url.PathEscape(dir) }
