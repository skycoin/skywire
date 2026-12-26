// Package dmsgscp pkg/dmsg/dmsgscp/partial_file.go c3-net-dmsg
package dmsgscp

import (
	"os"
	"path/filepath"
)

// partialFile receives a file under a temporary name beside its target. The
// target keeps its old content until Commit, so a lost connection spares it.
type partialFile struct {
	*os.File
	target  string
	settled bool
}

// partialFileCreate starts a file that will become target. mode is for a new
// file, an existing one keeps its own mode and owner.
func partialFileCreate(target string, mode os.FileMode) (*partialFile, error) {
	inPlace := func() (*partialFile, error) {
		f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode) //nolint:gosec // the callers check the path
		if err != nil {
			return nil, err
		}
		return &partialFile{File: f}, nil
	}
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		target = resolved
	}
	replaced, err := os.Stat(target)
	if err == nil {
		if !replaced.Mode().IsRegular() { // a device or a pipe is written, never replaced
			return inPlace()
		}
		writable, err := os.OpenFile(target, os.O_WRONLY, 0) //nolint:gosec // the callers check the path
		if err != nil {
			return nil, err
		}
		writable.Close() //nolint:errcheck,gosec
		mode = replaced.Mode().Perm()
	}
	f, err := os.CreateTemp(filepath.Dir(target), ".skywire-scp-*")
	if err != nil {
		return inPlace() // such as a writable file in a folder that is not
	}
	p := &partialFile{File: f, target: target}
	if err := p.Chmod(mode); err != nil {
		p.Discard()
		return nil, err
	}
	if replaced != nil {
		if err := ownerCopy(f, replaced); err != nil {
			p.Discard()
			return inPlace()
		}
	}
	return p, nil
}

// Commit puts the received file in the place of its target.
func (p *partialFile) Commit() error {
	if err := p.Close(); err != nil {
		p.remove()
		return err
	}
	if p.target != "" {
		if err := os.Rename(p.Name(), p.target); err != nil {
			p.remove()
			return err
		}
	}
	p.settled = true
	return nil
}

// Discard drops a file that was not committed.
func (p *partialFile) Discard() {
	if p.settled {
		return
	}
	p.Close() //nolint:errcheck,gosec
	p.remove()
}

func (p *partialFile) remove() {
	p.settled = true
	if p.target != "" {
		os.Remove(p.Name()) //nolint:errcheck,gosec
	}
}
