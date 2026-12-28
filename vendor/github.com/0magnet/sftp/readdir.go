package sftp

import (
	"io/fs"
	"os"
	"time"
)

// Readdir is os.File.Readdir, but an entry that cannot be examined does not
// fail the listing. An example is a FUSE mount of another user, which refuses
// lstat even to root. Such an entry has its name and type only.
func Readdir(dir *os.File, n int) ([]os.FileInfo, error) {
	for {
		entries, err := dir.ReadDir(n)
		if err != nil {
			return nil, err
		}
		infos := make([]os.FileInfo, 0, len(entries))
		for _, entry := range entries {
			info, err := entry.Info()
			switch {
			case err == nil:
				infos = append(infos, info)
			case !os.IsNotExist(err):
				infos = append(infos, unreadableInfo{entry})
			}
		}
		// All entries of this batch are gone. An empty batch would end the listing.
		if n > 0 && len(infos) == 0 && len(entries) > 0 {
			continue
		}
		return infos, nil
	}
}

// unreadableInfo describes an entry that refused lstat.
type unreadableInfo struct {
	entry fs.DirEntry
}

func (i unreadableInfo) Name() string       { return i.entry.Name() }
func (i unreadableInfo) Size() int64        { return 0 }
func (i unreadableInfo) Mode() fs.FileMode  { return i.entry.Type() }
func (i unreadableInfo) ModTime() time.Time { return time.Unix(0, 0) }
func (i unreadableInfo) IsDir() bool        { return i.entry.IsDir() }
func (i unreadableInfo) Sys() any           { return nil }
