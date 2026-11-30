// Package commands cmd/apps/skychat/commands/filelimit_test.go c4-app-chat
package commands

import (
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/pflag"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/xfer"
)

// withFileLimits sets the file limits in MB for one test.
func withFileLimits(t *testing.T, sizeMB, totalMB int) {
	t.Helper()
	oldSize, oldTotal := fileSizeLimitMB, filesTotalLimitMB
	fileSizeLimitMB, filesTotalLimitMB = sizeMB, totalMB
	t.Cleanup(func() { fileSizeLimitMB, filesTotalLimitMB = oldSize, oldTotal })
}

func TestFileLimitFlags(t *testing.T) {
	withFileLimits(t, 0, 0)
	fs := pflag.NewFlagSet("skychat", pflag.ContinueOnError)
	fileLimitFlagsAdd(fs)
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if fileSizeLimit() != 100<<20 || filesTotalLimit() != 2048<<20 {
		t.Fatalf("defaults %d / %d, want 100 MB / 2048 MB", fileSizeLimit(), filesTotalLimit())
	}
	if err := fs.Parse([]string{"--max-file-size=5", "--max-files-total=0"}); err != nil {
		t.Fatal(err)
	}
	if fileSizeLimit() != 5<<20 || filesTotalLimit() != 0 {
		t.Fatalf("parsed %d / %d, want 5 MB / no cap", fileSizeLimit(), filesTotalLimit())
	}
	if !fileTooLarge(6<<20) || fileTooLarge(5<<20) {
		t.Fatal("the 5 MB limit is not applied")
	}
	if err := fs.Parse([]string{"--max-file-size=0"}); err != nil {
		t.Fatal(err)
	}
	if fileTooLarge(1 << 40) {
		t.Fatal("0 should mean no limit")
	}
	for _, name := range []string{"max-file-size", "max-files-total"} {
		if RootCmd.Flags().Lookup(name) == nil {
			t.Errorf("skychat has no --%s flag", name)
		}
	}
}

func TestAcceptInboundRefusesOverLimit(t *testing.T) {
	withXferEnv(t)
	withFileLimits(t, 1, 0)
	dir := withCleanDownloads(t)
	drain := collectEvents(t)
	from, _ := cipher.GenerateKeyPair()
	establishPeer(t, from)

	offer := xfer.Offer{ID: "lim-1", Name: "movie.mkv", Size: 2 << 20}
	w, ok := acceptInbound(from, offer)
	if ok {
		t.Fatal("a 2 MB file was accepted under a 1 MB limit")
	}
	if _, err := os.Stat(filepath.Join(dir, safeFileName(offer.Name, offer.ID))); !os.IsNotExist(err) {
		t.Fatalf("a refused file was created: %v", err)
	}
	if n, ok := xfer.TooLargeLimit(declineOf(t, w, offer)); !ok || n != 1<<20 {
		t.Fatalf("decline names limit %d, want 1 MB", n)
	}
	var ev *chatEvent
	for _, e := range drain() {
		if e.FileID == offer.ID {
			ev = &e
		}
	}
	if ev == nil || ev.FileStatus != fileStatusRefusedSize || ev.FileLimit != 1<<20 {
		t.Fatalf("refusal event %+v, want status %s with the limit", ev, fileStatusRefusedSize)
	}
	if !strings.Contains(ev.Text, "refused: larger than 1 MB") {
		t.Fatalf("refusal text %q", ev.Text)
	}
}

// A file from a peer this visor does not know yet is held, unless it is over
// the limit, when asking for it later would only be refused.
func TestAcceptInboundRefusesOverLimitInsteadOfHolding(t *testing.T) {
	withXferEnv(t)
	withFileLimits(t, 1, 0)
	withCleanDownloads(t)
	drain := collectEvents(t)
	stranger, _ := cipher.GenerateKeyPair()

	w, ok := acceptInbound(stranger, xfer.Offer{ID: "lim-held", Name: "big.zip", Size: 3 << 20})
	if ok || w == xfer.Held {
		t.Fatalf("an over-limit file was taken or held (%T)", w)
	}
	for _, e := range drain() {
		if e.FileID == "lim-held" && e.FileStatus == fileStatusHeld {
			t.Fatal("an over-limit file was shown as held")
		}
	}
}

