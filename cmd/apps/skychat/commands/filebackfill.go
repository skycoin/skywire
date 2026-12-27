// Package commands cmd/apps/skychat/commands/filebackfill.go c4-app-chat
//
// File backfill: let a member who is missing a file's bytes ask the holder to
// re-send it. Files ride an out-of-band xfer stream at send time, so they are
// NOT replicated the way messages are (message history reaches a new
// group joiner via CXO feed replication; file bytes don't). This closes that
// gap with a small request/re-send protocol:
//
//  1. Requester POSTs /request-file {pk, file_id, file_name}. The app sends a
//     file-request control envelope to the peer (the file's original sender)
//     over the chat conn and records the id as expected.
//  2. Holder's handleConn recognizes the envelope, finds the file by id (the
//     sender's served copy is named <id><ext>, so it's directly lookup-able;
//     a received copy is checked too), and re-sends it over xfer preserving the
//     ORIGINAL id + name.
//  3. Requester's auto-accept admits the re-sent file because it asked for it,
//     even from a peer it hasn't otherwise established a chat with.
//
// The protocol is peer-to-peer by PK, so it serves DM file recovery directly
// and routes group-file backfill to the message's sender PK.
package commands

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/xfer"
)

// fileReqType is the control-envelope type for a re-send request.
const fileReqType = "file-request"

// fileReqMsg is the JSON control envelope carried in a chat frame. Shape mirrors
// the pair-control envelopes so handleConn's fast-reject (non-'{' first byte)
// skips plain-text messages cheaply.
type fileReqMsg struct {
	Type   string `json:"type"`
	FileID string `json:"file_id"`
	Name   string `json:"file_name,omitempty"`
}

// requestedFiles tracks file ids this visor has asked a peer to (re)send, keyed
// by file id → the peer we expect the response from. Lets the auto-accept
// policy admit a requested file even from an unestablished peer.
var (
	requestedFilesMu sync.Mutex
	requestedFiles   = map[string]fileRequest{}
)

// fileRequest is a file asked of a peer, and when.
type fileRequest struct {
	from cipher.PubKey
	at   time.Time
}

// fileRequestRepeat is how long a pull waits before it asks again, since a
// peer that does not hold the file says nothing.
const fileRequestRepeat = 5 * time.Minute

func markFileRequested(fileID string, from cipher.PubKey) {
	requestedFilesMu.Lock()
	requestedFiles[fileID] = fileRequest{from: from, at: time.Now()}
	requestedFilesMu.Unlock()
}

// isRequestedFile reports whether (fileID, from) matches an outstanding
// request — i.e. we asked `from` to send us this file.
func isRequestedFile(fileID string, from cipher.PubKey) bool {
	requestedFilesMu.Lock()
	defer requestedFilesMu.Unlock()
	want, ok := requestedFiles[fileID]
	return ok && want.from == from
}

// fileRequestRecent reports whether from was asked for the file lately.
func fileRequestRecent(fileID string, from cipher.PubKey) bool {
	requestedFilesMu.Lock()
	defer requestedFilesMu.Unlock()
	want, ok := requestedFiles[fileID]
	return ok && want.from == from && time.Since(want.at) < fileRequestRepeat
}

func clearRequestedFile(fileID string) {
	requestedFilesMu.Lock()
	delete(requestedFiles, fileID)
	requestedFilesMu.Unlock()
}

// fileResends holds the re-sends in flight, by file id and requester. Their end is
// not shown or stored, since the holder already shows the message they belong to.
var (
	fileResendsMu sync.Mutex
	fileResends   = map[string]struct{}{}
)

func fileResendKey(fileID string, to cipher.PubKey) string { return fileID + "|" + to.Hex() }

// fileResendBegin records a re-send of fileID to to. False when one is already
// in flight, which the caller skips: the requester gets the file once.
func fileResendBegin(fileID string, to cipher.PubKey) bool {
	fileResendsMu.Lock()
	defer fileResendsMu.Unlock()
	key := fileResendKey(fileID, to)
	if _, ok := fileResends[key]; ok {
		return false
	}
	fileResends[key] = struct{}{}
	return true
}

func fileResendEnd(fileID string, to cipher.PubKey) {
	fileResendsMu.Lock()
	delete(fileResends, fileResendKey(fileID, to))
	fileResendsMu.Unlock()
}

