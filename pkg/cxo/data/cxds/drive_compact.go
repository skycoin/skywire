//go:build !js

// Package cxds pkg/cxo/data/cxds/drive_compact.go c2-net-cxo
//
// Startup GC and compaction of the on-disk CXDS. bbolt never shrinks, so this rewrites
// only rc>0 objects. Dropped leaves are re-fetched from peers.
package cxds

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"time"

	bolt "github.com/0magnet/bbolt"
)

// compactBatchBytes bounds each rewrite tx, since bbolt holds dirty pages in RAM and one
// tx OOM-killed an 18 GB rewrite. A var so tests can shrink it.
var compactBatchBytes = int64(32) << 20 // 32 MiB

// compactBatches is how many write transactions the last rewrite committed
// (read by tests to prove the copy was batched).
var compactBatches int

// compactMinFileBytes is the smallest store considered for compaction. A var so tests can
// lower it.
var compactMinFileBytes = int64(1) << 30 // 1 GiB

const (
	// compactMinDeadFrac compacts only when this fraction of object volume is dead (rc==0).
	compactMinDeadFrac = 0.40
	// compactMinFreeFrac also compacts when this fraction of the file is free pages, which
	// runtime deletes leave and only a rewrite returns.
	compactMinFreeFrac = 0.50
	// compactRescanGrowth skips rescanning a store that was not compacted until its file
	// grows by this factor.
	compactRescanGrowth = 1.25
)

// gcCheckedSizeKey records the file size at the last no-compact scan. It is versioned so
// a memo from weaker criteria cannot veto a rescan.
var gcCheckedSizeKey = []byte("gc_checked_size_v2")

func putUint64Meta(b *bolt.Bucket, key []byte, v uint64) error {
	var ub [8]byte
	binary.BigEndian.PutUint64(ub[:], v)
	return b.Put(key, ub[:])
}

func getUint64Meta(b *bolt.Bucket, key []byte) uint64 {
	v := b.Get(key)
	if len(v) != 8 {
		return 0
	}
	return binary.BigEndian.Uint64(v)
}

func putUint32Meta(b *bolt.Bucket, key []byte, v uint32) error {
	var ub [4]byte
	binary.BigEndian.PutUint32(ub[:], v)
	return b.Put(key, ub[:])
}

