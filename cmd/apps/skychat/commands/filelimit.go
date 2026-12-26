// Package commands cmd/apps/skychat/commands/filelimit.go c4-app-chat
//
// Limits on received files. A peer offers a file with its size, and the
// receiver refuses one above --max-file-size, or one that would take the
// downloads dir past --max-files-total, before a byte of it is read.
// Nothing already on disk is ever removed to make room.
package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/spf13/pflag"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/history"
	"github.com/skycoin/skywire/pkg/skychat/xfer"
)

// Defaults for the file limits, in MB. 100 MB holds any photo, recorded
// clip or document and most short videos. 2048 MB keeps a full downloads
// dir well inside the 8 to 32 GB SD card of a single board computer.
const (
	fileSizeLimitDefaultMB   = 100
	filesTotalLimitDefaultMB = 2048
)

var (
	fileSizeLimitMB   int
	filesTotalLimitMB int
)

// File status of a file refused for its size or for the total cap.
const (
	fileStatusRefusedSize = "refused-size"
	fileStatusRefusedFull = "refused-full"
)

// fileLimitFlagsAdd registers the file limit flags on fs.
func fileLimitFlagsAdd(fs *pflag.FlagSet) {
	fs.IntVar(&fileSizeLimitMB, "max-file-size", fileSizeLimitDefaultMB, "largest file accepted from a peer, in MB (0 = no limit). Also the largest file this node sends")
	fs.IntVar(&filesTotalLimitMB, "max-files-total", filesTotalLimitDefaultMB, "total size of the skychat-downloads dir, in MB, above which new incoming files are refused (0 = no limit). Nothing is deleted to make room")
}

func megabytes(mb int) int64 {
	if mb <= 0 {
		return 0
	}
	return int64(mb) << 20
}

// fileSizeLimit is the largest file in bytes, zero for no limit.
func fileSizeLimit() int64 { return megabytes(fileSizeLimitMB) }

// filesTotalLimit is the cap on the downloads dir in bytes, zero for none.
func filesTotalLimit() int64 { return megabytes(filesTotalLimitMB) }

// fileTooLarge reports whether a file of size bytes is above the limit.
func fileTooLarge(size int64) bool {
	limit := fileSizeLimit()
	return limit > 0 && size > limit
}

// megabytesText renders a limit in bytes, in whole MB when it is one.
func megabytesText(n int64) string {
	if n > 0 && n%(1<<20) == 0 {
		return fmt.Sprintf("%d MB", n>>20)
	}
	return humanSize(n)
}

// errFileTooLargeToSend is a file above this node's own limit.
var errFileTooLargeToSend = errors.New("skychat: file too large to send")

// fileSendCheck refuses a file above this node's own limit before it is
// offered to anyone.
func fileSendCheck(size int64) error {
	if !fileTooLarge(size) {
		return nil
	}
	return fmt.Errorf("%w: it is %s, above this node's limit of %s (--max-file-size)",
		errFileTooLargeToSend, humanSize(size), megabytesText(fileSizeLimit()))
}

// uploadSize is the size of the multipart "file" upload in r, or 0.
func uploadSize(r *http.Request) int64 {
	if r.MultipartForm == nil || len(r.MultipartForm.File["file"]) == 0 {
		return 0
	}
	return r.MultipartForm.File["file"][0].Size
}

// fileRefusalText says why a peer refused a file we sent.
func fileRefusalText(err error) string {
	var re *xfer.RefusedError
	if !errors.As(err, &re) {
		return ""
	}
	if limit, ok := xfer.TooLargeLimit(re.Reason); ok {
		return "too large for the recipient (limit " + megabytesText(limit) + ")"
	}
	if re.Reason == xfer.StorageFullReason {
		return "the recipient's storage for received files is full"
	}
	return ""
}

// peerRefusalError is a send the peer refused for a limit, worded for the
// user who sent it.
type peerRefusalError struct {
	refused *xfer.RefusedError
	text    string
}

func (e *peerRefusalError) Error() string { return e.text }
func (e *peerRefusalError) Unwrap() error { return e.refused }

// fileSendErrorStatus is the HTTP status for a send refused by a size limit
// or a full peer, with the limit to name in a header. Zero for other errors.
func fileSendErrorStatus(err error) (int, int64) {
	switch {
	case errors.Is(err, errFileTooLargeToSend):
		return http.StatusRequestEntityTooLarge, fileSizeLimit()
	case errors.Is(err, xfer.ErrTooLarge):
		var re *xfer.RefusedError
		var limit int64
		if errors.As(err, &re) {
			limit, _ = xfer.TooLargeLimit(re.Reason)
		}
		return http.StatusRequestEntityTooLarge, limit
	case errors.Is(err, xfer.ErrStorageFull):
		return http.StatusInsufficientStorage, 0
	}
	return 0, 0
}

// fileSendErrorWrite answers a send refused by a limit, reporting whether
// err was one.
func fileSendErrorWrite(w http.ResponseWriter, err error) bool {
	code, limit := fileSendErrorStatus(err)
	if code == 0 {
		return false
	}
	if limit > 0 {
		w.Header().Set("X-Skychat-File-Limit", strconv.FormatInt(limit, 10))
	}
	http.Error(w, err.Error(), code)
	return true
}

