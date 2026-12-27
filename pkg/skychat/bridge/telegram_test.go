// Package bridge pkg/skychat/bridge/telegram_test.go c3-app-chat
package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testToken  = "123456:SECRET-token"
	testChatID = int64(-1001)
	testSelfPK = "0281a102c82820e811368c8d028cf11b1a985043b726b1bcdb8fce89b27384b2cb"
	testPeerPK = "03aaaaaaaa00000000000000000000000000000000000000000000000000bbbb"
)

// fakeTelegram serves getUpdates and sendMessage for one bot.
type fakeTelegram struct {
	mu       sync.Mutex
	updates  []TelegramUpdate
	sent     []string
	offsets  []int64
	limitHit int               // answer 429 to this many sendMessage calls
	files    map[string]string // file_id to bytes, for getFile and /file/
	bigFiles map[string]bool   // file_ids getFile calls too big
	uploads  []fakeUpload
	srv      *httptest.Server
}

// fakeUpload is one file sent with sendPhoto, sendDocument and the like.
type fakeUpload struct {
	method, name, caption, body string
}

func newFakeTelegram(t *testing.T) *fakeTelegram {
	f := &fakeTelegram{files: map[string]string{}, bigFiles: map[string]bool{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, ok := strings.CutPrefix(r.URL.Path, "/file/bot"+testToken+"/files/"); ok {
			f.mu.Lock()
			body, held := f.files[id]
			f.mu.Unlock()
			if !held {
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, body) //nolint:errcheck
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/bot"+testToken+"/") {
			http.Error(w, `{"ok":false,"error_code":401,"description":"Unauthorized"}`, http.StatusUnauthorized)
			return
		}
		method := strings.TrimPrefix(r.URL.Path, "/bot"+testToken+"/")
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
			f.upload(w, r, method)
			return
		}
		var params map[string]any
		_ = json.NewDecoder(r.Body).Decode(&params) //nolint:errcheck
		switch method {
		case "getFile":
			id := params["file_id"].(string)
			f.mu.Lock()
			body, held := f.files[id]
			big := f.bigFiles[id]
			f.mu.Unlock()
			switch {
			case big:
				writeJSON(w, map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: file is too big"})
			case !held:
				writeJSON(w, map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: invalid file_id"})
			default:
				writeJSON(w, map[string]any{"ok": true, "result": TelegramFile{FileID: id, FileSize: int64(len(body)), FilePath: "files/" + id}})
			}
		case "getUpdates":
			offset := int64(params["offset"].(float64))
			f.mu.Lock()
			f.offsets = append(f.offsets, offset)
			var out []TelegramUpdate
			for _, u := range f.updates {
				if u.UpdateID >= offset {
					out = append(out, u)
				}
			}
			f.mu.Unlock()
			if len(out) == 0 {
				time.Sleep(20 * time.Millisecond)
			}
			writeJSON(w, map[string]any{"ok": true, "result": out})
		case "sendMessage":
			if int64(params["chat_id"].(float64)) != testChatID {
				writeJSON(w, map[string]any{"ok": false, "error_code": 400, "description": "chat not found"})
				return
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.limitHit > 0 {
				f.limitHit--
				writeJSON(w, map[string]any{"ok": false, "error_code": 429, "description": "Too Many Requests", "parameters": map[string]any{"retry_after": 1}})
				return
			}
			f.sent = append(f.sent, params["text"].(string))
			writeJSON(w, map[string]any{"ok": true, "result": map[string]any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeTelegram) upload(w http.ResponseWriter, r *http.Request, method string) {
	field := strings.ToLower(strings.TrimPrefix(method, "send"))
	if err := r.ParseMultipartForm(1 << 20); err != nil { //nolint:gosec // test server
		writeJSON(w, map[string]any{"ok": false, "error_code": 400, "description": err.Error()})
		return
	}
	if r.FormValue("chat_id") != strconv.FormatInt(testChatID, 10) {
		writeJSON(w, map[string]any{"ok": false, "error_code": 400, "description": "chat not found"})
		return
	}
	file, hdr, err := r.FormFile(field)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error_code": 400, "description": "no " + field})
		return
	}
	body, _ := io.ReadAll(file) //nolint:errcheck
	f.mu.Lock()
	f.uploads = append(f.uploads, fakeUpload{method: method, name: hdr.Filename, caption: r.FormValue("caption"), body: string(body)})
	f.mu.Unlock()
	writeJSON(w, map[string]any{"ok": true, "result": map[string]any{}})
}

func (f *fakeTelegram) uploaded() []fakeUpload {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeUpload(nil), f.uploads...)
}

func (f *fakeTelegram) fileAdd(id, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[id] = body
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v) //nolint:errcheck
}

func (f *fakeTelegram) push(u TelegramUpdate) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, u)
}

func (f *fakeTelegram) sentLines() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var lines []string
	for _, s := range f.sent {
		lines = append(lines, strings.Split(s, "\n")...)
	}
	return lines
}

func (f *fakeTelegram) sendCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

// fakeGroup is a skychat group that, like the visor, shows the bridge its
// own posts on the stream.
type fakeGroup struct {
	mu      sync.Mutex
	history []GroupMessage
	sent    []string
	subs    []chan GroupMessage
	clock   int64

	files    map[string]GroupFile // attachments by id
	bytes    map[string]string
	posted   []GroupFile // attachments the bridge posted
	postFail bool
}

// filePost is a member posting an attachment.
func (g *fakeGroup) filePost(pk, name, body string) {
	g.mu.Lock()
	if g.files == nil {
		g.files, g.bytes = map[string]GroupFile{}, map[string]string{}
	}
	f := GroupFile{ID: fmt.Sprintf("f%d", len(g.files)+1), Name: name, Size: int64(len(body))}
	g.files[f.ID], g.bytes[f.ID] = f, body
	g.mu.Unlock()
	env, _ := json.Marshal(map[string]GroupFile{"skychat_file": f}) //nolint:errcheck
	g.post(pk, string(env))
}

func (g *fakeGroup) FilePost(_ context.Context, path, name string) (string, error) {
	body, err := os.ReadFile(path) //nolint:gosec
	if err != nil {
		return "", err
	}
	g.mu.Lock()
	fail := g.postFail
	g.mu.Unlock()
	if fail {
		return "", errors.New("skychat app unreachable")
	}
	g.filePost(testSelfPK, name, string(body))
	g.mu.Lock()
	defer g.mu.Unlock()
	f := g.files[fmt.Sprintf("f%d", len(g.files))]
	g.posted = append(g.posted, f)
	return f.ID, nil
}

func (g *fakeGroup) FileFetch(ctx context.Context, f GroupFile, limit int64, dst io.Writer) error {
	if strings.HasPrefix(f.ID, "offline") {
		<-ctx.Done()
		return ctx.Err()
	}
	g.mu.Lock()
	body, ok := g.bytes[f.ID]
	g.mu.Unlock()
	if !ok {
		return ErrFileUnavailable
	}
	if int64(len(body)) > limit {
		return ErrMediaTooLarge
	}
	_, err := io.WriteString(dst, body)
	return err
}

// postedFiles is each attachment the bridge posted, as "name=bytes".
func (g *fakeGroup) postedFiles() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []string
	for _, f := range g.posted {
		out = append(out, f.Name+"="+g.bytes[f.ID])
	}
	return out
}

