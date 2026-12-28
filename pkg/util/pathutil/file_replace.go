// Package pathutil pkg/util/pathutil/file_replace.go c0-com-util
package pathutil

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// FileReplace writes data to path through a temporary file and a rename, so a crash or a
// full disk leaves the old file whole. An existing file keeps its mode, owner and access list.
func FileReplace(path string, data []byte, newFileMode os.FileMode) error {
	target := path
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		target = resolved
	}
	old, err := os.Stat(target)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		old = nil
	case err != nil:
		return err
	case !old.Mode().IsRegular():
		return os.WriteFile(target, data, newFileMode)
	default:
		newFileMode = old.Mode().Perm()
	}
	staged, err := fileStage(target, data, newFileMode, old)
	if err != nil {
		if old == nil || staged != "" || errors.Is(err, syscall.ENOSPC) {
			return err
		}
		// The folder takes no new file, or the owner cannot be kept.
		return os.WriteFile(target, data, newFileMode)
	}
	if err := os.Rename(staged, target); err != nil {
		_ = os.Remove(staged) //nolint:errcheck
		if old == nil {
			return err
		}
		// A file mounted into a container cannot be renamed over.
		return os.WriteFile(target, data, newFileMode)
	}
	return nil
}

// fileStage writes data beside target and returns the temporary name. It also returns the
// name when the data did not fit, so the caller does not try the same write in place.
func fileStage(target string, data []byte, mode os.FileMode, old os.FileInfo) (string, error) {
	tmp, err := os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+".*")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		_ = os.Remove(name) //nolint:errcheck
		return name, err
	}
	err = os.Chmod(name, mode)
	if err == nil && old != nil {
		err = fileOwnerCopy(name, target, old)
	}
	if err != nil {
		_ = os.Remove(name) //nolint:errcheck
		return "", err
	}
	return name, nil
}