// startupGCCompact rewrites a bloated store to a temp file, swapped in only on success,
// and returns bytes reclaimed. It runs before the main handle opens.
func startupGCCompact(fileName string) (reclaimed int64, err error) {
	fi, sErr := os.Stat(fileName)
	if sErr != nil || fi.Size() < compactMinFileBytes {
		return 0, nil
	}
	origSize := fi.Size()

	src, oErr := bolt.Open(fileName, 0644, &bolt.Options{Timeout: 500 * time.Millisecond})
	if oErr != nil {
		return 0, oErr
	}
	srcOpen := true
	closeSrc := func() {
		if srcOpen {
			_ = src.Close() //nolint:errcheck // best-effort cleanup close
			srcOpen = false
		}
	}
	defer closeSrc()

	// Skip re-scanning a store recently checked that has not grown enough.
	var checked uint64
	_ = src.View(func(tx *bolt.Tx) error { //nolint:errcheck // read-only probe; on error checked stays 0
		if m := tx.Bucket(metaBucket); m != nil {
			checked = getUint64Meta(m, gcCheckedSizeKey)
		}
		return nil
	})
	if checked > 0 && uint64(origSize) <= uint64(float64(checked)*compactRescanGrowth) { //nolint:gosec // file sizes are non-negative
		return 0, nil
	}

	// Scan: live vs dead volume (the on-disk volume_* stats are unreliable, so we
	// measure directly).
	var liveVol, deadVol, liveCount uint64
	if sErr = src.View(func(tx *bolt.Tx) error {
		o := tx.Bucket(objsBucket)
		if o == nil {
			return nil
		}
		return o.ForEach(func(_, v []byte) error {
			if len(v) < 4 {
				return nil
			}
			dv := uint64(len(v) - 4) //nolint:gosec // len>=4 checked above
			if getRefsCount(v) > 0 {
				liveVol += dv
				liveCount++
			} else {
				deadVol += dv
			}
			return nil
		})
	}); sErr != nil {
		return 0, sErr
	}

	// Detect a sparse file from the scan, since bbolt loads its freelist lazily and it can
	// read as empty just after open.
	totalVol := liveVol + deadVol
	sparse := float64(totalVol) < (1-compactMinFreeFrac)*float64(origSize)
	mostlyLive := totalVol == 0 || float64(deadVol) < compactMinDeadFrac*float64(totalVol)
	if mostlyLive && !sparse {
		// Mostly live — remember this size so we don't rescan until it grows.
		_ = src.Update(func(tx *bolt.Tx) error { //nolint:errcheck // best-effort meta write
			if m := tx.Bucket(metaBucket); m != nil {
				return putUint64Meta(m, gcCheckedSizeKey, uint64(origSize)) //nolint:gosec // file sizes are non-negative
			}
			return nil
		})
		return 0, nil
	}

	// Copy the meta bucket, then live objects in batches, into a temp file and swap. NoSync
	// is safe since a failed temp file is discarded.
	tmp := fileName + ".compact"
	_ = os.Remove(tmp) //nolint:errcheck // clear any stale temp; absence is fine
	dst, dErr := bolt.Open(tmp, 0644, &bolt.Options{Timeout: 500 * time.Millisecond, NoSync: true})
	if dErr != nil {
		return 0, dErr
	}
	cErr := dst.Update(func(dtx *bolt.Tx) error {
		mo, e := dtx.CreateBucketIfNotExists(metaBucket)
		if e != nil {
			return e
		}
		if e = mo.Put(versionKey, versionBytes()); e != nil {
			return e
		}
		// Fix the stats for the live-only store. The schema stores volume as uint32, which the
		// live set fits.
		if e = putUint32Meta(mo, amountAllKey, uint32(liveCount)); e != nil { //nolint:gosec
			return e
		}
		if e = putUint32Meta(mo, amountUsedKey, uint32(liveCount)); e != nil { //nolint:gosec
			return e
		}
		if e = putUint32Meta(mo, volumeAllKey, uint32(liveVol)); e != nil { //nolint:gosec
			return e
		}
		if e = putUint32Meta(mo, volumeUsedKey, uint32(liveVol)); e != nil { //nolint:gosec
			return e
		}
		_, e = dtx.CreateBucketIfNotExists(objsBucket)
		return e
	})
	if cErr == nil {
		cErr = copyLiveBatched(dst, src)
	}
	if cErr == nil {
		cErr = dst.Sync()
	}
	_ = dst.Close() //nolint:errcheck // best-effort cleanup close
	if cErr != nil {
		_ = os.Remove(tmp) //nolint:errcheck // discard failed temp
		return 0, cErr
	}

	closeSrc() // release the lock before swapping the file
	if rErr := os.Rename(tmp, fileName); rErr != nil {
		_ = os.Remove(tmp) //nolint:errcheck // discard temp on rename failure
		return 0, rErr
	}
	if nfi, e := os.Stat(fileName); e == nil {
		reclaimed = origSize - nfi.Size()
	}
	return reclaimed, nil
}

// copyLiveBatched copies rc>0 objects into dst, committing every compactBatchBytes to
// bound memory. src is opened exclusively and only read.
func copyLiveBatched(dst, src *bolt.DB) error {
	compactBatches = 0
	var last []byte
	for {
		done := false
		var n int64
		err := dst.Update(func(dtx *bolt.Tx) error {
			ob := dtx.Bucket(objsBucket)
			return src.View(func(stx *bolt.Tx) error {
				so := stx.Bucket(objsBucket)
				if so == nil {
					done = true
					return nil
				}
				c := so.Cursor()
				var k, v []byte
				if last == nil {
					k, v = c.First()
				} else if k, v = c.Seek(last); k != nil && bytes.Equal(k, last) {
					k, v = c.Next()
				}
				for ; k != nil; k, v = c.Next() {
					if len(v) >= 4 && getRefsCount(v) > 0 {
						if e := ob.Put(k, v); e != nil {
							return e
						}
						n += int64(len(v))
					}
					last = append(last[:0], k...)
					if n >= compactBatchBytes {
						return nil // commit this batch; the next resumes after last
					}
				}
				done = true
				return nil
			})
		})
		compactBatches++
		if err != nil {
			return err
		}
		if done {
			return nil
		}
	}
}

// maybeStartupGCCompact reports reclaimed space to stderr. Failures are logged and never
// block opening the store.
func maybeStartupGCCompact(fileName string) {
	reclaimed, err := startupGCCompact(fileName)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cxds: startup GC/compaction skipped for %s: %v\n", fileName, err)
		return
	}
	if reclaimed > 0 {
		fmt.Fprintf(os.Stderr, "cxds: startup GC/compaction reclaimed %d bytes (%.1f MiB) from %s\n",
			reclaimed, float64(reclaimed)/(1<<20), fileName)
	}
}
