// Package commands cmd/apps/skychat/commands/osnotify_test.go c4-app-chat
//
// Tests for the notification lease, the /notify-capable handler and the text helpers. The real
// osnotify backend is never called (see TestMain).
package commands

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/group"
)

// appLogRecorder is the appLog sink TestMain installs once. Tests must not assign appLog,
// because background goroutines outlive tests and would race the write.
type appLogRecorder struct {
	mu    sync.Mutex
	lines []string
}

func (r *appLogRecorder) record(format string, args ...any) {
	r.mu.Lock()
	r.lines = append(r.lines, fmt.Sprintf(format, args...))
	r.mu.Unlock()
}

// count returns how many lines have been recorded so far.
func (r *appLogRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.lines)
}

// since returns the lines recorded after index n.
func (r *appLogRecorder) since(n int) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n > len(r.lines) {
		return nil
	}
	return append([]string(nil), r.lines[n:]...)
}

var testAppLog = &appLogRecorder{}

func TestMain(m *testing.M) {
	// Never post real notifications from the suite. A developer desktop would otherwise get them.
	osNotify = false
	appLog = testAppLog.record
	os.Exit(m.Run())
}

// leaseIsFresh reads the capability lease directly (no clientCount gate), for
// asserting the handler's effect.
func leaseIsFresh() bool {
	notifyCapMu.Lock()
	defer notifyCapMu.Unlock()
	return !notifyCapAt.IsZero() && time.Since(notifyCapAt) < notifyCapableTTL
}

func TestNotifyCapableHandler(t *testing.T) {
	if appLog == nil {
		appLog = func(string, ...any) {}
	}
	t.Cleanup(func() { markUINotifyCapable(false) })

	// Wrong method → 405.
	rr := httptest.NewRecorder()
	notifyCapableHandler(rr, httptest.NewRequest(http.MethodGet, "/notify-capable", nil))
	if rr.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: code=%d, want 405", rr.Code)
	}

	// Malformed body → 400.
	rr = httptest.NewRecorder()
	notifyCapableHandler(rr, httptest.NewRequest(http.MethodPost, "/notify-capable", strings.NewReader("{bad")))
	if rr.Code != http.StatusBadRequest {
		t.Errorf("bad body: code=%d, want 400", rr.Code)
	}

	// capable:true → 204 + a fresh lease.
	markUINotifyCapable(false)
	rr = httptest.NewRecorder()
	notifyCapableHandler(rr, httptest.NewRequest(http.MethodPost, "/notify-capable", strings.NewReader(`{"capable":true}`)))
	if rr.Code != http.StatusNoContent {
		t.Fatalf("capable=true: code=%d", rr.Code)
	}
	if !leaseIsFresh() {
		t.Error("capable=true should set a fresh lease")
	}

	// capable:false → 204 + lease cleared.
	rr = httptest.NewRecorder()
	notifyCapableHandler(rr, httptest.NewRequest(http.MethodPost, "/notify-capable", strings.NewReader(`{"capable":false}`)))
	if rr.Code != http.StatusNoContent {
		t.Fatalf("capable=false: code=%d", rr.Code)
	}
	if leaseIsFresh() {
		t.Error("capable=false should clear the lease")
	}
}

func TestUICanNotify(t *testing.T) {
	origHub := hub
	hub = newSSEHub()
	t.Cleanup(func() {
		hub = origHub
		markUINotifyCapable(false)
	})

	// No SSE client → never "capable UI present", regardless of the lease.
	markUINotifyCapable(true)
	if uiCanNotify() {
		t.Error("no SSE client attached → uiCanNotify must be false")
	}

	// Attach a client. Now a fresh lease means a capable UI is present.
	_, unsub := hub.subscribe()
	t.Cleanup(unsub)

	markUINotifyCapable(true)
	if !uiCanNotify() {
		t.Error("client + fresh lease → uiCanNotify should be true")
	}

	// A stale lease (older than the TTL) → not capable, even with a client.
	notifyCapMu.Lock()
	notifyCapAt = time.Now().Add(-notifyCapableTTL - time.Second)
	notifyCapMu.Unlock()
	if uiCanNotify() {
		t.Error("stale lease → uiCanNotify should be false (Go side takes over)")
	}

	// Client present but browser reported it can't notify → not capable.
	markUINotifyCapable(false)
	if uiCanNotify() {
		t.Error("capable=false → uiCanNotify should be false")
	}
}

