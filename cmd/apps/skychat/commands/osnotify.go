// Package commands cmd/apps/skychat/commands/osnotify.go c4-app-chat
//
// Notifications from the Go process when no capable UI is attached (SSE count plus lease). The
// visor hub picks the sink, and --standalone posts to the host OS.
package commands

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/0magnet/osnotify"

	"github.com/skycoin/skywire/pkg/skychat/group"
)

// osNotify enables host-OS desktop notifications (the --os-notify flag). On by
// default; harmlessly no-ops wherever no desktop session exists.
var osNotify = true

// notifyCapableTTL is how long a browser's "I can notify" heartbeat lasts. After it expires
// the Go side posts again.
const notifyCapableTTL = 45 * time.Second

var (
	notifyCapMu sync.Mutex
	notifyCapAt time.Time // last time a connected UI reported it can notify
)

// notifyFocusTTL is how long a focus report is believed. It is short because a backgrounded
// page's timers freeze and its clear never arrives.
const notifyFocusTTL = 15 * time.Second

var (
	notifyFocusMu  sync.Mutex
	notifyFocusKey string    // conversation an attached UI is showing ("" = none)
	notifyFocusAt  time.Time // when that was last affirmed
)

// markUIFocus records (or clears) which conversation an attached UI is
// actively displaying.
func markUIFocus(key string, focused bool) {
	notifyFocusMu.Lock()
	if focused && key != "" {
		notifyFocusKey, notifyFocusAt = key, time.Now()
	} else {
		notifyFocusKey, notifyFocusAt = "", time.Time{}
	}
	notifyFocusMu.Unlock()
}

// uiShowingThread reports whether an attached UI is showing conversation key now. Android
// needs this because its WebView cannot own notifications.
func uiShowingThread(key string) bool {
	if key == "" || hub == nil || hub.clientCount() == 0 {
		return false
	}
	notifyFocusMu.Lock()
	defer notifyFocusMu.Unlock()
	return notifyFocusKey == key && time.Since(notifyFocusAt) < notifyFocusTTL
}

// notifyFocusHandler serves POST /notify-focus {key, focused}, where key is the group ID or
// peer PK hex on screen.
func notifyFocusHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Key     string `json:"key"`
		Focused bool   `json:"focused"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
		return
	}
	markUIFocus(body.Key, body.Focused)
	w.WriteHeader(http.StatusNoContent)
}

// markUINotifyCapable refreshes (capable) or clears (!capable) the lease.
func markUINotifyCapable(capable bool) {
	notifyCapMu.Lock()
	if capable {
		notifyCapAt = time.Now()
	} else {
		notifyCapAt = time.Time{}
	}
	notifyCapMu.Unlock()
}

// uiCanNotify reports whether a UI able to show notifications is attached: at
// least one SSE client connected AND a fresh capability lease.
func uiCanNotify() bool {
	if hub == nil || hub.clientCount() == 0 {
		return false
	}
	notifyCapMu.Lock()
	fresh := !notifyCapAt.IsZero() && time.Since(notifyCapAt) < notifyCapableTTL
	notifyCapMu.Unlock()
	return fresh
}

// notifyCapableHandler serves POST /notify-capable {capable}, which drives the lease that
// uiCanNotify() reads.
func notifyCapableHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Capable bool `json:"capable"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
		return
	}
	markUINotifyCapable(body.Capable)
	w.WriteHeader(http.StatusNoContent)
}

// logOSNotifyStartup logs once whether host notifications will fire, and warms the
// availability cache off the hot path.
func logOSNotifyStartup() {
	if !osNotify || appLog == nil {
		return
	}
	if osnotify.Available() {
		appLog("Host-OS desktop notifications: enabled (fire when no browser UI is attached)")
	} else {
		appLog("Host-OS desktop notifications: no desktop session detected — will no-op")
	}
}

// notifyOSInbound notifies asynchronously when no capable UI is attached. Keep !osNotify first
// because TestMain uses that flag to silence the tests.
func notifyOSInbound(title, body string) {
	notifyOSInboundThread("", "", title, body)
}

