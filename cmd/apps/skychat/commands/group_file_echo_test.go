package commands

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// TestOwnGroupFileEchoWaitsForAnswer: the visor echoes an owner's group file
// post before /send-file answers. The echo must reach the UI only after the
// answer, or a client that matches it by file id shows the file twice.
func TestOwnGroupFileEchoWaitsForAnswer(t *testing.T) {
	withLifecycleEnv(t)
	oldGrace := ownFileEchoGrace
	ownFileEchoGrace = 0
	t.Cleanup(func() { ownFileEchoGrace = oldGrace })

	sub, unsub := hub.subscribe()
	defer unsub()

	me, _ := cipher.GenerateKeyPair()
	text, err := encodeGroupFileText(groupFileMeta{ID: "f-own", Name: "voice-20261116-134400.oga", Size: 4500})
	if err != nil {
		t.Fatal(err)
	}
	holdOwnFileEcho("f-own")
	var since time.Time
	deliverGroupMessages([]visorapi.GroupMessage{{
		GroupID: "g-1", SenderPK: me, Text: text, TS: time.Now().UTC(), Arrived: time.Now().UTC(),
	}}, &since)

	select {
	case s := <-sub:
		t.Fatalf("echo reached the UI before the answer: %s", s)
	case <-time.After(200 * time.Millisecond):
	}

	releaseOwnFileEcho("f-own")
	got := waitForString(t, sub, 2*time.Second)
	if !strings.Contains(got, `"file_id":"f-own"`) {
		t.Fatalf("unexpected SSE message %s", got)
	}
}

// TestOtherGroupFileIsNotHeld: a file post nobody here sent goes out at once.
func TestOtherGroupFileIsNotHeld(t *testing.T) {
	withLifecycleEnv(t)
	// A peer's photo is pulled on arrival. Stub the pull so its goroutine
	// does not read chatCtrl while the cleanup restores it.
	old := clipPull
	clipPull = func(cipher.PubKey, string, string) {}
	t.Cleanup(func() { clipPull = old; clearRequestedFile("f-peer") })
	sub, unsub := hub.subscribe()
	defer unsub()

	peer, _ := cipher.GenerateKeyPair()
	text, err := encodeGroupFileText(groupFileMeta{ID: "f-peer", Name: "photo.png", Size: 8200})
	if err != nil {
		t.Fatal(err)
	}
	var since time.Time
	deliverGroupMessages([]visorapi.GroupMessage{{
		GroupID: "g-1", SenderPK: peer, Text: text, TS: time.Now().UTC(), Arrived: time.Now().UTC(),
	}}, &since)
	got := waitForString(t, sub, 2*time.Second)
	if !strings.Contains(got, `"file_id":"f-peer"`) {
		t.Fatalf("unexpected SSE message %s", got)
	}
}

