// Package bridge pkg/skychat/bridge/telegram_api.go c3-app-chat
// relays messages between a skychat group and other chat networks.
package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// TelegramBaseURL is the Bot API endpoint.
const TelegramBaseURL = "https://api.telegram.org"

// TelegramAPI calls the Telegram Bot API over HTTPS.
// https://core.telegram.org/bots/api#making-requests
type TelegramAPI struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

// TelegramError is an error answer from the Bot API.
type TelegramError struct {
	Code        int
	Description string
	RetryAfter  time.Duration
}

func (e *TelegramError) Error() string {
	return fmt.Sprintf("telegram: %d %s", e.Code, e.Description)
}

// TelegramUser is the sender of a message.
type TelegramUser struct {
	ID        int64  `json:"id"`
	Bot       bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Username  string `json:"username"`
}

// TelegramChat is the chat a message was posted in.
type TelegramChat struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

// TelegramMessage holds the fields of a message the bridge relays.
type TelegramMessage struct {
	MessageID  int64         `json:"message_id"`
	From       *TelegramUser `json:"from"`
	SenderChat *TelegramChat `json:"sender_chat"`
	Chat       TelegramChat  `json:"chat"`
	Text       string        `json:"text"`
	Caption    string        `json:"caption"`
	// Entities mark spans of Text, such as a text_link whose target is not in
	// the text. CaptionEntities do the same for Caption.
	Entities        []TelegramEntity `json:"entities,omitempty"`
	CaptionEntities []TelegramEntity `json:"caption_entities,omitempty"`
	ReplyTo         *TelegramMessage `json:"reply_to_message"`

	Photo     json.RawMessage `json:"photo,omitempty"`
	Video     json.RawMessage `json:"video,omitempty"`
	VideoNote json.RawMessage `json:"video_note,omitempty"`
	Animation json.RawMessage `json:"animation,omitempty"`
	Voice     json.RawMessage `json:"voice,omitempty"`
	Audio     json.RawMessage `json:"audio,omitempty"`
	Document  json.RawMessage `json:"document,omitempty"`
	Location  json.RawMessage `json:"location,omitempty"`
	Contact   json.RawMessage `json:"contact,omitempty"`
	Poll      json.RawMessage `json:"poll,omitempty"`
	// TopicCreated marks the root of a forum topic, which every message in
	// the topic replies to.
	TopicCreated json.RawMessage  `json:"forum_topic_created,omitempty"`
	Sticker      *TelegramSticker `json:"sticker"`
}

// TelegramSticker is a sticker. An animated one is a Lottie file no skychat
// client draws, so it is relayed as text.
type TelegramSticker struct {
	Emoji    string `json:"emoji"`
	FileID   string `json:"file_id"`
	UniqueID string `json:"file_unique_id"`
	FileSize int64  `json:"file_size"`
	Animated bool   `json:"is_animated"`
	Video    bool   `json:"is_video"`
}

// TelegramUpdate is one entry of a getUpdates answer.
type TelegramUpdate struct {
	UpdateID int64            `json:"update_id"`
	Message  *TelegramMessage `json:"message"`
}

type telegramAnswer struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

// UpdatesFetch long polls getUpdates for new messages.
// https://core.telegram.org/bots/api#getupdates
func (a *TelegramAPI) UpdatesFetch(ctx context.Context, offset int64, timeout time.Duration) ([]TelegramUpdate, error) {
	params := map[string]any{
		"offset":          offset,
		"timeout":         int(timeout / time.Second),
		"allowed_updates": []string{"message"},
	}
	ctx, cancel := context.WithTimeout(ctx, timeout+15*time.Second)
	defer cancel()
	var updates []TelegramUpdate
	err := a.call(ctx, "getUpdates", params, &updates)
	return updates, err
}

// MessageSend posts plain text to a chat.
// https://core.telegram.org/bots/api#sendmessage
func (a *TelegramAPI) MessageSend(ctx context.Context, chatID int64, text string) error {
	params := map[string]any{
		"chat_id":                  chatID,
		"text":                     text,
		"disable_web_page_preview": true,
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return a.call(ctx, "sendMessage", params, nil)
}

// TelegramFile is a getFile answer. FilePath is empty for a file over the
// 20 MB download limit.
// https://core.telegram.org/bots/api#file
type TelegramFile struct {
	FileID   string `json:"file_id"`
	FileSize int64  `json:"file_size"`
	FilePath string `json:"file_path"`
}

// FileGet asks where a file can be downloaded from.
// https://core.telegram.org/bots/api#getfile
func (a *TelegramAPI) FileGet(ctx context.Context, fileID string) (TelegramFile, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var f TelegramFile
	err := a.call(ctx, "getFile", map[string]any{"file_id": fileID}, &f)
	return f, err
}

// FileDownload writes the file at filePath, from FileGet, to dst. It fails
// with ErrMediaTooLarge past limit bytes.
func (a *TelegramAPI) FileDownload(ctx context.Context, filePath string, limit int64, dst io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base()+"/file/bot"+a.Token+"/"+filePath, nil)
	if err != nil {
		return a.redact(err)
	}
	resp, err := a.client().Do(req)
	if err != nil {
		return a.redact(err)
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		return &TelegramError{Code: resp.StatusCode, Description: "file download: " + resp.Status}
	}
	n, err := io.Copy(dst, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return a.redact(err)
	}
	if n > limit {
		return ErrMediaTooLarge
	}
	return nil
}

