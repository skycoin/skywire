// Package bbolthealth pkg/util/bbolthealth/repair.go c0-com-util
// helper for bbolt files. Used by visor subsystems whose bbolt stores
// hold rebuildable data (telemetry, content-addressed CXO leaves, etc.)
// where automatic recover-by-deletion is preferred over a panic at
// commit time.
//
// Motivation: bbolt's commit path runs in an internal batch goroutine
// triggered via time.AfterFunc, so an inconsistency assertion (e.g.
// "circular dependency occurred" from WriteInodeToPage) panics in a
// goroutine the caller can't recover. Trying to open a known-corrupt
// file just defers the crash to first write. The cheap defense is to
// integrity-check the file BEFORE the real open and move it aside if
// it fails.
package bbolthealth

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime/debug"
	"syscall"
	"time"

	bolt "github.com/0magnet/bbolt"
	bolterrors "github.com/0magnet/bbolt/errors"
)

// RepairIfCorrupt opens the bbolt file at path (if it exists), runs a
// synchronous integrity walk of every reachable page, and — if any
// problem is found — moves the file aside with a timestamped
// ".corrupt.<unix>" suffix so the subsequent bolt.Open creates a
// fresh, empty file.
//
// Returns nil when:
//   - the file doesn't exist (nothing to check)
//   - the file passes the integrity check
//   - a corrupt file was successfully moved aside
//   - the file could not be opened for a reason that says nothing about
//     its content, such as another process holding its lock; the caller's
//     own open then waits or reports it
//
// Returns an error only when:
//   - statting the path failed for a reason other than non-existence
//   - a corrupt file CANNOT be moved aside (permissions, ENOSPC)
//
// In the move-failed case, opening the existing file would just
// defer a process-killing panic, so callers should propagate.
//
// The integrity check uses a WRITABLE open (not ReadOnly): bbolt
// only initializes the freelist on a writable open, and the freelist
// is precisely where the kind of inconsistencies that trigger
// commit-time panics live. The handle is closed immediately so the
// caller's real open isn't blocked.
//
// Both bolt.Open and the synchronous integrity walk can panic on
// corruption (freelist inconsistencies like "invalid freelist page:
// N, page type is leaf" during Open; FastCheck page assertions during
// the walk). The probe wraps both in recover() so a panic during the
// integrity check is treated as proof of corruption and the file is
// moved aside, rather than propagating up to crash-loop the caller.
// (bbolt's own tx.Check() is unusable here: it scans in an internal
// goroutine whose panic recover() cannot reach — see probeIntegrity.)
//
// Callers that want operator visibility into the repair should
// snapshot the directory's ".corrupt.<unix>" entries before calling
// and re-scan after to detect a new entry — RepairIfCorrupt itself
// does no logging (no logger dependency).
func RepairIfCorrupt(path string) error {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("bbolthealth: stat %s: %w", path, err)
	}
	probeErr := checkTruncated(path)
	if probeErr == nil {
		probeErr = probeIntegrity(path)
	}
	if probeErr != nil {
		return moveCorruptAside(path, probeErr)
	}
	return nil
}

// probeIntegrity opens the file, walks every reachable page
// synchronously, and closes the handle. Returns nil on a clean file.
// Returns an error describing the failure on any of: open error, walk
// error, or panic from inside Open / the walk (which bbolt throws on
// freelist inconsistencies and on FastCheck page-header assertions).
// The recover() block is the load-bearing piece — and the walk MUST be
// synchronous (not tx.Check(), which panics in its own goroutine) so
// that recover() actually catches the corruption panic instead of the
// visor crash-looping.
func probeIntegrity(path string) (probeErr error) {
	// A truncated file leaves pages past its end in the mmap. Reading one
	// is a memory fault, so turn faults into panics the recover can catch.
	defer debug.SetPanicOnFault(debug.SetPanicOnFault(true))
	defer func() {
		if r := recover(); r != nil {
			probeErr = fmt.Errorf("panic during integrity check: %v", r)
		}
	}()

	db, openErr := bolt.Open(path, 0600, &bolt.Options{
		Timeout: 5 * time.Second,
	})
	if openErr != nil {
		if !openErrorMeansCorrupt(openErr) {
			return nil
		}
		// File exists but bbolt won't open it — header corruption,
		// or truncation.
		return fmt.Errorf("open: %w", openErr)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil && probeErr == nil {
			// Close after a clean Check failing is unusual but not
			// itself proof of corruption — keep probeErr nil and let
			// the caller's real open surface any persistent close-
			// time issue.
			_ = closeErr //nolint:errcheck
		}
	}()

	// Integrity probe: a SYNCHRONOUS full walk of every reachable b-tree page.
	//
	// We deliberately do NOT use bbolt's tx.Check(): it runs its consistency
	// scan in an internal goroutine (`go tx.check(ch)`), so a page-assertion
	// panic — e.g. bbolt v1.4.x FastCheck "Page expected to be: N, but self
	// identifies as 0" on an SD-card-corrupted file — fires in THAT goroutine,
	// which no caller-side recover() can reach. That defeated probeIntegrity's
	// recover() entirely and crash-looped the visor (the very thing
	// bbolthealth exists to prevent).
	//
	// Instead we cursor-walk all buckets and keys ourselves. Every page access
	// goes through tx.page(), which runs the same FastCheck — but now
	// synchronously, in THIS goroutine, where the deferred recover() above
	// converts the panic into a corruption verdict and moves the file aside.
	// Combined with the writable Open above (which surfaces freelist
	// corruption synchronously), this covers the corruption modes that
	// actually crash a visor at access time.
	if viewErr := db.View(walkAllPages); viewErr != nil {
		return fmt.Errorf("integrity walk: %w", viewErr)
	}
	return nil
}