func (g *fakeGroup) post(pk, body string) {
	g.mu.Lock()
	g.clock++
	m := GroupMessage{TimestampNs: g.clock, SenderPK: pk, Body: body}
	g.history = append(g.history, m)
	subs := append([]chan GroupMessage(nil), g.subs...)
	g.mu.Unlock()
	for _, ch := range subs {
		ch <- m
	}
}

func (g *fakeGroup) Send(_ context.Context, text string) error {
	g.mu.Lock()
	g.sent = append(g.sent, text)
	g.mu.Unlock()
	g.post(testSelfPK, text)
	return nil
}

func (g *fakeGroup) Stream(ctx context.Context, sinceNs int64, deliver func(GroupMessage)) error {
	ch := make(chan GroupMessage, 64)
	g.mu.Lock()
	var backlog []GroupMessage
	if sinceNs > 0 {
		for _, m := range g.history {
			if m.TimestampNs > sinceNs {
				backlog = append(backlog, m)
			}
		}
	}
	g.subs = append(g.subs, ch)
	g.mu.Unlock()
	for _, m := range backlog {
		deliver(m)
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case m := <-ch:
			deliver(m)
		}
	}
}

func (g *fakeGroup) SelfPK(context.Context) (string, error) { return testSelfPK, nil }

func (g *fakeGroup) ProfileName(_ context.Context, pk string) (string, error) {
	if pk == testPeerPK {
		return "Alice", nil
	}
	return "", nil
}

