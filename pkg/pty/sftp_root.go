// Package pty pkg/pty/sftp_root.go c3-vis-pty
package pty

import (
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"strings"
	"time"

	"github.com/pkg/sftp"
)

// sftpRootHandlers serves sftp requests inside one folder. Every path goes
// through os.Root, which refuses ".." and symlinks that lead out of it
// (https://pkg.go.dev/os#Root).
type sftpRootHandlers struct {
	root *os.Root
}

func newSftpRootHandlers(root *os.Root) sftp.Handlers {
	h := &sftpRootHandlers{root: root}
	return sftp.Handlers{FileGet: h, FilePut: h, FileCmd: h, FileList: h}
}

// sftpRootRelative turns the client's absolute path into a path inside the
// root. The client sees the root as "/".
func sftpRootRelative(clientPath string) string {
	cleaned := strings.TrimPrefix(path.Clean("/"+clientPath), "/")
	if cleaned == "" {
		return "."
	}
	return cleaned
}

func (h *sftpRootHandlers) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	return h.root.OpenFile(sftpRootRelative(r.Filepath), os.O_RDONLY, 0)
}

func (h *sftpRootHandlers) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	return h.open(r)
}

// OpenFile serves an open for both reading and writing.
func (h *sftpRootHandlers) OpenFile(r *sftp.Request) (sftp.WriterAtReaderAt, error) {
	return h.open(r)
}

func (h *sftpRootHandlers) open(r *sftp.Request) (*os.File, error) {
	pflags := r.Pflags()
	flags := os.O_WRONLY
	if pflags.Read {
		flags = os.O_RDWR
	}
	if pflags.Append {
		flags |= os.O_APPEND
	}
	if pflags.Creat {
		flags |= os.O_CREATE
	}
	if pflags.Trunc {
		flags |= os.O_TRUNC
	}
	if pflags.Excl {
		flags |= os.O_EXCL
	}
	return h.root.OpenFile(sftpRootRelative(r.Filepath), flags, 0o644)
}

func (h *sftpRootHandlers) Filecmd(r *sftp.Request) error {
	name := sftpRootRelative(r.Filepath)
	switch r.Method {
	case "Setstat":
		return h.setstat(name, r)
	case "Rename":
		return h.root.Rename(name, sftpRootRelative(r.Target))
	case "Rmdir", "Remove":
		return h.root.Remove(name)
	case "Mkdir":
		return h.root.Mkdir(name, 0o755)
	case "Link":
		return h.root.Link(sftpRootRelative(r.Target), name)
	case "Symlink":
		// A link target is kept as written; os.Root refuses to follow it out
		// of the folder.
		return h.root.Symlink(r.Target, name)
	}
	return sftp.ErrSSHFxOpUnsupported
}

func (h *sftpRootHandlers) setstat(name string, r *sftp.Request) error {
	attrFlags := r.AttrFlags()
	attrs := r.Attributes()
	if attrFlags.Size {
		file, err := h.root.OpenFile(name, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		if attrs.Size > math.MaxInt64 {
			_ = file.Close() //nolint:errcheck
			return sftp.ErrSSHFxFailure
		}
		err = file.Truncate(int64(attrs.Size))
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
	}
	if attrFlags.Permissions {
		if err := h.root.Chmod(name, attrs.FileMode().Perm()); err != nil {
			return err
		}
	}
	if attrFlags.Acmodtime {
		if err := h.root.Chtimes(name, time.Unix(int64(attrs.Atime), 0), time.Unix(int64(attrs.Mtime), 0)); err != nil {
			return err
		}
	}
	if attrFlags.UidGid {
		if err := h.root.Chown(name, int(attrs.UID), int(attrs.GID)); err != nil {
			return err
		}
	}
	return nil
}

func (h *sftpRootHandlers) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	name := sftpRootRelative(r.Filepath)
	switch r.Method {
	case "List":
		dir, err := h.root.Open(name)
		if err != nil {
			return nil, err
		}
		defer dir.Close() //nolint:errcheck
		infos, err := dir.Readdir(-1)
		if err != nil {
			return nil, err
		}
		return sftpRootListing(infos), nil
	case "Stat":
		info, err := h.root.Stat(name)
		if err != nil {
			return nil, err
		}
		return sftpRootListing{info}, nil
	}
	return nil, sftp.ErrSSHFxOpUnsupported
}

// Lstat serves lstat without following a final symlink.
func (h *sftpRootHandlers) Lstat(r *sftp.Request) (sftp.ListerAt, error) {
	info, err := h.root.Lstat(sftpRootRelative(r.Filepath))
	if err != nil {
		return nil, err
	}
	return sftpRootListing{info}, nil
}

// Readlink returns a link's target as stored.
func (h *sftpRootHandlers) Readlink(clientPath string) (string, error) {
	return h.root.Readlink(sftpRootRelative(clientPath))
}

// sftpRootListing pages a directory listing to the request server.
type sftpRootListing []fs.FileInfo

func (listing sftpRootListing) ListAt(out []os.FileInfo, offset int64) (int, error) {
	if offset >= int64(len(listing)) {
		return 0, io.EOF
	}
	n := copy(out, listing[offset:])
	if n < len(out) {
		return n, io.EOF
	}
	return n, nil
}

// errSftpRootMissing reports a configured folder that cannot be opened.
var errSftpRootMissing = errors.New("the folder this key is limited to cannot be opened")
