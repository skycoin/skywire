// Package backingfs is an afero.Fs over a small file backing, for an embedder
// that keeps its files somewhere afero does not reach and wants the shell on
// them, such as the sandbox file backings of skycoin-cx.
//
// Every path is taken as a path under the root of the backing: it is made
// absolute, cleaned, and ".." stops at the root. The backing gets it relative
// and slash separated, "." for the root. A file is read whole when opened and
// written back whole when closed or synced, so the backing is only touched
// under one lock. There are no modes, owners or times: Chmod, Chown and
// Chtimes change nothing, and every time is the zero time.
package backingfs

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/0magnet/afero"
)

// Backing is the file store under the Fs. Names are relative, slash
// separated and cleaned, "." for the root.
type Backing interface {
	// FileOpen opens name with an os.OpenFile flag: O_RDONLY,
	// O_RDWR|O_CREATE|O_TRUNC or O_RDWR|O_CREATE.
	FileOpen(name string, flag int) (BackingFile, error)
	// FileRemove removes the file or empty directory name.
	FileRemove(name string) error
	// DirectoryTreeCreate creates the directory name and its parents.
	DirectoryTreeCreate(name string) error
	// DirectoryTreeRemove removes name and everything below it. A missing
	// name is no failure.
	DirectoryTreeRemove(name string) error
	// DirectoryEntriesRead lists the directory name, in any order.
	DirectoryEntriesRead(name string) ([]Entry, error)
}

// BackingFile is an open file of a Backing.
type BackingFile interface {
	Read(buffer []byte) (int, error)
	Write(buffer []byte) (int, error)
	Seek(offset int64, whence int) (int64, error)
	Close() error
}

// Entry is one entry of a directory.
type Entry struct {
	Name      string
	Directory bool
}

// Fs is the afero.Fs over a Backing.
type Fs struct {
	backing Backing
	lock    sync.Mutex
}

// New returns the Fs over backing.
func New(backing Backing) *Fs {
	return &Fs{backing: backing}
}

var _ afero.Fs = (*Fs)(nil)

// The kinds of a name.
const (
	kindMissing = iota
	kindFile
	kindDirectory
)

// errDirectory is the failure of using a directory as a file.
var errDirectory = errors.New("is a directory")

// errNotDirectory is the failure of using a file as a directory.
var errNotDirectory = errors.New("not a directory")

// errNotEmpty is the failure of removing a directory with entries.
var errNotEmpty = errors.New("directory not empty")

// backingName turns a shell path into the name the backing takes.
func backingName(name string) string {
	name = strings.TrimPrefix(path.Clean("/"+filepath.ToSlash(name)), "/")
	if name == "" {
		return "."
	}
	return name
}

// shownName is the absolute path of a backing name, for errors and
// FileInfo.
func shownName(name string) string {
	if name == "." {
		return "/"
	}
	return "/" + name
}

func pathError(operation string, name string, err error) error {
	return &fs.PathError{Op: operation, Path: shownName(name), Err: err}
}

// kind reports what name is. The caller holds the lock.
func (filesystem *Fs) kind(name string) int {
	if name == "." {
		return kindDirectory
	}
	if _, err := filesystem.backing.DirectoryEntriesRead(name); err == nil {
		return kindDirectory
	}
	file, err := filesystem.backing.FileOpen(name, os.O_RDONLY)
	if err != nil {
		return kindMissing
	}
	if err := file.Close(); err != nil {
		return kindMissing
	}
	return kindFile
}

