//go:build !mobile

// Package visor pkg/visor/hypervisor_file_download.go c3-vis-core
package visor

import (
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/ui2"
)

// fileDownloadSpeedSpan is the time a speed is taken over, short so that a stall shows.
const fileDownloadSpeedSpan = 3 * time.Second

// fileDownloads are the running downloads of the Files tab, in the order they began.
type fileDownloads struct {
	mu      sync.Mutex
	running []*fileDownload
}

// fileDownload counts what the browser took.
type fileDownload struct {
	pk   cipher.PubKey
	name string
	size atomic.Int64 // 0 while unknown, and for a folder
	sent atomic.Int64
	seen []fileDownloadSeen // under the lock of fileDownloads
}

type fileDownloadSeen struct {
	at   time.Time
	sent int64
}

// Begin lists a download until end is called.
func (d *fileDownloads) Begin(pk cipher.PubKey, name string) (one *fileDownload, end func()) {
	one = &fileDownload{pk: pk, name: name}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.running = append(d.running, one)
	return one, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.running = slices.DeleteFunc(d.running, func(other *fileDownload) bool { return other == one })
	}
}

// Of returns the downloads from the visor pk, with the speed since recent calls.
func (d *fileDownloads) Of(pk cipher.PubKey, now time.Time) []ui2.FilesDownload {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []ui2.FilesDownload
	for _, one := range d.running {
		if one.pk == pk {
			sent := one.sent.Load()
			out = append(out, ui2.FilesDownload{Name: one.name, Size: one.size.Load(), Sent: sent, Speed: one.speed(now, sent)})
		}
	}
	return out
}

// speed is in bytes per second, or -1 while it is not known.
func (o *fileDownload) speed(now time.Time, sent int64) float64 {
	o.seen = append(o.seen, fileDownloadSeen{now, sent})
	for len(o.seen) > 2 && now.Sub(o.seen[1].at) >= fileDownloadSpeedSpan {
		o.seen = o.seen[1:]
	}
	span := now.Sub(o.seen[0].at)
	if span < fileDownloadSpeedSpan/6 {
		return -1
	}
	return float64(sent-o.seen[0].sent) / span.Seconds()
}

// Writer counts what w takes.
func (o *fileDownload) Writer(w io.Writer) io.Writer { return fileDownloadWriter{w, &o.sent} }

type fileDownloadWriter struct {
	to   io.Writer
	sent *atomic.Int64
}

func (w fileDownloadWriter) Write(b []byte) (int, error) {
	n, err := w.to.Write(b)
	w.sent.Add(int64(n))
	return n, err
}
