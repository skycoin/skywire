// SPDX-License-Identifier: Unlicense OR MIT

package app

import (
	"errors"
	"sync"
	"time"
)

// DocumentsProvider serves files to the system's document picker and file
// manager, on Android through a DocumentsProvider. Every func is called from
// a system thread, several at a time, and may block on I/O. A nil func
// refuses the operation. The app must import package
// github.com/0magnet/gio/app/permission/documents.
//
// Android's Files app reports the provider's app as not responding when a
// call takes longer than 20 seconds (DocumentsUI PROVIDER_ANR_TIMEOUT), so
// every func but the DocumentFile ones must return well within that.
type DocumentsProvider struct {
	// Roots lists the top level locations, each shown as a storage location.
	Roots func() []DocumentRoot
	// Document describes one document.
	Document func(id string) (Document, error)
	// Children lists a directory. A listing that is not ready returns what
	// it has with an error wrapping DocumentsLoading, and calls
	// DocumentsChildrenChanged when the rest is ready.
	Children func(parentID string) ([]Document, error)
	// Open opens a file. mode is "r", "w", "wt", "wa", "rw" or "rwt", as
	// Android's ParcelFileDescriptor.parseMode takes it; "w" and "t" truncate.
	Open func(id, mode string) (DocumentFile, error)
	// Create makes a file, or a directory when dir is set, named name in
	// parentID and returns its id.
	Create func(parentID, name string, dir bool) (id string, err error)
	// Delete removes a file, or a directory with all it holds.
	Delete func(id string) error
	// Rename gives a document a new name in the same directory and returns
	// its id, which may change.
	Rename func(id, name string) (newID string, err error)
	// IsChild reports whether id is inside the directory parentID, at any
	// depth. A picker granting a whole directory needs it.
	IsChild func(parentID, id string) bool
}

// DocumentRoot is one top level location of a DocumentsProvider.
type DocumentRoot struct {
	ID string
	// DocumentID is the id of the root's top directory.
	DocumentID string
	Title      string
	Summary    string
	// Writable allows creating documents in the root.
	Writable bool
}

// Document describes a file or directory of a DocumentsProvider.
type Document struct {
	ID   string
	Name string
	// MimeType is left empty to have it guessed from the name.
	MimeType string
	Dir      bool
	Size     int64
	ModTime  time.Time
	// Writable allows writing, deleting and renaming the document, and
	// creating documents in it when it is a directory.
	Writable bool
}

// DocumentFile is an open document. ReadAt and WriteAt are called from one
// thread at a time, at any offset. A nil WriteAt makes the file read only.
type DocumentFile struct {
	Size    func() (int64, error)
	ReadAt  func(p []byte, off int64) (int, error)
	WriteAt func(p []byte, off int64) (int, error)
	Sync    func() error
	Close   func() error
}

var documents struct {
	mu       sync.Mutex
	provider *DocumentsProvider
	files    map[int64]DocumentFile
	next     int64
}

// DocumentsProviderSet makes p answer the system's document requests, or
// stops answering them when p is nil, and tells the system the roots may
// have changed. Elsewhere than on Android it does nothing visible.
func DocumentsProviderSet(p *DocumentsProvider) {
	documents.mu.Lock()
	documents.provider = p
	documents.mu.Unlock()
	DocumentsRootsChanged()
}

// DocumentsRootsChanged tells the system that the list of roots, or what a
// root shows, changed.
func DocumentsRootsChanged() {
	documentsRootsChanged()
}

// DocumentsLoading marks a Children answer that is not complete yet. The
// system shows the documents returned so far with a loading indicator.
var DocumentsLoading = errors.New("documents still loading")

// DocumentsChildrenChanged tells the system to list the directory parentID
// again.
func DocumentsChildrenChanged(parentID string) {
	documentsChildrenChanged(parentID)
}

func documentsProvider() *DocumentsProvider {
	documents.mu.Lock()
	defer documents.mu.Unlock()
	return documents.provider
}

// documentFileAdd keeps f open under a new handle.
func documentFileAdd(f DocumentFile) int64 {
	documents.mu.Lock()
	defer documents.mu.Unlock()
	if documents.files == nil {
		documents.files = map[int64]DocumentFile{}
	}
	documents.next++
	documents.files[documents.next] = f
	return documents.next
}

func documentFile(h int64) (DocumentFile, bool) {
	documents.mu.Lock()
	defer documents.mu.Unlock()
	f, ok := documents.files[h]
	return f, ok
}

func documentFileRemove(h int64) (DocumentFile, bool) {
	documents.mu.Lock()
	defer documents.mu.Unlock()
	f, ok := documents.files[h]
	delete(documents.files, h)
	return f, ok
}