// fileResendActive reports whether a transfer of fileID to to is a re-send.
func fileResendActive(fileID string, to cipher.PubKey) bool {
	fileResendsMu.Lock()
	defer fileResendsMu.Unlock()
	_, ok := fileResends[fileResendKey(fileID, to)]
	return ok
}

// findFileByID locates a locally-held copy of a transfer by its id, checking
// both the sender-copy naming (<id><ext>) and the received-file naming
// (safeFileName(name, id)). Returns the path when a regular file is found.
func findFileByID(fileID, fileName string) (string, bool) {
	dir, err := downloadsDir()
	if err != nil {
		return "", false
	}
	candidates := []string{
		filepath.Join(dir, sentCopyName(xfer.Offer{ID: fileID, Name: fileName})),
		filepath.Join(dir, fileIDForPath(fileID)+strings.ToLower(filepath.Ext(fileName))),
		filepath.Join(dir, receivedCopyName(fileName, fileID)),
		filepath.Join(dir, safeFileName(fileName, fileID)),
	}
	return fileFirstHeld(candidates...)
}

func fileFirstHeld(paths ...string) (string, bool) {
	for _, p := range paths {
		if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() {
			return p, true
		}
	}
	return "", false
}

// fileIDForPath replaces every character of an id that has no place in one, so
// an id chosen by a peer cannot name a file outside the downloads directory.
func fileIDForPath(id string) string {
	if len(id) > 64 {
		id = id[:64]
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		}
		return '_'
	}, id)
}

// fileIDIssued reports whether id looks like one from newEventID.
func fileIDIssued(id string) bool {
	return len(id) == 16 && strings.Trim(id, "0123456789abcdef") == ""
}

// findFileSent locates the kept copy of a file this visor sent. A peer that asks
// must know its random id: files held by name belong to somebody else.
func findFileSent(fileID, fileName string) (string, bool) {
	if !fileIDIssued(fileID) {
		return "", false
	}
	dir, err := downloadsDir()
	if err != nil {
		return "", false
	}
	ext := filepath.Ext(fileName)
	return fileFirstHeld(filepath.Join(dir, fileID+ext), filepath.Join(dir, fileID+strings.ToLower(ext)))
}

// handleFileRequestFrame interprets a frame as a file-request control envelope.
// Returns true when the frame was a (well-formed) file-request and was consumed
// — so handleConn doesn't surface it as a chat message. When we hold the file,
// it is re-sent to the requester over xfer, preserving the original id + name.
func handleFileRequestFrame(ctx context.Context, requester cipher.PubKey, raw []byte) bool {
	trimmed := bytesTrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var env fileReqMsg
	if err := json.Unmarshal(trimmed, &env); err != nil || env.Type != fileReqType || env.FileID == "" {
		return false
	}
	path, ok := findFileSent(env.FileID, env.Name)
	if !ok {
		appLog("skychat: file-request %s from %s — not held locally", env.FileID, requester)
		return true // consumed; we simply don't have it
	}
	if !fileResendBegin(env.FileID, requester) {
		appLog("skychat: file-request %s from %s — already re-sending it", env.FileID, requester)
		return true
	}
	appLog("skychat: re-sending file %s (%q) to %s on request", env.FileID, env.Name, requester)
	go func() {
		defer fileResendEnd(env.FileID, requester)
		sctx, cancel := context.WithTimeout(ctx, sendTimeout)
		defer cancel()
		if _, err := sendFileID(sctx, requester, "", path, env.FileID, env.Name, false); err != nil {
			appLog("skychat: file-request re-send %s to %s failed: %v", env.FileID, requester, err)
		}
	}()
	return true
}

