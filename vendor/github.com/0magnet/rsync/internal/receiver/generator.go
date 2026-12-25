package receiver

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/0magnet/rsync"
	"github.com/0magnet/rsync/internal/rsyncchecksum"
	"github.com/0magnet/rsync/internal/rsynccommon"
	"github.com/0magnet/rsync/internal/rsyncopts"
)

// rsync/generator.c:generate_files()
func (rt *Transfer) GenerateFiles(fileList []*File) error {
	phase := 0
	for idx, f := range fileList {
		if err := rt.recvGenerator(idx, f); err != nil {
			return err
		}
	}
	phase++
	if rt.Opts.DebugGTE(rsyncopts.DEBUG_GENR, 1) {
		rt.Logger.Printf("generateFiles phase=%d", phase)
	}
	if err := rt.Conn.WriteInt32(-1); err != nil {
		return err
	}

	// TODO: re-do any files that failed
	phase++
	if rt.Opts.DebugGTE(rsyncopts.DEBUG_GENR, 1) {
		rt.Logger.Printf("generateFiles phase=%d", phase)
	}
	if err := rt.Conn.WriteInt32(-1); err != nil {
		return err
	}

	// NOTE: touchUpDirs is called from [Transfer.Do]
	// so that both goroutines (generator and receiver)
	// have finished before we set final permissions.

	if rt.Opts.DebugGTE(rsyncopts.DEBUG_GENR, 1) {
		rt.Logger.Printf("generateFiles finished")
	}
	return nil
}

func (rt *Transfer) touchUpDirs() error {
	// The deepest first: a parent may lose the permission to look inside.
	for _, d := range slices.Backward(rt.retouchDirs) {
		if rt.Opts.DebugGTE(rsyncopts.DEBUG_TIME, 2) {
			rt.Logger.Printf("touchUpDirs: %s (%v)", d.f.Name, d.perm)
		}
		if err := rt.setPerms(d.f, d.perm); err != nil {
			return err
		}
	}
	return nil
}

// rsync/generator.c:skip_file
func (rt *Transfer) skipFile(f *File, st os.FileInfo) (bool, error) {
	if st.Size() != f.Length {
		return false, nil
	}

	if rt.Opts.AlwaysChecksum {
		checksum, err := rsyncchecksum.RootChecksum(rt.DestRoot, f.Name)
		if err != nil {
			return false, err
		}
		return bytes.Equal(f.Checksum[:], checksum[:]), nil
	}

	// TODO: size only

	if rt.Opts.IgnoreTimes {
		return false, nil
	}

	return modTimeEqual(st.ModTime(), f.ModTime), nil
}

func modTimeEqual(a, b time.Time) bool {
	a = a.Truncate(time.Second)
	b = b.Truncate(time.Second)
	return a.Equal(b)
}

// rsync/rsync.c:set_perms
func (rt *Transfer) setPerms(f *File, perm fs.FileMode) error {
	if rt.Opts.DryRun {
		return nil
	}

	st, err := rt.DestRoot.Lstat(f.Name)
	if err != nil {
		return err
	}

	isLink := f.Mode&rsync.S_IFMT == rsync.S_IFLNK
	if rt.Opts.PreserveTimes &&
		!isLink &&
		!modTimeEqual(st.ModTime(), f.ModTime) {
		if err := rt.DestRoot.Chtimes(f.Name, f.ModTime, f.ModTime); err != nil {
			return err
		}
	}

	_, err = rt.setUid(f, st)
	if err != nil {
		return err
	}

	if !isLink {
		// A change of the owner clears the setuid and setgid bits.
		if st, err = rt.DestRoot.Lstat(f.Name); err != nil {
			return err
		}
		if !rt.Opts.PreservePerms && st.IsDir() {
			perm |= st.Mode() & fs.ModeSetgid // from the folder it is in
		}
		if st.Mode()&chmodBits != perm { // only call Chmod if the permissions actually differ
			if err := rt.DestRoot.Chmod(f.Name, perm); err != nil {
				return err
			}
		}
	}

	return nil
}