// MediaSend uploads a file with a caption through a send method such as
// sendPhoto, whose file field is named field.
// https://core.telegram.org/bots/api#sending-files
func (a *TelegramAPI) MediaSend(ctx context.Context, chatID int64, method, field, name string, file io.Reader, caption string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		err := mw.WriteField("chat_id", strconv.FormatInt(chatID, 10))
		if err == nil && caption != "" {
			err = mw.WriteField("caption", caption)
		}
		var part io.Writer
		if err == nil {
			part, err = mw.CreateFormFile(field, name)
		}
		if err == nil {
			_, err = io.Copy(part, file)
		}
		if err == nil {
			err = mw.Close()
		}
		pw.CloseWithError(err) //nolint:errcheck,gosec
	}()
	err := a.post(ctx, method, mw.FormDataContentType(), pr, nil)
	pr.CloseWithError(io.ErrClosedPipe) //nolint:errcheck,gosec
	return err
}

func (a *TelegramAPI) base() string {
	if a.BaseURL == "" {
		return TelegramBaseURL
	}
	return a.BaseURL
}

func (a *TelegramAPI) client() *http.Client {
	if a.HTTP == nil {
		return http.DefaultClient
	}
	return a.HTTP
}

func (a *TelegramAPI) call(ctx context.Context, method string, params, result any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return a.post(ctx, method, "application/json", bytes.NewReader(body), result)
}

func (a *TelegramAPI) post(ctx context.Context, method, contentType string, body io.Reader, result any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base()+"/bot"+a.Token+"/"+method, body)
	if err != nil {
		return a.redact(err)
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := a.client().Do(req)
	if err != nil {
		return a.redact(err)
	}
	defer resp.Body.Close() //nolint:errcheck
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return a.redact(err)
	}
	var answer telegramAnswer
	if err := json.Unmarshal(raw, &answer); err != nil {
		return fmt.Errorf("telegram %s: http %d: %w", method, resp.StatusCode, err)
	}
	if !answer.OK {
		return &TelegramError{
			Code:        answer.ErrorCode,
			Description: answer.Description,
			RetryAfter:  time.Duration(answer.Parameters.RetryAfter) * time.Second,
		}
	}
	if result == nil {
		return nil
	}
	return json.Unmarshal(answer.Result, result)
}

// redact removes the token from an error, since net/http errors quote the
// request URL and the token is part of it.
func (a *TelegramAPI) redact(err error) error {
	if a.Token == "" || !strings.Contains(err.Error(), a.Token) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), a.Token, "<token>"))
}

// TelegramEntity is a span of a message's text. Offset and Length count
// UTF-16 code units (https://core.telegram.org/bots/api#messageentity).
type TelegramEntity struct {
	Type   string `json:"type"`
	Offset int    `json:"offset"`
	Length int    `json:"length"`
	URL    string `json:"url,omitempty"`
}

// TelegramTextLinks writes each text_link entity of text as [text](url),
// the form the skychat UIs show as a link with its target visible.
func TelegramTextLinks(text string, es []TelegramEntity) string {
	var links []TelegramEntity
	for _, e := range es {
		if e.Type == "text_link" && e.URL != "" && e.Length > 0 {
			links = append(links, e)
		}
	}
	if len(links) == 0 {
		return text
	}
	sort.Slice(links, func(i, j int) bool { return links[i].Offset < links[j].Offset })
	u := utf16.Encode([]rune(text))
	var b strings.Builder
	at := 0
	for _, e := range links {
		end := e.Offset + e.Length
		if e.Offset < at || end > len(u) || strings.ContainsAny(e.URL, "\n\r") {
			continue
		}
		label := strings.NewReplacer("[", "(", "]", ")", "\n", " ").Replace(string(utf16.Decode(u[e.Offset:end])))
		b.WriteString(string(utf16.Decode(u[at:e.Offset])))
		target := strings.NewReplacer(" ", "%20", "(", "%28", ")", "%29").Replace(e.URL)
		b.WriteString("[" + label + "](" + target + ")")
		at = end
	}
	b.WriteString(string(utf16.Decode(u[at:])))
	return b.String()
}