// contentRead reads the file name whole. The caller holds the lock.
func (filesystem *Fs) contentRead(name string) ([]byte, error) {
	file, err := filesystem.backing.FileOpen(name, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	content, err := io.ReadAll(file)
	return content, errors.Join(err, file.Close())
}

// contentWrite replaces the file name with content. The caller holds the lock.
func (filesystem *Fs) contentWrite(name string, content []byte) error {
	file, err := filesystem.backing.FileOpen(name, os.O_RDWR|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	_, err = file.Write(content)
	return errors.Join(err, file.Close())
}

// entriesSorted lists the directory name by name. The caller holds the lock.
func (filesystem *Fs) entriesSorted(name string) ([]Entry, error) {
	entries, err := filesystem.backing.DirectoryEntriesRead(name)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(entries, func(left, right Entry) int { return strings.Compare(left.Name, right.Name) })
	return entries, nil
}

// parentCheck fails when the directory that would hold name is missing.
func (filesystem *Fs) parentCheck(operation string, name string) error {
	switch filesystem.kind(path.Dir(name)) {
	case kindMissing:
		return pathError(operation, name, fs.ErrNotExist)
	case kindFile:
		return pathError(operation, name, errNotDirectory)
	}
	return nil
}

// Name names the file system.
func (filesystem *Fs) Name() string { return "backingfs" }

// Create creates or truncates the file name.
func (filesystem *Fs) Create(name string) (afero.File, error) {
	return filesystem.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o666)
}

// Open opens name for reading.
func (filesystem *Fs) Open(name string) (afero.File, error) {
	return filesystem.OpenFile(name, os.O_RDONLY, 0)
}

// OpenFile opens name as os.OpenFile does.
func (filesystem *Fs) OpenFile(name string, flag int, perm os.FileMode) (afero.File, error) {
	filesystem.lock.Lock()
	defer filesystem.lock.Unlock()
	resolved := backingName(name)
	kind := filesystem.kind(resolved)
	writing := flag&(os.O_WRONLY|os.O_RDWR) != 0
	switch {
	case kind == kindDirectory && writing:
		return nil, pathError("open", resolved, errDirectory)
	case kind == kindDirectory:
		entries, err := filesystem.entriesSorted(resolved)
		if err != nil {
			return nil, pathError("open", resolved, err)
		}
		return &File{filesystem: filesystem, name: resolved, directory: true, entries: entries}, nil
	case kind == kindMissing && flag&os.O_CREATE == 0:
		return nil, pathError("open", resolved, fs.ErrNotExist)
	case kind == kindFile && flag&os.O_CREATE != 0 && flag&os.O_EXCL != 0:
		return nil, pathError("open", resolved, fs.ErrExist)
	}
	file := &File{filesystem: filesystem, name: resolved, writing: writing, appending: flag&os.O_APPEND != 0}
	if kind == kindMissing {
		if err := filesystem.parentCheck("open", resolved); err != nil {
			return nil, err
		}
		if err := filesystem.contentWrite(resolved, nil); err != nil {
			return nil, err
		}
		return file, nil
	}
	if flag&os.O_TRUNC != 0 && writing {
		file.dirty = true
		return file, nil
	}
	content, err := filesystem.contentRead(resolved)
	if err != nil {
		return nil, err
	}
	file.content = content
	return file, nil
}

// Mkdir creates the directory name, whose parent must exist.
func (filesystem *Fs) Mkdir(name string, perm os.FileMode) error {
	filesystem.lock.Lock()
	defer filesystem.lock.Unlock()
	resolved := backingName(name)
	if filesystem.kind(resolved) != kindMissing {
		return pathError("mkdir", resolved, fs.ErrExist)
	}
	if err := filesystem.parentCheck("mkdir", resolved); err != nil {
		return err
	}
	return filesystem.backing.DirectoryTreeCreate(resolved)
}

// MkdirAll creates the directory name and its parents.
func (filesystem *Fs) MkdirAll(name string, perm os.FileMode) error {
	filesystem.lock.Lock()
	defer filesystem.lock.Unlock()
	resolved := backingName(name)
	switch filesystem.kind(resolved) {
	case kindDirectory:
		return nil
	case kindFile:
		return pathError("mkdir", resolved, errNotDirectory)
	}
	return filesystem.backing.DirectoryTreeCreate(resolved)
}

// Remove removes the file or empty directory name.
func (filesystem *Fs) Remove(name string) error {
	filesystem.lock.Lock()
	defer filesystem.lock.Unlock()
	resolved := backingName(name)
	switch filesystem.kind(resolved) {
	case kindMissing:
		return pathError("remove", resolved, fs.ErrNotExist)
	case kindDirectory:
		if resolved == "." {
			return pathError("remove", resolved, fs.ErrPermission)
		}
		entries, err := filesystem.backing.DirectoryEntriesRead(resolved)
		if err != nil {
			return err
		}
		if len(entries) > 0 {
			return pathError("remove", resolved, errNotEmpty)
		}
	}
	return filesystem.backing.FileRemove(resolved)
}

// RemoveAll removes name and everything below it. The root stays.
func (filesystem *Fs) RemoveAll(name string) error {
	filesystem.lock.Lock()
	defer filesystem.lock.Unlock()
	resolved := backingName(name)
	if resolved == "." {
		return pathError("remove", resolved, fs.ErrPermission)
	}
	return filesystem.backing.DirectoryTreeRemove(resolved)
}

// Rename moves oldname to newname by copying it and removing the original,
// as a Backing has no rename.
func (filesystem *Fs) Rename(oldname, newname string) error {
	filesystem.lock.Lock()
	defer filesystem.lock.Unlock()
	source, target := backingName(oldname), backingName(newname)
	if source == target {
		return nil
	}
	if source == "." || strings.HasPrefix(target+"/", source+"/") {
		return pathError("rename", source, fs.ErrInvalid)
	}
	sourceKind := filesystem.kind(source)
	if sourceKind == kindMissing {
		return pathError("rename", source, fs.ErrNotExist)
	}
	if err := filesystem.parentCheck("rename", target); err != nil {
		return err
	}
	switch targetKind := filesystem.kind(target); {
	case targetKind == kindDirectory && sourceKind == kindFile:
		return pathError("rename", target, errDirectory)
	case targetKind == kindDirectory:
		if err := filesystem.backing.FileRemove(target); err != nil {
			return pathError("rename", target, errNotEmpty)
		}
	case targetKind == kindFile && sourceKind == kindDirectory:
		return pathError("rename", target, errNotDirectory)
	}
	if err := filesystem.treeCopy(source, target); err != nil {
		return err
	}
	return filesystem.backing.DirectoryTreeRemove(source)
}

// treeCopy copies the file or directory source to target. The caller holds
// the lock.
func (filesystem *Fs) treeCopy(source string, target string) error {
	if filesystem.kind(source) == kindFile {
		content, err := filesystem.contentRead(source)
		if err != nil {
			return err
		}
		return filesystem.contentWrite(target, content)
	}
	if err := filesystem.backing.DirectoryTreeCreate(target); err != nil {
		return err
	}
	entries, err := filesystem.entriesSorted(source)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := filesystem.treeCopy(path.Join(source, entry.Name), path.Join(target, entry.Name)); err != nil {
			return err
		}
	}
	return nil
}