// requestFileHandler serves POST /request-file {pk, file_id, file_name}: send a
// file-request control envelope to a peer (the file's original sender) and mark
// the id as expected so the re-sent file is auto-accepted.
func requestFileHandler(ctx context.Context) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			PK       string `json:"pk"`
			FileID   string `json:"file_id"`
			FileName string `json:"file_name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(body.FileID) == "" {
			http.Error(w, "file_id required", http.StatusBadRequest)
			return
		}
		peer, err := parsePK(body.PK)
		if err != nil {
			http.Error(w, "invalid pk: "+err.Error(), http.StatusBadRequest)
			return
		}
		if appCl == nil {
			http.Error(w, "standalone mode: no visor transport for file requests", http.StatusServiceUnavailable)
			return
		}
		if chatCtrl == nil {
			http.Error(w, "skychat: dm controller not started", http.StatusServiceUnavailable)
			return
		}
		if err := requestFileFrom(ctx, peer, body.FileID, body.FileName); err != nil {
			http.Error(w, "send request: "+err.Error(), http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// requestFileFrom asks peer to re-send the file fileID. The id is marked as
// expected before the request goes out, so a fast answer is not taken for a
// new file.
func requestFileFrom(ctx context.Context, peer cipher.PubKey, fileID, name string) error {
	if chatCtrl == nil {
		return errors.New("skychat: dm controller not started")
	}
	payload, err := json.Marshal(fileReqMsg{Type: fileReqType, FileID: fileID, Name: name})
	if err != nil {
		return err
	}
	markFileRequested(fileID, peer)
	// Raw control frame: the peer consumes it in PreHandleFrame, so it is
	// never surfaced or persisted as a chat message.
	if err := chatCtrl.SendRaw(ctx, peer, payload); err != nil {
		clearRequestedFile(fileID)
		return err
	}
	return nil
}

// Group files are pulled on demand. A recorded clip, a picture or other media
// shown inline is pulled as it arrives, since it is useless as a bare reference.
const (
	clipPullMaxSize = 16 << 20
	clipPullMaxAge  = time.Hour
)

// clipPull requests a file; a variable so tests can watch it.
var clipPull = func(peer cipher.PubKey, fileID, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	if err := requestFileFrom(ctx, peer, fileID, name); err != nil {
		clearRequestedFile(fileID)
		appLog("skychat: pull of group clip %s from %s failed: %v", fileID, peer, err)
	}
}

// recordedClip reports whether name is a clip the composer recorded
// (voice-<stamp>, video-<stamp>, video-sq-<stamp>), the names every
// skychat client gives them.
func recordedClip(name string) bool {
	n := strings.ToLower(name)
	for _, p := range []string{"voice-", "video-sq-", "video-"} {
		if rest, ok := strings.CutPrefix(n, p); ok && rest != "" && rest[0] >= '0' && rest[0] <= '9' {
			return true
		}
	}
	return false
}

// mediaInline reports whether name is a picture, audio or video the chat
// shows in the message, such as the tg-photo-*.jpg the Telegram bridge posts.
func mediaInline(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".avif", ".heic":
		return true
	}
	return mediaContentType(name) != ""
}

// pullGroupClip fetches the bytes of a recorded clip or inline media posted
// to a group by someone else, when they are not held here and the post is
// recent.
func pullGroupClip(sender cipher.PubKey, ts time.Time, meta groupFileMeta) {
	if time.Since(ts) > clipPullMaxAge {
		return
	}
	pullGroupMedia(sender, meta)
}

// pullGroupMedia requests a clip or inline media from its sender when it is
// small, not held here and not already asked for. It reports whether it asked.
func pullGroupMedia(sender cipher.PubKey, meta groupFileMeta) bool {
	if !(recordedClip(meta.Name) || mediaInline(meta.Name)) || meta.Size > clipPullMaxSize || fileTooLarge(meta.Size) {
		return false
	}
	if appCl != nil && sender == appCl.Config().VisorPK {
		return false
	}
	if _, held := findFileByID(meta.ID, meta.Name); held || fileRequestRecent(meta.ID, sender) {
		return false
	}
	markFileRequested(meta.ID, sender)
	go clipPull(sender, meta.ID, meta.Name)
	return true
}

// historyPullMax caps the pulls one history page starts, so a page full of
// pictures does not flood their senders.
const historyPullMax = 20

// pullHistoryMedia requests the media of a history page the browser is about
// to show. Older posts miss the pull on arrival, for example after a fresh
// install synced the history, and would otherwise stay bare cards.
func pullHistoryMedia(rows []map[string]any) {
	pulled := 0
	for _, row := range rows {
		if pulled >= historyPullMax {
			return
		}
		if _, held := row["file_url"]; held {
			continue
		}
		id, _ := row["file_id"].(string)
		name, _ := row["file_name"].(string)
		size, _ := row["file_size"].(int64)
		hexPK, _ := row["sender_pk"].(string)
		if id == "" {
			continue
		}
		var sender cipher.PubKey
		if sender.Set(hexPK) != nil {
			continue
		}
		if pullGroupMedia(sender, groupFileMeta{ID: id, Name: name, Size: size}) {
			pulled++
		}
	}
}