// notifyOSInboundThread skips the conversation on screen, named by threadKey. tag lets sinks
// stack one conversation into one notification. Both may be empty.
func notifyOSInboundThread(threadKey, tag, title, body string) {
	if !shouldNotifyOS(osNotify, uiCanNotify()) {
		// Trace the gate at debug level, or a missing notification leaves no evidence.
		if chatLog != nil {
			chatLog.WithField("os_notify", osNotify).
				WithField("ui_capable", uiCanNotify()).
				WithField("ui_clients", uiClientCount()).
				Debug("skychat: host-OS notification suppressed")
		}
		return
	}
	if !muteStore.Allows(threadKey) {
		if chatLog != nil {
			chatLog.WithField("thread", threadKey).Debug("skychat: notification suppressed — muted")
		}
		return
	}
	if uiShowingThread(threadKey) {
		if chatLog != nil {
			chatLog.WithField("thread", threadKey).
				Debug("skychat: notification suppressed — thread is on screen")
		}
		return
	}
	go deliverNotification(title, body, tag)
}

// uiClientCount counts attached UIs, to tell "cannot notify" from "no UI" in the trace.
func uiClientCount() int {
	if hub == nil {
		return 0
	}
	return hub.clientCount()
}

// shouldNotifyOS is true only when enabled and no capable UI is attached, so nothing fires
// twice.
func shouldNotifyOS(enabled, uiCapable bool) bool {
	return enabled && !uiCapable
}

// deliverNotification hands the notification to the visor. In --standalone (appCl nil) it
// posts to the host OS.
func deliverNotification(title, body, tag string) {
	if appCl != nil {
		appCl.NotifyOrLog(title, body, tag)
		return
	}
	if !osnotify.Available() {
		return
	}
	err := osnotify.Notify(osnotify.Notification{Title: title, Body: body, AppName: "Skychat"})
	if err != nil && !errors.Is(err, osnotify.ErrUnavailable) && appLog != nil {
		appLog("skychat: os notification failed: %v", err)
	}
}

// notifPreviewLen bounds the message snippet shown in an OS notification.
const notifPreviewLen = 80

// shortHexPK renders a PK hex as a compact 8…4 label for a notification title.
func shortHexPK(hex string) string {
	if len(hex) >= 14 {
		return hex[:8] + "…" + hex[len(hex)-4:]
	}
	return hex
}

// fileKindLabel returns a short kind label such as "Image" or "File", from the extension and
// then the top-level MIME type.
func fileKindLabel(name, mimeType string) string {
	switch strings.ToLower(strings.TrimPrefix(filepath.Ext(name), ".")) {
	case "jpg", "jpeg", "png", "gif", "webp", "bmp", "svg", "heic", "tiff", "tif":
		return "Image"
	case "mp4", "m4v", "webm", "mov", "mkv", "avi", "ogv", "flv", "wmv":
		return "Video"
	case "mp3", "wav", "ogg", "oga", "opus", "m4a", "aac", "flac", "weba", "wma":
		return "Audio"
	case "pdf":
		return "PDF"
	case "zip", "tar", "gz", "tgz", "bz2", "xz", "7z", "rar", "zst":
		return "Archive"
	case "doc", "docx", "odt", "rtf", "txt", "md", "xls", "xlsx", "ods", "ppt", "pptx", "odp", "csv":
		return "Document"
	}
	if i := strings.IndexByte(mimeType, '/'); i > 0 {
		switch mimeType[:i] {
		case "image":
			return "Image"
		case "video":
			return "Video"
		case "audio":
			return "Audio"
		}
	}
	return "File"
}

// inviteLink matches a group invite link inside message text.
var inviteLink = regexp.MustCompile(`skychat:invite:[A-Za-z0-9_-]+`)

// inviteNotice names an invite link by its group. Cut to the preview length,
// the link lost its name and showed as base64 (bug channel #158).
func inviteNotice(link string) string {
	inv, err := group.DecodeInvite(link)
	if err != nil || strings.TrimSpace(inv.Name) == "" {
		return "🔗 Group invite"
	}
	return "🔗 Invite to “" + strings.TrimSpace(inv.Name) + "”"
}

// mentionNames writes each mention in s as "@name" (group/mention.go): as a
// whole key it filled the notification and was cut off.
func mentionNames(s string) string {
	parts := group.MentionParts(s)
	var b strings.Builder
	for _, p := range parts {
		if p.PK.Null() {
			b.WriteString(p.Text)
			continue
		}
		b.WriteString(group.MentionPrefix + displayName(p.PK.Hex()))
	}
	return b.String()
}

// notifPreview collapses whitespace and truncates message text for a
// notification body. Invite links and mentions are named first.
func notifPreview(s string) string {
	s = mentionNames(inviteLink.ReplaceAllStringFunc(s, inviteNotice))
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > notifPreviewLen {
		return string(r[:notifPreviewLen]) + "…"
	}
	return s
}