func (g *fakeGroup) sentTexts() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.sent...)
}

func (g *fakeGroup) subscribed() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.subs)
}

func testBridge(t *testing.T, tg *fakeTelegram, g *fakeGroup, statePath string, interval time.Duration, opts ...func(*TelegramConfig)) (*Telegram, context.CancelFunc, *sync.WaitGroup) {
	t.Helper()
	conf := TelegramConfig{
		API:              &TelegramAPI{BaseURL: tg.srv.URL, Token: testToken},
		ChatID:           testChatID,
		Group:            g,
		StatePath:        statePath,
		TelegramInterval: interval,
		SkychatInterval:  10 * time.Millisecond,
		PollTimeout:      time.Millisecond,
	}
	for _, o := range opts {
		o(&conf)
	}
	b, err := TelegramNew(conf)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		b.Run(ctx)
	}()
	waitFor(t, "stream subscribed", func() bool { return g.subscribed() > 0 })
	return b, cancel, &wg
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func tgText(id int64, from TelegramUser, text string) TelegramUpdate {
	return TelegramUpdate{UpdateID: id, Message: &TelegramMessage{
		MessageID: id, From: &from, Chat: TelegramChat{ID: testChatID}, Text: text,
	}}
}

func TestTelegramRelaysBothWays(t *testing.T) {
	tg := newFakeTelegram(t)
	g := &fakeGroup{}
	_, cancel, wg := testBridge(t, tg, g, filepath.Join(t.TempDir(), "state.json"), 10*time.Millisecond)
	defer func() { cancel(); wg.Wait() }()

	ann := TelegramUser{ID: 1, FirstName: "Ann", LastName: "Lee"}
	tg.push(tgText(10, ann, "/start"))
	tg.push(tgText(11, ann, "hello group"))
	photo := TelegramUpdate{UpdateID: 12, Message: &TelegramMessage{
		From: &TelegramUser{ID: 2, Username: "bob"}, Chat: TelegramChat{ID: testChatID},
		Photo: json.RawMessage(`[{"file_id":"x"}]`), Caption: "look",
	}}
	tg.push(photo)
	other := tgText(13, ann, "wrong chat")
	other.Message.Chat.ID = 42
	tg.push(other)

	waitFor(t, "telegram lines in the group", func() bool {
		return strings.Contains(strings.Join(g.sentTexts(), "\n"), "[photo]")
	})
	got := strings.Join(g.sentTexts(), "\n")
	for _, want := range []string{"[TG] Ann Lee: hello group", "[TG] @bob: [photo] look"} {
		if !strings.Contains(got, want) {
			t.Errorf("group got %q, missing %q", got, want)
		}
	}
	for _, bad := range []string{"/start", "wrong chat"} {
		if strings.Contains(got, bad) {
			t.Errorf("group got %q, should not contain %q", got, bad)
		}
	}

	g.post(testPeerPK, "[TG] claude bot: mirrored from telegram")
	g.post(testPeerPK, "hi from skychat")
	g.post(testSelfPK, "[claude bot] the host posting itself")
	waitFor(t, "group lines in telegram", func() bool { return len(tg.sentLines()) >= 2 })
	time.Sleep(100 * time.Millisecond)
	lines := tg.sentLines()
	want := []string{
		"[skychat] Alice: hi from skychat",
		"[skychat] " + PKShort(testSelfPK) + ": [claude bot] the host posting itself",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("telegram got %q, want %q (an echoed [TG] line would be a loop)", lines, want)
	}
}