// TestShouldNotifyOS checks that nothing fires twice. skychat decides whether to notify and
// the visor decides where.
func TestShouldNotifyOS(t *testing.T) {
	cases := []struct {
		name             string
		enabled, capable bool
		want             bool
	}{
		{"capable UI attached → browser tier owns it", true, true, false},
		{"no capable UI → Go side delivers", true, false, true},
		{"notifications disabled", false, false, false},
		{"disabled and a capable UI", false, true, false},
	}
	for _, c := range cases {
		if got := shouldNotifyOS(c.enabled, c.capable); got != c.want {
			t.Errorf("%s: shouldNotifyOS(%v, %v) = %v, want %v", c.name, c.enabled, c.capable, got, c.want)
		}
	}
}

// TestNotifyOSInboundRespectsDisableFlag checks that osNotify=false alone stops
// notifications, which TestMain relies on.
func TestNotifyOSInboundRespectsDisableFlag(t *testing.T) {
	if osNotify {
		t.Fatal("TestMain must leave osNotify=false, or the suite pops real notifications")
	}
	// Must be inert regardless of lease state.
	notifyOSInbound("alice", "hi")
}

func TestShortHexPK(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	hex := pk.Hex()
	got := shortHexPK(hex)
	if got != hex[:8]+"…"+hex[len(hex)-4:] {
		t.Errorf("shortHexPK(%s) = %q", hex, got)
	}
	// A short string is returned unchanged (no panic on slicing).
	if shortHexPK("abc") != "abc" {
		t.Errorf("short input should pass through")
	}
}

func TestFileKindLabel(t *testing.T) {
	cases := map[string]struct{ name, mime, want string }{
		"png image":      {"photo.png", "", "Image"},
		"mov video":      {"clip.MOV", "", "Video"},
		"flac audio":     {"song.flac", "", "Audio"},
		"pdf":            {"paper.pdf", "", "PDF"},
		"zip archive":    {"bundle.zip", "", "Archive"},
		"docx document":  {"notes.docx", "", "Document"},
		"unknown ext":    {"data.bin", "", "File"},
		"no ext":         {"README", "", "File"},
		"mime fallback":  {"weirdname", "image/x-thing", "Image"},
		"ext beats mime": {"a.mp3", "application/octet-stream", "Audio"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := fileKindLabel(tc.name, tc.mime); got != tc.want {
				t.Errorf("fileKindLabel(%q,%q) = %q, want %q", tc.name, tc.mime, got, tc.want)
			}
		})
	}
}

func TestNotifPreview(t *testing.T) {
	if got := notifPreview("  hello   world \n friend "); got != "hello world friend" {
		t.Errorf("collapse whitespace: got %q", got)
	}
	long := strings.Repeat("a", notifPreviewLen+20)
	got := notifPreview(long)
	if r := []rune(got); len(r) != notifPreviewLen+1 || r[notifPreviewLen] != '…' {
		t.Errorf("truncation: len=%d want %d + ellipsis", len([]rune(got)), notifPreviewLen)
	}
}

// An invite link is named by its group before the preview is cut: cut first,
// the name never made it into the 80 characters (bug channel #158).
func TestNotifPreviewNamesAnInviteLink(t *testing.T) {
	owner, _ := cipher.GenerateKeyPair()
	link, err := group.EncodeInvite(group.Invite{
		ID: "3080d6f3-d123-4793-af50-3a8ecb9c1b46", Name: "Skywire 中文", OwnerPK: owner, Port: 63954, Mode: group.ModePublic,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := notifPreview(link); got != "🔗 Invite to “Skywire 中文”" {
		t.Errorf("preview of an invite = %q", got)
	}
	if got := notifPreview("join us " + link + " tonight"); got != "join us 🔗 Invite to “Skywire 中文” tonight" {
		t.Errorf("preview around an invite = %q", got)
	}
	if got := notifPreview("skychat:invite:notbase64json"); got != "🔗 Group invite" {
		t.Errorf("preview of a broken invite = %q", got)
	}
}

// A mention reads as the member's name, not as a key cut off at 80 characters.
func TestNotifPreviewNamesAMention(t *testing.T) {
	withContactStore(t)
	pk, _ := cipher.GenerateKeyPair()
	if _, err := contactStore.Set(pk.Hex(), "Bob"); err != nil {
		t.Fatal(err)
	}
	if got := notifPreview("hi " + group.MentionText(pk) + ", look"); got != "hi @Bob, look" {
		t.Errorf("preview of a mention = %q", got)
	}
}