// Stat describes name.
func (filesystem *Fs) Stat(name string) (os.FileInfo, error) {
	filesystem.lock.Lock()
	defer filesystem.lock.Unlock()
	resolved := backingName(name)
	switch filesystem.kind(resolved) {
	case kindDirectory:
		return fileStatus{name: path.Base(shownName(resolved)), directory: true}, nil
	case kindFile:
		content, err := filesystem.contentRead(resolved)
		if err != nil {
			return nil, err
		}
		return fileStatus{name: path.Base(resolved), size: int64(len(content))}, nil
	}
	return nil, pathError("stat", resolved, fs.ErrNotExist)
}

// Chmod changes nothing, the backing has no modes.
func (filesystem *Fs) Chmod(name string, mode os.FileMode) error {
	return filesystem.existence("chmod", name)
}

// Chown changes nothing, the backing has no owners.
func (filesystem *Fs) Chown(name string, uid, gid int) error {
	return filesystem.existence("chown", name)
}

// Chtimes changes nothing, the backing has no times.
func (filesystem *Fs) Chtimes(name string, atime time.Time, mtime time.Time) error {
	return filesystem.existence("chtimes", name)
}

// existence fails when name is missing.
func (filesystem *Fs) existence(operation string, name string) error {
	filesystem.lock.Lock()
	defer filesystem.lock.Unlock()
	resolved := backingName(name)
	if filesystem.kind(resolved) == kindMissing {
		return pathError(operation, resolved, fs.ErrNotExist)
	}
	return nil
}

// fileStatus is the os.FileInfo of a name: its kind and size, mode 0644 or
// 0755, and the zero time.
type fileStatus struct {
	name      string
	size      int64
	directory bool
}

func (status fileStatus) Name() string { return status.name }

func (status fileStatus) Size() int64 { return status.size }

func (status fileStatus) Mode() fs.FileMode {
	if status.directory {
		return fs.ModeDir | 0o755
	}
	return 0o644
}

func (status fileStatus) ModTime() time.Time { return time.Time{} }

func (status fileStatus) IsDir() bool { return status.directory }

func (status fileStatus) Sys() any { return nil }

// File is an open file or directory of an Fs.
type File struct {
	filesystem *Fs
	name       string
	content    []byte
	offset     int64
	writing    bool
	appending  bool
	dirty      bool
	closed     bool
	directory  bool
	entries    []Entry
	listed     int
}

var _ afero.File = (*File)(nil)

