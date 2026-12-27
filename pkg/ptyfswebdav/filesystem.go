// Package ptyfswebdav pkg/ptyfswebdav/filesystem.go c3-vis-pty
package ptyfswebdav

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/webdav"

	"github.com/skycoin/skywire/pkg/ptyfsdocuments"
)

// peerFiles is one provider root as a webdav.FileSystem.
type peerFiles struct {
	provider *ptyfsdocuments.Provider
	rootID   string
	started  time.Time // the root's modification time, which the provider leaves out
	seen     listingCache
}

func (p *peerFiles) id(name string) string { return p.rootID + name }

// nameClean is the cleaned path under the root, starting with "/".
func nameClean(name string) string { return path.Clean("/" + name) }

// osError returns the bare os error for err, as x/net/webdav tests errors with
// os.IsNotExist, which does not look inside wrapped ones.
func osError(err error) error {
	for _, bare := range []error{fs.ErrNotExist, fs.ErrExist, fs.ErrPermission} {
		if errors.Is(err, bare) {
			return bare
		}
	}
	return err
}

// document describes name, from a recent listing when there is one.
func (p *peerFiles) document(name string) (ptyfsdocuments.Document, error) {
	doc, known, exists := p.seen.document(name)
	if known {
		if !exists {
			return doc, fs.ErrNotExist
		}
		return doc, nil
	}
	changes := p.seen.changeCount()
	doc, err := p.provider.Document(p.id(name))
	if err != nil {
		return doc, osError(err)
	}
	p.seen.documentAdd(name, doc, changes)
	return doc, nil
}

func (p *peerFiles) children(ctx context.Context, name string) ([]ptyfsdocuments.Document, error) {
	if docs, ok := p.seen.listing(name); ok {
		return docs, nil
	}
	for {
		changes := p.seen.changeCount()
		docs, err := p.provider.Children(p.id(name))
		if errors.Is(err, ptyfsdocuments.ErrLoading) && ctx.Err() == nil {
			continue
		}
		if err != nil {
			return nil, osError(err)
		}
		p.seen.listingAdd(name, docs, changes)
		return docs, nil
	}
}

// Mkdir implements webdav.FileSystem.
func (p *peerFiles) Mkdir(_ context.Context, name string, _ os.FileMode) error {
	name = nameClean(name)
	defer p.seen.forget(name)
	_, err := p.provider.Create(p.id(path.Dir(name)), path.Base(name), true)
	return osError(err)
}

// OpenFile implements webdav.FileSystem. A file opened to look at is opened on
// the peer only when it is read, as a listing opens every file it names.
func (p *peerFiles) OpenFile(ctx context.Context, name string, flags int, _ os.FileMode) (webdav.File, error) {
	name = nameClean(name)
	f := &peerFile{files: p, ctx: ctx, name: name, flags: flags}
	if flags&(os.O_CREATE|os.O_TRUNC) != 0 {
		p.seen.forget(name)
		return f, f.open()
	}
	doc, err := p.document(name)
	if err != nil {
		return nil, err
	}
	f.doc = doc
	// A download announces the size it sends, so it takes the open file's own.
	if ctx.Value(downloadKey{}) != nil && !doc.Dir {
		if err := f.open(); err != nil {
			return nil, err
		}
		if _, err := f.Stat(); err != nil {
			_ = f.Close() //nolint:errcheck
			return nil, err
		}
	}
	return f, nil
}

// RemoveAll implements webdav.FileSystem.
func (p *peerFiles) RemoveAll(_ context.Context, name string) error {
	name = nameClean(name)
	defer p.seen.forget(name)
	return osError(p.provider.Delete(p.id(name)))
}

// Rename implements webdav.FileSystem.
func (p *peerFiles) Rename(_ context.Context, from, to string) error {
	from, to = nameClean(from), nameClean(to)
	defer p.seen.forget(to)
	defer p.seen.forget(from)
	return osError(p.provider.Move(p.id(from), p.id(to)))
}

// Stat implements webdav.FileSystem.
func (p *peerFiles) Stat(_ context.Context, name string) (os.FileInfo, error) {
	doc, err := p.document(nameClean(name))
	if err != nil {
		return nil, err
	}
	return peerFileInfo{doc: doc, started: p.started}, nil
}

// peerFileInfo describes a document. It names the content type, or
// x/net/webdav would open and read each file of a listing to guess it.
type peerFileInfo struct {
	doc     ptyfsdocuments.Document
	started time.Time
}

func (i peerFileInfo) Name() string { return i.doc.Name }
func (i peerFileInfo) Size() int64  { return i.doc.Size }
func (i peerFileInfo) IsDir() bool  { return i.doc.Dir }
func (i peerFileInfo) Sys() any     { return nil }

func (i peerFileInfo) Mode() os.FileMode {
	mode := os.FileMode(0o444)
	if i.doc.Writable {
		mode |= 0o200
	}
	if i.doc.Dir {
		mode |= os.ModeDir | 0o111
	}
	return mode
}

func (i peerFileInfo) ModTime() time.Time {
	if i.doc.ModTime.IsZero() {
		return i.started
	}
	return i.doc.ModTime
}