func TestTelegramRateLimitQueues(t *testing.T) {
	tg := newFakeTelegram(t)
	tg.limitHit = 1
	g := &fakeGroup{}
	b, cancel, wg := testBridge(t, tg, g, filepath.Join(t.TempDir(), "state.json"), 300*time.Millisecond)
	defer func() { cancel(); wg.Wait() }()

	for i := 0; i < 6; i++ {
		g.post(testPeerPK, "line "+string(rune('a'+i)))
	}
	waitFor(t, "all lines delivered", func() bool { return len(tg.sentLines()) == 6 })
	if n := tg.sendCount(); n >= 6 {
		t.Errorf("sent %d messages for 6 lines, want them joined", n)
	}
	for i, l := range tg.sentLines() {
		if want := "[skychat] Alice: line " + string(rune('a'+i)); l != want {
			t.Errorf("line %d = %q, want %q", i, l, want)
		}
	}
	// The bridge clears the queue after telegram has answered.
	waitFor(t, "queue empty after delivery", func() bool { return len(b.State().ToTelegram) == 0 })
}

func TestTelegramRestartResume(t *testing.T) {
	tg := newFakeTelegram(t)
	g := &fakeGroup{}
	statePath := filepath.Join(t.TempDir(), "state.json")
	ann := TelegramUser{ID: 1, FirstName: "Ann"}

	_, cancel, wg := testBridge(t, tg, g, statePath, 10*time.Millisecond)
	tg.push(tgText(1, ann, "first from tg"))
	g.post(testPeerPK, "first from skychat")
	waitFor(t, "first round", func() bool { return len(tg.sentLines()) == 1 && len(g.sentTexts()) == 1 })
	time.Sleep(50 * time.Millisecond)
	cancel()
	wg.Wait()

	// While the bridge is down, one message lands on each side.
	g.mu.Lock()
	g.subs = nil
	g.mu.Unlock()
	g.post(testPeerPK, "while down")
	tg.push(tgText(2, ann, "second from tg"))

	_, cancel, wg = testBridge(t, tg, g, statePath, 10*time.Millisecond)
	defer func() { cancel(); wg.Wait() }()
	waitFor(t, "second round", func() bool { return len(tg.sentLines()) == 2 && len(g.sentTexts()) == 2 })
	time.Sleep(200 * time.Millisecond)

	if got, want := strings.Join(tg.sentLines(), "\n"), "[skychat] Alice: first from skychat\n[skychat] Alice: while down"; got != want {
		t.Errorf("telegram got %q, want %q", got, want)
	}
	if got, want := strings.Join(g.sentTexts(), "\n"), "[TG] Ann: first from tg\n[TG] Ann: second from tg"; got != want {
		t.Errorf("group got %q, want %q", got, want)
	}
}