// A group file pull (backfill) over the limit is refused, and the waiting
// bubble is told so rather than left waiting.
func TestGroupPullRespectsLimit(t *testing.T) {
	withXferEnv(t)
	withFileLimits(t, 1, 0)
	withCleanDownloads(t)
	sub, unsub := hub.subscribe()
	t.Cleanup(unsub)
	member, _ := cipher.GenerateKeyPair()

	markFileRequested("lim-grp", member)
	w, ok := acceptInbound(member, xfer.Offer{ID: "lim-grp", Name: "voice-20261130-1.oga", Size: 2 << 20, Group: "g-1"})
	if ok {
		t.Fatal("an over-limit group pull was accepted")
	}
	if _, ok := xfer.TooLargeLimit(declineOf(t, w, xfer.Offer{})); !ok {
		t.Fatal("the group pull was not refused as too large")
	}
	if isRequestedFile("lim-grp", member) {
		t.Fatal("the refused request is still outstanding")
	}
	got := waitForString(t, sub, 2*time.Second)
	if !strings.Contains(got, `"channel":"file-refused"`) || !strings.Contains(got, `"file_id":"lim-grp"`) {
		t.Fatalf("broadcast %s, want a file-refused patch", got)
	}

	// A recorded clip over the limit is not pulled at all.
	pulls := make(chan string, 1)
	old := clipPull
	clipPull = func(_ cipher.PubKey, id, _ string) { pulls <- id }
	t.Cleanup(func() { clipPull = old })
	pullGroupClip(member, time.Now(), groupFileMeta{ID: "lim-clip", Name: "voice-20261130-134400.oga", Size: 2 << 20})
	select {
	case id := <-pulls:
		t.Fatalf("pulled %s over the limit", id)
	case <-time.After(100 * time.Millisecond):
	}
	if isRequestedFile("lim-clip", member) {
		t.Fatal("an over-limit clip was marked requested")
	}
}

func TestFilesTotalCapRefusesWhenFull(t *testing.T) {
	withXferEnv(t)
	withFileLimits(t, 0, 1)
	dir := withCleanDownloads(t)
	drain := collectEvents(t)
	from, _ := cipher.GenerateKeyPair()
	establishPeer(t, from)

	// Fill the 1 MB cap to within 100 KB, counting what was already there.
	existing := filepath.Join(dir, "lim-existing.bin")
	fill := (1 << 20) - filesUsed() - 100<<10
	if fill < 0 {
		t.Skip("the downloads dir already holds more than the test cap")
	}
	if err := os.WriteFile(existing, make([]byte, fill), 0o600); err != nil {
		t.Fatal(err)
	}

	small, ok := acceptInbound(from, xfer.Offer{ID: "lim-small", Name: "a.txt", Size: 60 << 10})
	if !ok {
		t.Fatal("a file that fits the cap was refused")
	}
	// The first file is still arriving; its reservation leaves no room.
	w, ok := acceptInbound(from, xfer.Offer{ID: "lim-full", Name: "b.txt", Size: 60 << 10})
	if ok {
		t.Fatal("a file past the cap was accepted")
	}
	if reason := declineOf(t, w, xfer.Offer{}); reason != xfer.StorageFullReason {
		t.Fatalf("decline %q, want %q", reason, xfer.StorageFullReason)
	}
	var full bool
	for _, e := range drain() {
		full = full || (e.FileID == "lim-full" && e.FileStatus == fileStatusRefusedFull)
	}
	if !full {
		t.Fatal("no refused-full event for the file past the cap")
	}
	if _, err := os.Stat(existing); err != nil {
		t.Fatalf("an existing file was removed: %v", err)
	}

	// A failed transfer gives its room back and leaves nothing on disk.
	if a, ok := small.(xfer.Aborter); !ok {
		t.Fatalf("download %T cannot be aborted", small)
	} else if err := a.Abort(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("an aborted download stayed on disk: %v", err)
	}
	again, ok := acceptInbound(from, xfer.Offer{ID: "lim-again", Name: "c.txt", Size: 60 << 10})
	if !ok {
		t.Fatal("the room of an aborted download was not given back")
	}
	_ = again.Close() //nolint:errcheck
}