// TestGroupClipIsPulledOnArrival: a recorded voice or video message from
// another member is requested from its sender as it arrives, once, while an
// ordinary attachment or an old clip waits for the user to ask.
func TestGroupClipIsPulledOnArrival(t *testing.T) {
	withLifecycleEnv(t)
	type pull struct {
		peer cipher.PubKey
		id   string
	}
	pulls := make(chan pull, 8)
	old := clipPull
	clipPull = func(peer cipher.PubKey, id, _ string) { pulls <- pull{peer, id} }
	t.Cleanup(func() { clipPull = old })

	peer, _ := cipher.GenerateKeyPair()
	msg := func(id, name string, ts time.Time) visorapi.GroupMessage {
		text, err := encodeGroupFileText(groupFileMeta{ID: id, Name: name, Size: 8200})
		if err != nil {
			t.Fatal(err)
		}
		return visorapi.GroupMessage{GroupID: "g-1", SenderPK: peer, Text: text, TS: ts, Arrived: time.Now().UTC()}
	}
	now := time.Now().UTC()
	t.Cleanup(func() { clearRequestedFile("clip-1") })
	var since time.Time
	deliverGroupMessages([]visorapi.GroupMessage{
		msg("clip-1", "voice-20261116-134400.oga", now),
		msg("clip-1", "voice-20261116-134400.oga", now),
		msg("doc-1", "report.pdf", now),
		msg("clip-old", "video-20261101-090000.mp4", now.Add(-2*clipPullMaxAge)),
	}, &since)

	select {
	case p := <-pulls:
		if p.peer != peer || p.id != "clip-1" {
			t.Fatalf("pulled %s from %s", p.id, p.peer)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the voice message was not pulled")
	}
	select {
	case p := <-pulls:
		t.Fatalf("unexpected pull of %s", p.id)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestRecordedClip(t *testing.T) {
	for name, want := range map[string]bool{
		"voice-20261116-134400.oga": true,
		"video-20261116-134400.mp4": true,
		"video-sq-20261116.mp4":     true,
		"voice-memo.oga":            false,
		"photo.png":                 false,
		"video-.mp4":                false,
	} {
		if got := recordedClip(name); got != want {
			t.Errorf("recordedClip(%q) = %v, want %v", name, got, want)
		}
	}
}

// TestGroupPhotoIsPulledOnArrival: a picture the Telegram bridge posts to a
// group is requested from the bridge as it arrives, so it shows without the
// user tapping re-request. It used to wait, since only recorded clips were
// pulled.
func TestGroupPhotoIsPulledOnArrival(t *testing.T) {
	withLifecycleEnv(t)
	pulls := make(chan string, 8)
	old := clipPull
	clipPull = func(_ cipher.PubKey, id, _ string) { pulls <- id }
	t.Cleanup(func() { clipPull = old; clearRequestedFile("tg-1") })

	bridge, _ := cipher.GenerateKeyPair()
	text, err := encodeGroupFileText(groupFileMeta{ID: "tg-1", Name: "tg-photo-20261130-101500.jpg", Size: 95699})
	if err != nil {
		t.Fatal(err)
	}
	var since time.Time
	deliverGroupMessages([]visorapi.GroupMessage{{
		GroupID: "g-1", SenderPK: bridge, Text: text, TS: time.Now().UTC(), Arrived: time.Now().UTC(),
	}}, &since)
	select {
	case id := <-pulls:
		if id != "tg-1" {
			t.Fatalf("pulled %s, want tg-1", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the bridge photo was not pulled")
	}
}

func TestMediaInline(t *testing.T) {
	for name, want := range map[string]bool{
		"tg-photo-1.jpg": true,
		"shot.PNG":       true,
		"clip.mp4":       true,
		"note.ogg":       true,
		"report.pdf":     false,
		"archive.zip":    false,
	} {
		if got := mediaInline(name); got != want {
			t.Errorf("mediaInline(%q) = %v, want %v", name, got, want)
		}
	}
}

// TestHistoryPhotoIsPulledWhenShown: a picture older than the arrival window,
// such as one in history synced after a fresh install, is requested when a
// history page shows it. A held file, a document and a page past the cap are
// not.
func TestHistoryPhotoIsPulledWhenShown(t *testing.T) {
	withLifecycleEnv(t)
	pulls := make(chan string, 64)
	old := clipPull
	clipPull = func(_ cipher.PubKey, id, _ string) { pulls <- id }
	t.Cleanup(func() { clipPull = old })

	bridge, _ := cipher.GenerateKeyPair()
	row := func(id, name, url string) map[string]any {
		r := map[string]any{"sender_pk": bridge.Hex(), "file_id": id, "file_name": name, "file_size": int64(9000)}
		if url != "" {
			r["file_url"] = url
		}
		t.Cleanup(func() { clearRequestedFile(id) })
		return r
	}
	rows := []map[string]any{
		row("old-photo", "tg-photo-20261201-101500.jpg", ""),
		row("held-photo", "tg-photo-20261201-101600.jpg", "/files/held-photo.jpg"),
		row("old-doc", "notes.pdf", ""),
		{"sender_pk": bridge.Hex(), "text": "plain line"},
	}
	for i := 0; i < historyPullMax+5; i++ {
		rows = append(rows, row(fmt.Sprintf("bulk-%d", i), "tg-photo-bulk.jpg", ""))
	}
	got := map[string]bool{}
	drain := func(want int) {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for n := 0; n < want; n++ {
			select {
			case id := <-pulls:
				if got[id] {
					t.Fatalf("%s was pulled twice", id)
				}
				got[id] = true
			case <-deadline:
				t.Fatalf("pulled %d files, want %d", n, want)
			}
		}
		select {
		case id := <-pulls:
			t.Fatalf("pulled %s past the cap", id)
		case <-time.After(200 * time.Millisecond):
		}
	}
	pullHistoryMedia(rows)
	drain(historyPullMax)
	// Loading the page again asks for the rest, and nothing twice.
	pullHistoryMedia(rows)
	drain(historyPullMax + 5 + 1 - historyPullMax)
	if !got["old-photo"] || got["held-photo"] || got["old-doc"] {
		t.Fatalf("wrong files pulled: %v", got)
	}
}
