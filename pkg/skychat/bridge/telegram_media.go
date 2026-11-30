// Package bridge pkg/skychat/bridge/telegram_media.go c3-app-chat
package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Media size limits. Bots download up to 20 MB, upload up to 50 MB, and
// sendPhoto takes up to 10 MB.
// https://core.telegram.org/bots/api#getfile
// https://core.telegram.org/bots/api#sending-files
const (
	TelegramDownloadMax = 20 << 20
	TelegramUploadMax   = 50 << 20
	telegramPhotoMax    = 10 << 20
	telegramCaptionMax  = 1024
)

// mediaAttemptsMax is how often a failing attachment is retried before it
// is relayed as text.
const mediaAttemptsMax = 5

// Notes added to the text line of an attachment that was not bridged.
const (
	mediaNoteTooLarge = " (file too large to bridge)"
	mediaNoteFailed   = " (file could not be bridged)"
)

// ErrMediaTooLarge is a file past the size limit of its direction.
var ErrMediaTooLarge = errors.New("file too large to bridge")

// ErrFileUnavailable is an attachment whose bytes cannot be had, such as
// one sealed for a group key this visor does not hold.
var ErrFileUnavailable = errors.New("attachment unavailable")

// GroupFile is an attachment posted to a skychat group, the
// {"skychat_file":...} envelope of cmd/apps/skychat/commands/group.go.
type GroupFile struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	SenderPK string `json:"-"`
}

// GroupFileParse reads an attachment envelope from a group message body.
func GroupFileParse(body string) (GroupFile, bool) {
	t := strings.TrimSpace(body)
	if t == "" || t[0] != '{' || !strings.Contains(t, "skychat_file") {
		return GroupFile{}, false
	}
	var env struct {
		File *GroupFile `json:"skychat_file"`
	}
	if err := json.Unmarshal([]byte(t), &env); err != nil || env.File == nil || env.File.ID == "" {
		return GroupFile{}, false
	}
	return *env.File, true
}

// telegramFileRef holds the fields every Bot API file object shares.
type telegramFileRef struct {
	FileID   string `json:"file_id"`
	UniqueID string `json:"file_unique_id"`
	FileSize int64  `json:"file_size"`
	FileName string `json:"file_name"`
	MimeType string `json:"mime_type"`
}

// telegramMediaFile picks the file a media message carries and the name it
// is posted to the group under. Of a photo's sizes it takes the largest up
// to limit, or the smallest when none fits. It returns false for messages
// with no file a skychat client can show.
func telegramMediaFile(m *TelegramMessage, limit int64) (*QueuedMedia, bool) {
	var ref telegramFileRef
	kind, ext := "", ""
	decode := func(raw json.RawMessage) bool { return json.Unmarshal(raw, &ref) == nil && ref.FileID != "" }
	switch {
	case len(m.Photo) > 0:
		var sizes []telegramFileRef
		if json.Unmarshal(m.Photo, &sizes) != nil || len(sizes) == 0 {
			return nil, false
		}
		// Telegram lists the sizes smallest first.
		ref = sizes[0]
		for _, s := range sizes[1:] {
			if s.FileSize <= limit {
				ref = s
			}
		}
		ref.FileName = ""
		kind, ext = "photo", ".jpg"
	case len(m.Video) > 0 && decode(m.Video):
		kind, ext = "video", ".mp4"
	case len(m.VideoNote) > 0 && decode(m.VideoNote):
		kind, ext = "video", ".mp4"
		ref.FileName = ""
	case len(m.Animation) > 0 && decode(m.Animation):
		kind, ext = "gif", ".mp4"
	case len(m.Voice) > 0 && decode(m.Voice):
		kind, ext = "voice", ".ogg"
		ref.FileName = ""
	case len(m.Audio) > 0 && decode(m.Audio):
		kind, ext = "audio", ".mp3"
	case len(m.Document) > 0 && decode(m.Document):
		kind = "file"
	case m.Sticker != nil && !m.Sticker.Animated && m.Sticker.FileID != "":
		ref = telegramFileRef{FileID: m.Sticker.FileID, UniqueID: m.Sticker.UniqueID, FileSize: m.Sticker.FileSize}
		kind, ext = "sticker", ".webp"
		if m.Sticker.Video {
			ext = ".webm"
		}
	default:
		return nil, false
	}
	if ref.FileID == "" {
		return nil, false
	}
	name := MediaFileName(ref.FileName)
	if name == "" {
		id := ref.UniqueID
		if id == "" {
			id = strconv.FormatInt(m.MessageID, 10)
		}
		if e := mimeExtension(ref.MimeType); e != "" {
			ext = e
		}
		name = "tg-" + kind + "-" + MediaFileName(id) + ext
	}
	return &QueuedMedia{ID: ref.FileID, Name: name, Size: ref.FileSize}, true
}

