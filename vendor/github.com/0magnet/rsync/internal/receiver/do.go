package receiver

import (
	"errors"
	"fmt"
	"sync"

	"github.com/0magnet/rsync/internal/rsyncopts"
	"github.com/0magnet/rsync/internal/rsyncstats"
	"github.com/0magnet/rsync/internal/rsyncwire"
	"golang.org/x/sync/errgroup"
)

// rsync/main.c:do_recv
func (rt *Transfer) Do(c *rsyncwire.Conn, fileList []*File, noReport bool) (*rsyncstats.TransferStats, error) {
	rt.defaultPerms = defaultPerms()

	if rt.Opts.DeleteMode {
		if err := rt.deleteFiles(fileList); err != nil {
			return nil, err
		}
	}

	var eg errgroup.Group
	// Wrap both, the generator and the receiver goroutine, in waitFor() calls
	// to ensure we don’t block on the generator when the receiver returns an
	// error, or vice versa (instead, return and let the goroutine finish in the
	// background).
	// waitFor calls f and waits for it to complete, but only until the specified
	// context is cancelled.
	var closeOnce sync.Once
	closeOnErr := func(err error) error {
		if err != nil {
			closeOnce.Do(func() { c.Close() })
		}
		return err
	}
	eg.Go(func() error { return closeOnErr(rt.GenerateFiles(fileList)) })
	eg.Go(func() error { return closeOnErr(rt.RecvFiles(fileList)) })
	if err := eg.Wait(); err != nil {
		return nil, err
	}
	if len(rt.retouchDirs) > 0 /* || rt.retouchDirTimes */ {
		if err := rt.touchUpDirs(); err != nil {
			return nil, err
		}
	}

	var stats *rsyncstats.TransferStats
	if !noReport {
		var err error
		stats, err = rt.report(c)
		if err != nil {
			return nil, err
		}
	}

	// send final goodbye message
	if err := c.WriteInt32(-1); err != nil {
		return nil, err
	}

	if rt.IOErrors > 0 {
		return stats, errors.New("the sender could not read some files, see the messages above")
	}
	if rt.skipped > 0 {
		return stats, fmt.Errorf("%d items were not transferred, see the messages above", rt.skipped)
	}
	return stats, nil
}

// rsync/main.c:report
func (rt *Transfer) report(c *rsyncwire.Conn) (*rsyncstats.TransferStats, error) {
	// read statistics:
	// total bytes read (from network connection)
	read, err := c.ReadInt64()
	if err != nil {
		return nil, err
	}
	// total bytes written (to network connection)
	written, err := c.ReadInt64()
	if err != nil {
		return nil, err
	}
	// total size of files
	size, err := c.ReadInt64()
	if err != nil {
		return nil, err
	}
	if rt.Opts.DebugGTE(rsyncopts.DEBUG_CMD, 1) {
		rt.Logger.Printf("server sent stats: read=%d, written=%d, size=%d", read, written, size)
	}

	return &rsyncstats.TransferStats{
		Read:    read,
		Written: written,
		Size:    size,
	}, nil
}