// rsync/generator.c:recv_generator
func (rt *Transfer) recvGenerator(idx int, f *File) error {
	if rt.listOnly() {
		name := f.Name
		if f.LinkTarget != "" {
			name += " -> " + f.LinkTarget
		}
		fmt.Fprintf(rt.Env.Stdout, "%s %14s %s %s\n",
			listedMode(f.Mode),
			listedSize(f.Length),
			f.ModTime.Format("2006/01/02 15:04:05"),
			name)
		return nil
	}
	if rt.Opts.DebugGTE(rsyncopts.DEBUG_GENR, 1) {
		rt.Logger.Printf("recv_generator(f=%+v)", f)
	}

	local := filepath.Join(rt.Dest, f.Name)
	st, err := rt.DestRoot.Lstat(f.Name)

	mode := f.Mode & rsync.S_IFMT
	if mode == rsync.S_IFDIR {
		if rt.Opts.DryRun {
			return nil
		}
		if err == nil && !st.IsDir() {
			// A file (not a directory) with this name exists. Delete it so that
			// we can create a directory instead.
			if !rt.makeWay(f.Name, st) {
				return nil
			}
			err = fmt.Errorf("file removed")
		}
		var destSt os.FileInfo
		if err == nil {
			destSt = st
		}
		perm := rt.destPerm(f, destSt)
		if err != nil {
			if rt.Opts.DebugGTE(rsyncopts.DEBUG_GENR, 1) {
				rt.Logger.Printf("MkdirAll(%s, %v)", f.Name, perm)
			}
			if err := rt.DestRoot.MkdirAll(f.Name, perm.Perm()); err != nil {
				// TODO: EEXIST is okay
				return err
			}
			// fallthrough to setPerms and return nil
		}
		if perm&syscall.S_IWUSR == 0 || rt.Opts.PreserveTimes {
			// The directory is lacking write permission,
			// so we need to create it writeable as long as
			// we are creating files inside that directory.
			// touchUpDirs will fix permissions afterwards, and the
			// modification time, which those files change.
			rt.retouchDirs = append(rt.retouchDirs, retouchDir{
				f:    f,
				perm: perm,
			})
			perm |= syscall.S_IWUSR
		}
		if err := rt.setPerms(f, perm); err != nil {
			return err
		}
		return nil
	}

	var destSt os.FileInfo
	if err == nil && !st.IsDir() {
		destSt = st
	}
	perm := rt.destPerm(f, destSt)

	if rt.Opts.PreserveLinks && mode == rsync.S_IFLNK {
		// TODO: safe_symlinks option
		if err == nil {
			// local file exists, verify target matches
			if target, err := rt.DestRoot.Readlink(f.Name); err == nil {
				if rt.Opts.DebugGTE(rsyncopts.DEBUG_GENR, 1) {
					rt.Logger.Printf("existing target: %q", target)
				}
				if target == f.LinkTarget {
					if err := rt.setPerms(f, perm); err != nil {
						return err
					}
					return nil // skip
				}
				// fallthrough to create or replace the symlink
			}
			// fallthrough to create or replace the symlink
		}
		if rt.Opts.DebugGTE(rsyncopts.DEBUG_GENR, 1) {
			rt.Logger.Printf("symlink %s -> %s", f.Name, f.LinkTarget)
		}
		if rt.Opts.DryRun {
			return nil
		}
		if err == nil && st.IsDir() && !rt.makeWay(f.Name, st) {
			return nil
		}
		if err := symlink(rt.DestRoot, f.LinkTarget, f.Name); err != nil {
			return err
		}
		if err := rt.setPerms(f, perm); err != nil {
			return err
		}
		return nil
	}

	if rt.Opts.PreserveDevices && (mode == rsync.S_IFCHR ||
		mode == rsync.S_IFBLK ||
		mode == rsync.S_IFSOCK ||
		mode == rsync.S_IFIFO) {
		if rt.Opts.DryRun {
			return nil
		}
		if err := rt.createDevice(f, st, perm); err != nil {
			return err
		}
		return rt.setPerms(f, perm)
	}

	if rt.Opts.PreserveHardlinks {
		// TODO: hard link check
	}

	if !f.FileMode().IsRegular() {
		// None of the Preserve* options is enabled, so just skip over
		// non-regular files.
		return nil
	}

	requestFullFile := func() error {
		if rt.Opts.DebugGTE(rsyncopts.DEBUG_GENR, 1) {
			rt.Logger.Printf("requesting: %s", f.Name)
		}
		if err := rt.Conn.WriteInt32(int32(idx)); err != nil {
			return err
		}
		if rt.Opts.DryRun {
			return nil
		}
		var sh rsync.SumHead
		if err := sh.WriteTo(rt.Conn); err != nil {
			return err
		}
		return nil
	}

	// rsync/generator.c:recv_generator, update_only
	if rt.Opts.UpdateOnly && err == nil && st.Mode().IsRegular() &&
		st.ModTime().Truncate(time.Second).After(f.ModTime) {
		if rt.Opts.InfoGTE(rsyncopts.INFO_SKIP, 1) {
			rt.Logger.Printf("%s is newer", f.Name)
		}
		return nil
	}

	if rt.Opts.KeepPartial {
		sent, err := rt.recvGeneratorPartial(idx, f)
		if err != nil {
			return err
		}
		if sent {
			return nil
		}
		// no partial file? fall through.
	}

	// In a dry run, a file can be where the directory of f would be.
	if os.IsNotExist(err) || err != nil && rt.Opts.DryRun {
		return requestFullFile()
	}
	if err != nil {
		return err
	}

	if !st.Mode().IsRegular() {
		// A non-regular file with this name exists. Delete it so that we can
		// create our file instead.
		if !rt.Opts.DryRun && !rt.makeWay(f.Name, st) {
			return nil
		}
		return requestFullFile()
	}

	skip, err := rt.skipFile(f, st)
	if err != nil {
		return err
	}
	if skip {
		if rt.Opts.InfoGTE(rsyncopts.INFO_SKIP, 1) {
			rt.Logger.Printf("skipping %s", local)
		}
		if err := rt.setPerms(f, perm); err != nil {
			return err
		}
		return nil
	}

	if rt.Opts.DryRun {
		if err := rt.Conn.WriteInt32(int32(idx)); err != nil {
			return err
		}

		return nil
	}

	// TODO: if deltas are disabled, request the file in full

	in, err := rt.DestRoot.Open(f.Name)
	if err != nil {
		rt.Logger.Printf("failed to open %s, continuing: %v", local, err)
		return requestFullFile()
	}
	defer in.Close()

	if rt.Opts.DebugGTE(rsyncopts.DEBUG_GENR, 1) {
		rt.Logger.Printf("sending sums for: %s", f.Name)
	}
	if err := rt.Conn.WriteInt32(int32(idx)); err != nil {
		return err
	}

	return rt.generateAndSendSums(in, st.Size())
}