// openErrorMeansCorrupt tells an error about the file's content from one
// about opening it: a lock held by a visor that is still shutting down, or
// an error from the operating system. Moving a healthy file aside for those
// loses its data. EIO is the exception: the disk cannot read the file back.
func openErrorMeansCorrupt(err error) bool {
	var errno syscall.Errno
	if errors.Is(err, bolterrors.ErrTimeout) {
		return false
	}
	return !errors.As(err, &errno) || errno == syscall.EIO
}

// walkAllPages forces synchronous access to every reachable b-tree page by
// cursoring over all buckets (recursing into nested buckets) and all keys. A
// corrupt page panics inside tx.page()'s FastCheck during this walk — in the
// caller's goroutine, so probeIntegrity's recover() catches it.
func walkAllPages(tx *bolt.Tx) error {
	return tx.ForEach(func(_ []byte, b *bolt.Bucket) error {
		return walkBucket(b)
	})
}

// walkBucket cursors over every key in b, recursing into nested buckets so the
// whole sub-tree's pages are touched.
func walkBucket(b *bolt.Bucket) error {
	return b.ForEach(func(k, v []byte) error {
		if v != nil {
			return nil // plain key — its leaf page was already read
		}
		// A nil value marks a nested bucket; descend to touch its pages.
		if sub := b.Bucket(k); sub != nil {
			return walkBucket(sub)
		}
		return nil
	})
}

// moveCorruptAside renames the bbolt file at path to
// "<path>.corrupt.<unix-ts>". Returns an error only when the rename
// itself fails. The reason argument is preserved in the error message
// so the operator can see why the file was set aside.
func moveCorruptAside(path string, reason error) error {
	bak := fmt.Sprintf("%s.corrupt.%d", path, time.Now().Unix())
	if err := os.Rename(path, bak); err != nil {
		return fmt.Errorf("bbolthealth: %s corrupt (%v); also failed to move aside to %s: %w",
			path, reason, bak, err)
	}
	return nil
}

// checkTruncated reports a file shorter than the page count its newest meta
// page records. bbolt does not check this, and reading a page past the end
// faults on unix, while on Windows the file is grown with zeros and Open
// panics without returning a handle to close, so the file cannot be moved.
func checkTruncated(path string) error {
	f, err := os.Open(path) //nolint:gosec // path is the caller's db file
	if err != nil {
		return nil // let the bbolt open report it
	}
	defer f.Close() //nolint:errcheck
	fi, err := f.Stat()
	if err != nil {
		return nil
	}
	// Meta layout from bbolt internal/common: a 16-byte page header, then
	// magic, version, pageSize, flags, root (16), freelist, pgid, txid.
	readMeta := func(off int64) (pageSize uint32, pgid, txid uint64, ok bool) {
		var b [72]byte
		if _, err := f.ReadAt(b[:], off); err != nil {
			return 0, 0, 0, false
		}
		if binary.LittleEndian.Uint32(b[16:]) != 0xED0CDAED {
			return 0, 0, 0, false
		}
		return binary.LittleEndian.Uint32(b[24:]), binary.LittleEndian.Uint64(b[56:]), binary.LittleEndian.Uint64(b[64:]), true
	}
	ps, pgid, txid, ok := readMeta(0)
	if !ok || ps == 0 {
		return nil
	}
	if _, pgid1, txid1, ok1 := readMeta(int64(ps)); ok1 && txid1 > txid {
		pgid = pgid1
	}
	if want := int64(pgid) * int64(ps); fi.Size() < want { //nolint:gosec // page counts fit in int64
		return fmt.Errorf("truncated: %d bytes, meta records %d pages of %d", fi.Size(), pgid, ps)
	}
	return nil
}