// ContentType implements webdav.ContentTyper.
func (i peerFileInfo) ContentType(context.Context) (string, error) {
	if t := mime.TypeByExtension(path.Ext(i.doc.Name)); t != "" {
		return t, nil
	}
	return "application/octet-stream", nil
}

// peerFile is an open file or directory.
type peerFile struct {
	files *peerFiles
	ctx   context.Context
	name  string
	flags int
	doc   ptyfsdocuments.Document

	mu     sync.Mutex
	opened *ptyfsdocuments.File // nil until the first read or write
	offset int64
}

func (f *peerFile) open() error {
	if f.opened != nil {
		return nil
	}
	opened, err := f.files.provider.OpenFlags(f.files.id(f.name), f.flags)
	if err != nil {
		return osError(err)
	}
	f.opened = opened
	f.doc.Name, f.doc.Writable = path.Base(f.name), true
	return nil
}

// Read implements io.Reader.
func (f *peerFile) Read(b []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(b) == 0 {
		return 0, nil
	}
	if err := f.ctx.Err(); err != nil {
		return 0, err
	}
	if err := f.open(); err != nil {
		return 0, err
	}
	n, err := f.opened.ReadAt(b, f.offset)
	if err != nil && !errors.Is(err, io.EOF) && n == 0 && !f.opened.Writable() {
		if f.reopen() {
			n, err = f.opened.ReadAt(b, f.offset)
		}
	}
	f.offset += int64(n)
	return n, err
}

// reopen opens the file again after a read failed, as when the session
// dropped. It reports false when the file changed meanwhile.
func (f *peerFile) reopen() bool {
	again, err := f.files.provider.OpenFlags(f.files.id(f.name), f.flags)
	if err != nil {
		return false
	}
	fi, err := again.Stat()
	if err != nil || fi.Size() != f.doc.Size || !fi.ModTime().Equal(f.doc.ModTime) {
		_ = again.Close() //nolint:errcheck
		return false
	}
	go f.opened.Close() //nolint:errcheck
	f.opened = again
	return true
}

// Write implements io.Writer.
func (f *peerFile) Write(b []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.open(); err != nil {
		return 0, err
	}
	n, err := f.opened.WriteAt(b, f.offset)
	f.offset += int64(n)
	return n, osError(err)
}

// Seek implements io.Seeker.
func (f *peerFile) Seek(offset int64, whence int) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch whence {
	case io.SeekCurrent:
		offset += f.offset
	case io.SeekEnd:
		offset += f.doc.Size
	}
	if offset < 0 {
		return 0, fs.ErrInvalid
	}
	f.offset = offset
	return offset, nil
}

// Stat implements http.File. For a file open on the peer it asks the peer.
func (f *peerFile) Stat() (os.FileInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.opened != nil {
		fi, err := f.opened.Stat()
		if err != nil {
			return nil, osError(err)
		}
		f.doc.Size, f.doc.ModTime = fi.Size(), fi.ModTime()
	}
	return peerFileInfo{doc: f.doc, started: f.files.started}, nil
}

// Readdir implements http.File. x/net/webdav always asks for the whole listing.
func (f *peerFile) Readdir(int) ([]os.FileInfo, error) {
	docs, err := f.files.children(f.ctx, f.name)
	if err != nil {
		return nil, err
	}
	fis := make([]os.FileInfo, len(docs))
	for i, doc := range docs {
		fis[i] = peerFileInfo{doc: doc, started: f.files.started}
	}
	return fis, nil
}

// Close implements io.Closer. A file only read is closed in the background,
// as nothing depends on the round trip.
func (f *peerFile) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	opened := f.opened
	f.opened = nil
	switch {
	case opened == nil:
		return nil
	case !opened.Writable():
		go opened.Close() //nolint:errcheck
		return nil
	}
	defer f.files.seen.forget(f.name)
	return osError(opened.Close())
}

// Windows sets these after a copy (MS-WDVME section 2.2).
const windowsPropSpace = "urn:schemas-microsoft-com:"

// DeadProps implements webdav.DeadPropsHolder. None are stored.
func (f *peerFile) DeadProps() (map[xml.Name]webdav.Property, error) { return nil, nil }

// Patch implements webdav.DeadPropsHolder. It sets the modification time that
// Windows sends and accepts the other Windows properties without storing them.
func (f *peerFile) Patch(patches []webdav.Proppatch) ([]webdav.Propstat, error) {
	stat := webdav.Propstat{Status: http.StatusOK}
	var modTime time.Time
	for _, patch := range patches {
		for _, prop := range patch.Props {
			stat.Props = append(stat.Props, webdav.Property{XMLName: prop.XMLName})
			if prop.XMLName.Space != windowsPropSpace {
				stat.Status = http.StatusForbidden
				continue
			}
			if patch.Remove || prop.XMLName.Local != "Win32LastModifiedTime" {
				continue
			}
			t, err := http.ParseTime(strings.TrimSpace(string(prop.InnerXML)))
			if err != nil {
				stat.Status = http.StatusForbidden
				continue
			}
			modTime = t
		}
	}
	if stat.Status == http.StatusOK && !modTime.IsZero() {
		defer f.files.seen.forget(f.name)
		if err := f.files.provider.ModTimeSet(f.files.id(f.name), modTime); err != nil {
			return nil, osError(err)
		}
	}
	return []webdav.Propstat{stat}, nil
}