func (rt *Transfer) recvGeneratorPartial(idx int, f *File) (bool, error) {
	// See if there is a partial file we can resume from.
	partialName := rt.partialName(f.Name)
	partial, err := rt.DestRoot.Open(partialName)
	if os.IsNotExist(err) {
		// No partial file, request the full file.
		return false, nil
	}
	if err != nil {
		rt.Logger.Printf("failed to open partial file %s, continuing: %v", partialName, err)
		return false, nil
	}
	defer partial.Close()
	st, err := partial.Stat()
	if err != nil {
		rt.Logger.Printf("failed to stat partial file %s, continuing: %v", partialName, err)
		return false, nil
	}

	if rt.Opts.DryRun {
		if err := rt.Conn.WriteInt32(int32(idx)); err != nil {
			return true, err
		}

		return true, nil
	}

	// TODO: if deltas are disabled, request the file in full

	if rt.Opts.DebugGTE(rsyncopts.DEBUG_GENR, 1) {
		rt.Logger.Printf("sending sums for: %s", f.Name)
	}
	if err := rt.Conn.WriteInt32(int32(idx)); err != nil {
		return true, err
	}

	return true, rt.generateAndSendSums(partial, st.Size())
}

// rsync/generator.c:generate_and_send_sums
func (rt *Transfer) generateAndSendSums(in *os.File, fileLen int64) error {
	sh := rsynccommon.SumSizesSqroot(fileLen)
	if err := sh.WriteTo(rt.Conn); err != nil {
		return err
	}
	buf := make([]byte, int(sh.BlockLength))
	remaining := fileLen
	for i := int32(0); i < sh.ChecksumCount; i++ {
		n1 := min(int64(sh.BlockLength), remaining)
		b := buf[:n1]
		if _, err := io.ReadFull(in, b); err != nil {
			return err
		}

		sum1 := rsyncchecksum.Checksum1(b)
		sum2 := rsyncchecksum.Checksum2(rt.Seed, b)
		if err := rt.Conn.WriteInt32(int32(sum1)); err != nil {
			return err
		}
		if _, err := rt.Conn.Writer.Write(sum2); err != nil {
			return err
		}
		remaining -= n1
	}
	return nil
}