func TestTelegramQueueOverflowDropsOldest(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	b, err := TelegramNew(TelegramConfig{
		API: &TelegramAPI{Token: testToken}, ChatID: testChatID, Group: &fakeGroup{},
		StatePath: statePath, QueueLimit: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := int64(1); i <= 3; i++ {
		b.skychatAccept(GroupMessage{TimestampNs: i, SenderPK: testPeerPK, Body: string(rune('a' + i - 1))})
	}
	q := b.State().ToTelegram
	if len(q) != 2 || q[0].Text != "b" || q[1].Text != "c" || b.telegramDropped != 1 {
		t.Fatalf("queue %+v dropped %d, want b and c with one dropped", q, b.telegramDropped)
	}
	saved, err := StateLoad(statePath)
	if err != nil || len(saved.ToTelegram) != 2 || saved.SkychatSinceNs != 3 {
		t.Fatalf("saved state %+v, %v", saved, err)
	}
	if got := sentHead(2, 1, 2); got != 1 {
		t.Errorf("sentHead after one drop = %d, want 1", got)
	}
}

func TestTelegramFormat(t *testing.T) {
	bot := &TelegramUser{ID: 9, Bot: true, FirstName: "bridge"}
	ann := &TelegramUser{ID: 1, FirstName: "Ann"}
	cases := []struct {
		name string
		msg  TelegramMessage
		want string
		ok   bool
	}{
		{"command", TelegramMessage{From: ann, Text: "/help"}, "", false},
		{"text", TelegramMessage{From: ann, Text: "hi"}, "[TG] Ann: hi", true},
		{"username", TelegramMessage{From: &TelegramUser{Username: "zed"}, Text: "hi"}, "[TG] @zed: hi", true},
		{"sticker", TelegramMessage{From: ann, Sticker: &TelegramSticker{Emoji: "😀"}}, "[TG] Ann: [sticker 😀]", true},
		{"voice", TelegramMessage{From: ann, Voice: json.RawMessage(`{}`)}, "[TG] Ann: [voice]", true},
		{"service", TelegramMessage{From: ann}, "", false},
		{"reply", TelegramMessage{From: ann, Text: "yes", ReplyTo: &TelegramMessage{
			From: &TelegramUser{FirstName: "Bob"}, Text: "a question that goes on for quite a while longer than forty",
		}}, "[TG] Ann (reply to Bob: a question that goes on for quite a whi…): yes", true},
		{"reply to skychat", TelegramMessage{From: ann, Text: "ok", ReplyTo: &TelegramMessage{
			From: bot, Text: "[skychat] Alice: ship it",
		}}, "[TG] Ann (reply to Alice: ship it): ok", true},
		{"topic root", TelegramMessage{From: ann, Text: "in topic", ReplyTo: &TelegramMessage{
			From: ann, TopicCreated: json.RawMessage(`{"name":"t"}`),
		}}, "[TG] Ann: in topic", true},
		{"text link", TelegramMessage{From: ann, Text: "😀 see block 42 now", Entities: []TelegramEntity{
			{Type: "bold", Offset: 0, Length: 2},
			{Type: "text_link", Offset: 7, Length: 8, URL: "https://explorer.example.org/b/42"},
		}}, "[TG] Ann: 😀 see [block 42](https://explorer.example.org/b/42) now", true},
		{"caption link", TelegramMessage{From: ann, Photo: json.RawMessage(`[]`), Caption: "a [b] c", CaptionEntities: []TelegramEntity{
			{Type: "text_link", Offset: 2, Length: 3, URL: "https://example.org/w/A_(b)"},
		}}, "[TG] Ann: [photo] a [(b)](https://example.org/w/A_%28b%29) c", true},
	}
	for _, c := range cases {
		got, ok := TelegramFormat(&c.msg)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: got %q %v, want %q %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestTelegramAPIErrorsHideToken(t *testing.T) {
	api := &TelegramAPI{BaseURL: "http://127.0.0.1:1", Token: testToken}
	err := api.MessageSend(context.Background(), testChatID, "x")
	if err == nil {
		t.Fatal("want an error from a closed port")
	}
	if strings.Contains(err.Error(), testToken) {
		t.Fatalf("error leaks the token: %v", err)
	}
	err = api.FileDownload(context.Background(), "files/x", 10, io.Discard)
	if err == nil || strings.Contains(err.Error(), testToken) {
		t.Fatalf("download error %v, want one without the token", err)
	}
	err = api.MediaSend(context.Background(), testChatID, "sendPhoto", "photo", "a.jpg", strings.NewReader("x"), "")
	if err == nil || strings.Contains(err.Error(), testToken) {
		t.Fatalf("upload error %v, want one without the token", err)
	}
}

func tgMedia(id int64, from TelegramUser, caption string, set func(*TelegramMessage)) TelegramUpdate {
	m := &TelegramMessage{MessageID: id, From: &from, Chat: TelegramChat{ID: testChatID}, Caption: caption}
	set(m)
	return TelegramUpdate{UpdateID: id, Message: m}
}

func tgPhoto(m *TelegramMessage) {
	m.Photo = json.RawMessage(`[{"file_id":"p-small","file_unique_id":"us","file_size":5},{"file_id":"p-big","file_unique_id":"ub","file_size":9}]`)
}

func TestTelegramMediaToSkychat(t *testing.T) {
	tg := newFakeTelegram(t)
	tg.fileAdd("p-small", "small")
	tg.fileAdd("p-big", "big photo")
	tg.fileAdd("d1", "%PDF notes")
	g := &fakeGroup{}
	tmp := t.TempDir()
	_, cancel, wg := testBridge(t, tg, g, filepath.Join(t.TempDir(), "state.json"), 10*time.Millisecond,
		func(c *TelegramConfig) { c.TempDir = tmp })
	ann := TelegramUser{ID: 1, FirstName: "Ann"}
	tg.push(tgMedia(1, ann, "look", tgPhoto))
	tg.push(tgMedia(2, ann, "minutes", func(m *TelegramMessage) {
		m.Document = json.RawMessage(`{"file_id":"d1","file_unique_id":"ud","file_size":10,"file_name":"../notes.pdf"}`)
	}))

	waitFor(t, "both attachments and lines in the group", func() bool {
		return len(g.postedFiles()) == 2 && strings.Count(strings.Join(g.sentTexts(), "\n"), "[TG] ") == 2
	})
	time.Sleep(100 * time.Millisecond)
	cancel()
	wg.Wait()

	if got, want := strings.Join(g.postedFiles(), "|"), "tg-photo-ub.jpg=big photo|notes.pdf=%PDF notes"; got != want {
		t.Errorf("group attachments %q, want %q", got, want)
	}
	if got, want := strings.Join(g.sentTexts(), "\n"), "[TG] Ann: [photo] look\n[TG] Ann: [file] minutes"; got != want {
		t.Errorf("group lines %q, want %q", got, want)
	}
	// The bridge's own attachment posts come back on the stream and must not loop.
	if n, ups := tg.sendCount(), tg.uploaded(); n != 0 || len(ups) != 0 {
		t.Errorf("telegram got %d messages and uploads %+v, want none echoed", n, ups)
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 { //nolint:errcheck
		t.Errorf("temporary directory holds %d entries after Run", len(left))
	}
}

func TestTelegramMediaToTelegram(t *testing.T) {
	tg := newFakeTelegram(t)
	g := &fakeGroup{}
	_, cancel, wg := testBridge(t, tg, g, filepath.Join(t.TempDir(), "state.json"), 10*time.Millisecond)
	defer func() { cancel(); wg.Wait() }()

	g.filePost(testPeerPK, "cat.png", "PNG bytes")
	g.filePost(testPeerPK, "report.pdf", "%PDF report")
	g.filePost(testSelfPK, "host.txt", "the host itself")
	waitFor(t, "three uploads", func() bool { return len(tg.uploaded()) == 3 })
	want := []fakeUpload{
		{"sendPhoto", "cat.png", "[skychat] Alice: 📎 cat.png", "PNG bytes"},
		{"sendDocument", "report.pdf", "[skychat] Alice: 📎 report.pdf", "%PDF report"},
		{"sendDocument", "host.txt", "[skychat] " + PKShort(testSelfPK) + ": 📎 host.txt", "the host itself"},
	}
	for i, u := range tg.uploaded() {
		if u != want[i] {
			t.Errorf("upload %d = %+v, want %+v", i, u, want[i])
		}
	}
	if n := tg.sendCount(); n != 0 {
		t.Errorf("telegram got %d text messages, want the attachments alone", n)
	}
}

func TestTelegramMediaOversize(t *testing.T) {
	tg := newFakeTelegram(t)
	tg.fileAdd("d-big", strings.Repeat("x", 200))
	tg.bigFiles["v-huge"] = true
	g := &fakeGroup{}
	_, cancel, wg := testBridge(t, tg, g, filepath.Join(t.TempDir(), "state.json"), 10*time.Millisecond,
		func(c *TelegramConfig) { c.MediaMaxToSkychat, c.MediaMaxToTelegram = 100, 100 })
	defer func() { cancel(); wg.Wait() }()

	ann := TelegramUser{ID: 1, FirstName: "Ann"}
	tg.push(tgMedia(1, ann, "listed big", func(m *TelegramMessage) {
		m.Document = json.RawMessage(`{"file_id":"d-big","file_size":200,"file_name":"a.bin"}`)
	}))
	tg.push(tgMedia(2, ann, "unlisted big", func(m *TelegramMessage) {
		m.Document = json.RawMessage(`{"file_id":"d-big","file_name":"b.bin"}`)
	}))
	tg.push(tgMedia(3, ann, "", func(m *TelegramMessage) { m.Video = json.RawMessage(`{"file_id":"v-huge"}`) }))
	g.filePost(testPeerPK, "big.iso", strings.Repeat("y", 200))

	waitFor(t, "fallback lines both ways", func() bool {
		return strings.Count(strings.Join(g.sentTexts(), "\n"), "[TG] ") >= 3 && len(tg.sentLines()) == 1
	})
	time.Sleep(100 * time.Millisecond)
	if got, want := strings.Join(g.sentTexts(), "\n"), strings.Join([]string{
		"[TG] Ann: [file] listed big (file too large to bridge)",
		"[TG] Ann: [file] unlisted big (file too large to bridge)",
		"[TG] Ann: [video] (file too large to bridge)",
	}, "\n"); got != want {
		t.Errorf("group got %q, want %q", got, want)
	}
	if got, want := tg.sentLines()[0], "[skychat] Alice: 📎 big.iso (file too large to bridge)"; got != want {
		t.Errorf("telegram got %q, want %q", got, want)
	}
	if p, u := g.postedFiles(), tg.uploaded(); len(p) != 0 || len(u) != 0 {
		t.Errorf("oversize files were relayed: %v %v", p, u)
	}
}

func TestTelegramMediaRestartResume(t *testing.T) {
	tg := newFakeTelegram(t)
	tg.fileAdd("p-small", "small")
	tg.fileAdd("p-big", "big photo")
	g := &fakeGroup{postFail: true}
	statePath := filepath.Join(t.TempDir(), "state.json")
	tmp := t.TempDir()
	b, cancel, wg := testBridge(t, tg, g, statePath, 10*time.Millisecond, func(c *TelegramConfig) { c.TempDir = tmp })
	tg.push(tgMedia(1, TelegramUser{ID: 1, FirstName: "Ann"}, "queued", tgPhoto))
	waitFor(t, "a failed post attempt", func() bool {
		q := b.State().ToSkychat
		return len(q) == 1 && q[0].Media != nil && q[0].Media.Attempts > 0
	})
	cancel()
	wg.Wait()

	raw, err := os.ReadFile(statePath) //nolint:gosec
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "big photo") || !strings.Contains(string(raw), `"p-big"`) {
		t.Errorf("state file should name the queued photo and hold none of its bytes: %s", raw)
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 { //nolint:errcheck
		t.Errorf("temporary directory holds %d entries after Run", len(left))
	}

	g.mu.Lock()
	g.postFail, g.subs = false, nil
	g.mu.Unlock()
	_, cancel, wg = testBridge(t, tg, g, statePath, 10*time.Millisecond, func(c *TelegramConfig) { c.TempDir = tmp })
	defer func() { cancel(); wg.Wait() }()
	waitFor(t, "the queued photo posted", func() bool { return len(g.sentTexts()) == 1 })
	time.Sleep(100 * time.Millisecond)
	if got := strings.Join(g.postedFiles(), "|"); got != "tg-photo-ub.jpg=big photo" {
		t.Errorf("group attachments %q, want the photo once", got)
	}
	if got := strings.Join(g.sentTexts(), "\n"); got != "[TG] Ann: [photo] queued" {
		t.Errorf("group lines %q", got)
	}
	if n := len(tg.uploaded()); n != 0 {
		t.Errorf("the photo echoed back to telegram %d times", n)
	}
}

func TestTelegramMediaSenderOffline(t *testing.T) {
	tg := newFakeTelegram(t)
	g := &fakeGroup{}
	_, cancel, wg := testBridge(t, tg, g, filepath.Join(t.TempDir(), "state.json"), 10*time.Millisecond,
		func(c *TelegramConfig) { c.MediaFetchTimeout = 50 * time.Millisecond })
	defer func() { cancel(); wg.Wait() }()

	g.post(testPeerPK, `{"skychat_file":{"id":"offline1","name":"x.bin","size":3}}`)
	g.post(testPeerPK, "after it")
	waitFor(t, "both lines", func() bool { return len(tg.sentLines()) == 2 })
	if got, want := strings.Join(tg.sentLines(), "\n"), "[skychat] Alice: 📎 x.bin (file could not be bridged)\n[skychat] Alice: after it"; got != want {
		t.Errorf("telegram got %q, want %q", got, want)
	}
}

func TestTelegramMediaFile(t *testing.T) {
	m := &TelegramMessage{MessageID: 7}
	tgPhoto(m)
	if f, _ := telegramMediaFile(m, 6); f.ID != "p-small" {
		t.Errorf("photo under a 6 byte limit picked %s, want p-small", f.ID)
	}
	if f, _ := telegramMediaFile(m, 100); f.ID != "p-big" || f.Name != "tg-photo-ub.jpg" {
		t.Errorf("photo picked %+v, want p-big", f)
	}
	if _, ok := telegramMediaFile(&TelegramMessage{Sticker: &TelegramSticker{FileID: "s", Animated: true}}, 100); ok {
		t.Error("an animated sticker should stay text")
	}
	voice := &TelegramMessage{MessageID: 8, Voice: json.RawMessage(`{"file_id":"v","mime_type":"audio/ogg"}`)}
	if f, _ := telegramMediaFile(voice, 100); f.Name != "tg-voice-8.ogg" {
		t.Errorf("voice named %q", f.Name)
	}
	for in, want := range map[string]string{"": "", "a.pdf": "a.pdf", "../x/b.pdf": "b.pdf", `C:\dir\c.pdf`: "c.pdf", "/": "", ".hidden": "hidden", "a..b": ""} {
		if got := MediaFileName(in); got != want {
			t.Errorf("MediaFileName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTelegramSkipsResyncedHistory(t *testing.T) {
	tg := newFakeTelegram(t)
	g := &fakeGroup{}
	now := time.Now().UnixNano()
	g.clock = now
	_, cancel, wg := testBridge(t, tg, g, filepath.Join(t.TempDir(), "state.json"), 10*time.Millisecond)
	defer func() { cancel(); wg.Wait() }()

	g.post(testPeerPK, "new")
	waitFor(t, "new message", func() bool { return len(tg.sentLines()) == 1 })

	// A member's history sync replays a week-old message, then a late one
	// from an hour ago and a new one arrive.
	g.mu.Lock()
	g.clock = now - int64(7*24*time.Hour)
	g.mu.Unlock()
	g.post(testPeerPK, "a week old")
	g.mu.Lock()
	g.clock = now - int64(time.Hour)
	g.mu.Unlock()
	g.post(testPeerPK, "an hour late")
	g.mu.Lock()
	g.clock = now + 10
	g.mu.Unlock()
	g.post(testPeerPK, "newer")
	waitFor(t, "late and newer", func() bool { return len(tg.sentLines()) >= 3 })
	time.Sleep(100 * time.Millisecond)

	if got, want := strings.Join(tg.sentLines(), "\n"), "[skychat] Alice: new\n[skychat] Alice: an hour late\n[skychat] Alice: newer"; got != want {
		t.Errorf("telegram got %q, want %q", got, want)
	}
}

func TestTelegramFastClockDoesNotSilenceOthers(t *testing.T) {
	b, err := TelegramNew(TelegramConfig{
		API: &TelegramAPI{Token: testToken}, ChatID: testChatID, Group: &fakeGroup{},
		StatePath: filepath.Join(t.TempDir(), "state.json"),
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	b.skychatAccept(GroupMessage{TimestampNs: now.Add(48 * time.Hour).UnixNano(), SenderPK: testPeerPK, Body: "ahead"})
	b.skychatAccept(GroupMessage{TimestampNs: now.UnixNano(), SenderPK: testPeerPK, Body: "on time"})
	if q := b.State().ToTelegram; len(q) != 2 {
		t.Fatalf("queue = %+v, want both messages", q)
	}
}
