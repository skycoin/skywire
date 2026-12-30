// Package ui2 pkg/visor/ui2/files_download.go c3-vis-core
package ui2

import (
	"context"
	"fmt"
)

// FilesDownload is a running download of the Files tab.
type FilesDownload struct {
	Name string
	// Size is 0 when it is not known, as for a folder.
	Size int64
	Sent int64
	// Speed is in bytes per second, or negative while it is not known.
	Speed float64
}

// progress reads like the text ui2.js writes for an upload.
func (d FilesDownload) progress(ctx context.Context) string {
	if d.Sent == 0 {
		return T(ctx, "files.download-waiting")
	}
	text := fmt.Sprintf("%.1f", float64(d.Sent)/1e6)
	if d.Size > 0 {
		text += fmt.Sprintf(" / %.1f", float64(d.Size)/1e6)
	}
	text += " MB"
	if d.Speed >= 0 {
		text += fmt.Sprintf(", %.1f MB/s", d.Speed/1e6)
	}
	return text
}

// filesDownloadsTrigger asks every second only while something is downloaded. ui2.js sends
// filesDownload when a download is clicked.
func filesDownloadsTrigger(downloads []FilesDownload) string {
	if len(downloads) == 0 {
		return "filesDownload from:body"
	}
	return "every 1s [document.visibilityState === 'visible'], filesDownload from:body"
}