// MediaFileName is name without any directory part, or "" when nothing
// safe is left of it, as safeFileName in cmd/apps/skychat/commands/filexfer.go
// keeps it. It splits on both separators on every OS.
func MediaFileName(name string) string {
	name = strings.ReplaceAll(name, `\`, "/")
	name = strings.TrimLeft(name[strings.LastIndexByte(name, '/')+1:], ".")
	if name == "" || strings.Contains(name, "..") {
		return ""
	}
	return name
}

func mimeExtension(mime string) string {
	switch mime {
	case "audio/mpeg":
		return ".mp3"
	case "audio/ogg":
		return ".ogg"
	case "audio/mp4", "audio/x-m4a":
		return ".m4a"
	case "video/mp4":
		return ".mp4"
	case "video/webm":
		return ".webm"
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "application/pdf":
		return ".pdf"
	}
	return ""
}

// telegramUploadMethod is the send method and file field for a skychat
// attachment, by its extension and size.
func telegramUploadMethod(name string, size int64) (string, string) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".webp":
		if size <= telegramPhotoMax {
			return "sendPhoto", "photo"
		}
	case ".ogg", ".oga", ".opus":
		return "sendVoice", "voice"
	case ".mp3", ".m4a":
		return "sendAudio", "audio"
	case ".mp4", ".m4v":
		return "sendVideo", "video"
	}
	return "sendDocument", "document"
}

// mediaFallbackNote is the note an attachment that failed with err is
// relayed as text with, or "" when the failure may pass and it is retried.
func mediaFallbackNote(err error, attempts int) string {
	var te *TelegramError
	switch {
	case errors.Is(err, ErrMediaTooLarge):
		return mediaNoteTooLarge
	case errors.As(err, &te) && (te.Code == 413 || te.Code == 400 && strings.Contains(strings.ToLower(te.Description), "too big")):
		return mediaNoteTooLarge
	case errors.Is(err, ErrFileUnavailable), errors.As(err, &te) && te.Code == 400:
		return mediaNoteFailed
	case attempts >= mediaAttemptsMax:
		return mediaNoteFailed
	}
	return ""
}

// mediaTempFile is a new file in the bridge's temporary directory, removed
// by the returned function.
func (b *Telegram) mediaTempFile() (*os.File, func(), error) {
	fh, err := os.CreateTemp(b.tempDir, "media-*")
	if err != nil {
		return nil, nil, err
	}
	return fh, func() {
		_ = fh.Close()           //nolint:errcheck,gosec
		_ = os.Remove(fh.Name()) //nolint:errcheck,gosec
	}, nil
}

// skychatMediaPost downloads a Telegram file and posts it to the group as
// an attachment.
func (b *Telegram) skychatMediaPost(ctx context.Context, m QueuedMedia) error {
	limit := b.conf.MediaMaxToSkychat
	if m.Size > limit {
		return ErrMediaTooLarge
	}
	f, err := b.conf.API.FileGet(ctx, m.ID)
	if err != nil {
		return err
	}
	if f.FileSize > limit || f.FilePath == "" {
		return ErrMediaTooLarge
	}
	fh, remove, err := b.mediaTempFile()
	if err != nil {
		return err
	}
	defer remove()
	if err := b.conf.API.FileDownload(ctx, f.FilePath, limit, fh); err != nil {
		return err
	}
	if err := fh.Close(); err != nil {
		return err
	}
	// The visor may echo the post before FilePost returns its id, so the
	// echo is known by name until then.
	b.mu.Lock()
	b.postingNames = append(b.postingNames, m.Name)
	b.mu.Unlock()
	id, err := b.conf.Group.FilePost(ctx, fh.Name(), m.Name)
	b.mu.Lock()
	defer b.mu.Unlock()
	if i := slices.Index(b.postingNames, m.Name); i >= 0 {
		b.postingNames = slices.Delete(b.postingNames, i, i+1)
	}
	if err != nil {
		return err
	}
	b.state.SkychatFilesSent = append(b.state.SkychatFilesSent, id)
	if len(b.state.SkychatFilesSent) > sentEchoLimit {
		b.state.SkychatFilesSent = append([]string(nil), b.state.SkychatFilesSent[len(b.state.SkychatFilesSent)-sentEchoLimit:]...)
	}
	return nil
}

// telegramMediaSend fetches a group attachment and uploads it to Telegram
// with caption.
func (b *Telegram) telegramMediaSend(ctx context.Context, senderPK string, m QueuedMedia, caption string) error {
	limit := b.conf.MediaMaxToTelegram
	if m.Size > limit {
		return ErrMediaTooLarge
	}
	fh, remove, err := b.mediaTempFile()
	if err != nil {
		return err
	}
	defer remove()
	fetchCtx, cancel := context.WithTimeout(ctx, b.conf.MediaFetchTimeout)
	defer cancel()
	if err := b.conf.Group.FileFetch(fetchCtx, GroupFile{ID: m.ID, Name: m.Name, Size: m.Size, SenderPK: senderPK}, limit, fh); err != nil {
		if ctx.Err() == nil && fetchCtx.Err() != nil {
			// The sender is likely offline. Waiting again would hold up every line behind it.
			return fmt.Errorf("%w: %v", ErrFileUnavailable, err)
		}
		return err
	}
	size, err := fh.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if size > limit {
		return ErrMediaTooLarge
	}
	caption = truncateRunes(caption, telegramCaptionMax)
	method, field := telegramUploadMethod(m.Name, size)
	for {
		if _, err := fh.Seek(0, io.SeekStart); err != nil {
			return err
		}
		err = b.conf.API.MediaSend(ctx, b.conf.ChatID, method, field, m.Name, fh, caption)
		var te *TelegramError
		if err != nil && method != "sendDocument" && errors.As(err, &te) && te.Code == 400 {
			// The file is not what its extension says. Any file goes as a document.
			b.log.Warnf("telegram %s refused %s, sending it as a document: %v", method, m.Name, err)
			method, field = "sendDocument", "document"
			continue
		}
		return err
	}
}