// fileRefusalStatus is the file status and limit for a refusal by a peer.
func fileRefusalStatus(err error) (string, int64) {
	var re *xfer.RefusedError
	if !errors.As(err, &re) {
		return "", 0
	}
	if limit, ok := xfer.TooLargeLimit(re.Reason); ok {
		return fileStatusRefusedSize, limit
	}
	if re.Reason == xfer.StorageFullReason {
		return fileStatusRefusedFull, 0
	}
	return "", 0
}

// fileQuota tracks the received files in flight, so concurrent offers do
// not each see the same free space.
var fileQuota = struct {
	sync.Mutex
	inflight map[string]int64
}{inflight: map[string]int64{}}

// filesUsage is the size of every regular file under dir, skipping files
// still being received, whose full size is reserved instead.
func filesUsage(dir string) int64 {
	var total int64
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error { //nolint:errcheck
		if err != nil || d.IsDir() {
			return nil
		}
		if _, busy := fileQuota.inflight[p]; busy {
			return nil
		}
		if fi, ierr := d.Info(); ierr == nil && fi.Mode().IsRegular() {
			total += fi.Size()
		}
		return nil
	})
	for _, n := range fileQuota.inflight {
		total += n
	}
	return total
}

// filesUsed is the space the downloads dir holds, for /status.
func filesUsed() int64 {
	dir, err := downloadsDir()
	if err != nil {
		return 0
	}
	fileQuota.Lock()
	defer fileQuota.Unlock()
	return filesUsage(dir)
}

// fileQuotaReserve reserves size bytes for path under dir. False when the
// file would take the dir past the total cap.
func fileQuotaReserve(dir, path string, size int64) bool {
	fileQuota.Lock()
	defer fileQuota.Unlock()
	if limit := filesTotalLimit(); limit > 0 && filesUsage(dir)+size > limit {
		return false
	}
	fileQuota.inflight[path] = size
	return true
}

// fileQuotaReserved reports whether a transfer is writing to path.
func fileQuotaReserved(path string) bool {
	fileQuota.Lock()
	defer fileQuota.Unlock()
	_, ok := fileQuota.inflight[path]
	return ok
}

func fileQuotaRelease(path string) {
	fileQuota.Lock()
	delete(fileQuota.inflight, path)
	fileQuota.Unlock()
}

// namedFile is a download in progress, carrying its save path so onDone can
// report it. It gives its reservation back when it closes, and removes
// itself when the transfer fails.
type namedFile struct {
	*os.File
	path    string
	release sync.Once
}

func (f *namedFile) Close() error {
	err := f.File.Close()
	f.release.Do(func() { fileQuotaRelease(f.path) })
	return err
}

func (f *namedFile) Abort() error {
	err := f.Close()
	if rerr := os.Remove(f.path); rerr != nil && err == nil {
		err = rerr
	}
	return err
}

// fileRefuse refuses an inbound file, shows the refusal in its thread and
// returns the decline for the sender. request files it under Requests.
func fileRefuse(from cipher.PubKey, offer xfer.Offer, status string, request bool) io.WriteCloser {
	limit := int64(0)
	reason := xfer.StorageFullReason
	text := fmt.Sprintf("📎 %s (%s) — refused: received files are at the %s cap", offer.Name, humanSize(offer.Size), megabytesText(filesTotalLimit()))
	if status == fileStatusRefusedSize {
		limit = fileSizeLimit()
		reason = xfer.TooLargeReason(limit)
		text = fmt.Sprintf("📎 %s (%s) — refused: larger than %s", offer.Name, humanSize(offer.Size), megabytesText(limit))
	}
	appLog("skychat: refusing file %q (%s) from %s: %s", offer.Name, humanSize(offer.Size), from, reason)
	fileRefusalShow(from, offer, status, limit, text, request)
	return xfer.Refuse(reason)
}

// fileRefusalShow records a refused inbound file. One we asked for patches
// the message already showing it; any other is a new message.
func fileRefusalShow(from cipher.PubKey, offer xfer.Offer, status string, limit int64, text string, request bool) {
	peer := from.Hex()
	if isRequestedFile(offer.ID, from) {
		clearRequestedFile(offer.ID)
		if offer.Group == "" {
			if m := storedFile(from, offer.ID); m != nil {
				got := *m
				got.FileStatus, got.FileLimit = status, limit
				if _, err := historyStore.DeleteByID(peer, offer.ID); err == nil {
					persistMessage(got)
				}
			}
		}
		if hub != nil {
			if body, err := json.Marshal(map[string]any{
				"channel": "file-refused", "file_id": offer.ID, "file_status": status, "file_limit": limit,
			}); err == nil {
				hub.broadcast(string(body))
			}
		}
		return
	}
	ev := chatEvent{
		ID: offer.ID, TS: time.Now().UTC(), Channel: channelDM, Dir: "in", From: peer, Text: text,
		FileID: offer.ID, FileName: offer.Name, FileSize: offer.Size, FileStatus: status, FileLimit: limit, Request: request,
	}
	if offer.Group != "" {
		ev.Channel, ev.GroupID = channelGroup, offer.Group
	}
	if hub != nil {
		hub.publishEvent(ev)
	}
	if offer.Group == "" {
		persistMessage(history.Message{
			Peer: peer, From: peer, Text: text, Timestamp: ev.TS, ID: offer.ID,
			FileID: offer.ID, FileName: offer.Name, FileSize: offer.Size, FileStatus: status, FileLimit: limit,
		})
	}
}