// Name is the absolute path of the file.
func (file *File) Name() string { return shownName(file.name) }

func (file *File) Read(buffer []byte) (int, error) {
	count, err := file.ReadAt(buffer, file.offset)
	file.offset += int64(count)
	return count, err
}

// ReadAt reads from offset, as io.ReaderAt.
func (file *File) ReadAt(buffer []byte, offset int64) (int, error) {
	switch {
	case file.closed:
		return 0, fs.ErrClosed
	case file.directory:
		return 0, pathError("read", file.name, errDirectory)
	case offset >= int64(len(file.content)):
		return 0, io.EOF
	}
	count := copy(buffer, file.content[offset:])
	if count < len(buffer) {
		return count, io.EOF
	}
	return count, nil
}

// Seek moves the offset, as io.Seeker.
func (file *File) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += file.offset
	case io.SeekEnd:
		offset += int64(len(file.content))
	}
	if offset < 0 {
		return 0, pathError("seek", file.name, fs.ErrInvalid)
	}
	file.offset = offset
	return offset, nil
}

func (file *File) Write(buffer []byte) (int, error) {
	if file.appending {
		file.offset = int64(len(file.content))
	}
	count, err := file.WriteAt(buffer, file.offset)
	file.offset += int64(count)
	return count, err
}

// WriteAt writes at offset, as io.WriterAt.
func (file *File) WriteAt(buffer []byte, offset int64) (int, error) {
	switch {
	case file.closed:
		return 0, fs.ErrClosed
	case !file.writing:
		return 0, pathError("write", file.name, fs.ErrPermission)
	case offset < 0:
		return 0, pathError("write", file.name, fs.ErrInvalid)
	}
	if end := offset + int64(len(buffer)); end > int64(len(file.content)) {
		file.content = append(file.content, make([]byte, end-int64(len(file.content)))...)
	}
	copy(file.content[offset:], buffer)
	file.dirty = true
	return len(buffer), nil
}

// WriteString writes text.
func (file *File) WriteString(text string) (int, error) {
	return file.Write([]byte(text))
}

// Truncate sets the size of the file.
func (file *File) Truncate(size int64) error {
	if !file.writing || size < 0 {
		return pathError("truncate", file.name, fs.ErrInvalid)
	}
	if size <= int64(len(file.content)) {
		file.content = file.content[:size]
	} else {
		file.content = append(file.content, make([]byte, size-int64(len(file.content)))...)
	}
	file.dirty = true
	return nil
}

// Sync writes the content back to the backing.
func (file *File) Sync() error {
	if !file.dirty || file.closed {
		return nil
	}
	file.filesystem.lock.Lock()
	defer file.filesystem.lock.Unlock()
	file.dirty = false
	return file.filesystem.contentWrite(file.name, bytes.Clone(file.content))
}

// Close writes the content back and closes the file.
func (file *File) Close() error {
	err := file.Sync()
	file.closed = true
	return err
}

// Readdir lists the entries after the ones listed before, count at most,
// or all of them for count <= 0.
func (file *File) Readdir(count int) ([]os.FileInfo, error) {
	if !file.directory {
		return nil, pathError("readdir", file.name, errNotDirectory)
	}
	rest := file.entries[file.listed:]
	if count > 0 {
		if len(rest) == 0 {
			return nil, io.EOF
		}
		rest = rest[:min(count, len(rest))]
	}
	file.listed += len(rest)
	statuses := make([]os.FileInfo, len(rest))
	for i, entry := range rest {
		status := fileStatus{name: entry.Name, directory: entry.Directory}
		if !entry.Directory {
			file.filesystem.lock.Lock()
			content, err := file.filesystem.contentRead(path.Join(file.name, entry.Name))
			file.filesystem.lock.Unlock()
			if err == nil {
				status.size = int64(len(content))
			}
		}
		statuses[i] = status
	}
	return statuses, nil
}

// Readdirnames lists names as Readdir does.
func (file *File) Readdirnames(count int) ([]string, error) {
	statuses, err := file.Readdir(count)
	names := make([]string, len(statuses))
	for i, status := range statuses {
		names[i] = status.Name()
	}
	return names, err
}

// Stat describes the file.
func (file *File) Stat() (os.FileInfo, error) {
	if file.directory {
		return fileStatus{name: path.Base(shownName(file.name)), directory: true}, nil
	}
	return fileStatus{name: path.Base(file.name), size: int64(len(file.content))}, nil
}