// The sender of a file the peer refuses as too large is told exactly that.
func TestSendFileTooLargeForRecipient(t *testing.T) {
	withXferEnv(t)
	withFileLimits(t, 100, 0)
	withCleanDownloads(t)
	drain := collectEvents(t)
	senderPK, _ := cipher.GenerateKeyPair()
	recvPK, _ := cipher.GenerateKeyPair()

	lis := newMemXferListener(senderPK)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	serveDone := make(chan struct{})
	defer func() {
		cancel()
		_ = lis.Close() //nolint:errcheck
		<-serveDone
	}()
	// The peer runs with a 1 KB limit of its own.
	recvMgr := xfer.NewManager(xfer.Config{
		LocalPK: recvPK, Port: 1,
		Accept: func(_ cipher.PubKey, o xfer.Offer) (io.WriteCloser, bool) {
			return xfer.Refuse(xfer.TooLargeReason(1 << 10)), false
		},
	})
	go func() {
		defer close(serveDone)
		recvMgr.Serve(ctx, lis)
	}()
	fileMgrMu.Lock()
	fileMgr = xfer.NewManager(xfer.Config{
		LocalPK: senderPK, Port: 1,
		Dial:   func(context.Context, cipher.PubKey, uint16) (net.Conn, error) { return lis.dialMem() },
		OnDone: onXferDone,
	})
	fileMgrMu.Unlock()

	src := writeTempFile(t, "big.txt", strings.Repeat("x", 4<<10))
	_, err := sendFileID(ctx, recvPK, "", src, "lim-send", "big.txt", false)
	if !errors.Is(err, xfer.ErrTooLarge) {
		t.Fatalf("send error %v, want ErrTooLarge", err)
	}
	if err.Error() != "too large for the recipient (limit 1.0 KB)" {
		t.Fatalf("send error text %q", err)
	}
	rec := httptest.NewRecorder()
	if !fileSendErrorWrite(rec, err) || rec.Code != http.StatusRequestEntityTooLarge || rec.Header().Get("X-Skychat-File-Limit") != "1024" {
		t.Fatalf("HTTP answer %d limit %q", rec.Code, rec.Header().Get("X-Skychat-File-Limit"))
	}
	var ev *chatEvent
	for _, e := range drain() {
		if e.FileID == "lim-send" && e.Dir == "out" {
			ev = &e
		}
	}
	if ev == nil || ev.FileStatus != fileStatusRefusedSize || ev.FileLimit != 1<<10 || !strings.Contains(ev.Text, "too large for the recipient") {
		t.Fatalf("sender event %+v, want a too-large refusal", ev)
	}
}

// A file above this node's own limit is refused before it is offered.
func TestSendFileOverOwnLimit(t *testing.T) {
	withXferEnv(t)
	withFileLimits(t, 1, 0)
	fileMgrMu.Lock()
	fileMgr = xfer.NewManager(xfer.Config{
		Port: 1,
		Dial: func(context.Context, cipher.PubKey, uint16) (net.Conn, error) {
			t.Error("an over-limit file was offered to the peer")
			return nil, errors.New("no dial")
		},
	})
	fileMgrMu.Unlock()
	peer, _ := cipher.GenerateKeyPair()
	src := writeTempFile(t, "big.bin", strings.Repeat("x", 2<<20))
	_, err := sendFileID(context.Background(), peer, "", src, "lim-own", "big.bin", false)
	if !errors.Is(err, errFileTooLargeToSend) || !strings.Contains(err.Error(), "--max-file-size") {
		t.Fatalf("send error %v, want a clear local refusal", err)
	}
	if code, limit := fileSendErrorStatus(err); code != http.StatusRequestEntityTooLarge || limit != 1<<20 {
		t.Fatalf("HTTP status %d limit %d", code, limit)
	}
}

// An upload over this node's limit is answered 413 before any send, while a
// note of the same size is still kept.
func TestSendFileHandlerRefusesOverLimitUpload(t *testing.T) {
	withXferEnv(t)
	withFileLimits(t, 1, 0)
	withCleanDownloads(t)
	peer, _ := cipher.GenerateKeyPair()
	post := func(field, value string) *httptest.ResponseRecorder {
		var body strings.Builder
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField(field, value)               //nolint:errcheck
		fw, _ := mw.CreateFormFile("file", "big.bin") //nolint:errcheck
		_, _ = fw.Write(make([]byte, 2<<20))          //nolint:errcheck
		_ = mw.Close()                                //nolint:errcheck
		req := httptest.NewRequest(http.MethodPost, "/send-file", strings.NewReader(body.String()))
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		sendFileHandler(context.Background())(rec, req)
		return rec
	}
	if rec := post("pk", peer.Hex()); rec.Code != http.StatusRequestEntityTooLarge || rec.Header().Get("X-Skychat-File-Limit") != "1048576" {
		t.Fatalf("send answered %d %q, want 413 naming 1 MB", rec.Code, rec.Body.String())
	}
	if rec := post("local", "1"); rec.Code != http.StatusOK {
		t.Fatalf("keeping a note answered %d %q", rec.Code, rec.Body.String())
	}
}

// declineOf runs w through a real xfer exchange and returns the reason the
// sender received.
func declineOf(t *testing.T, w any, offer xfer.Offer) string {
	t.Helper()
	dst, _ := w.(io.WriteCloser) //nolint:errcheck
	a, b := net.Pipe()
	defer func() { _ = a.Close() }() //nolint:errcheck
	defer func() { _ = b.Close() }() //nolint:errcheck
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() {
		_, _ = xfer.Receive(ctx, cipher.PubKey{}, b, func(cipher.PubKey, xfer.Offer) (io.WriteCloser, bool) { return dst, false }) //nolint:errcheck
	}()
	if offer.ID == "" {
		offer = xfer.Offer{ID: "probe", Name: "probe", Size: 1}
	}
	rc, err := xfer.Send(ctx, a, offer, strings.NewReader("x"))
	if err != nil {
		t.Fatalf("probe send: %v", err)
	}
	return rc.Err
}
