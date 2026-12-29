package chatpage

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/contacts"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func TestUnreadOnce(t *testing.T) {
	var s pageState
	ms := []ui2.ChatMsg{
		{ID: "1", TS: time.Now()},
		{ID: "2", TS: time.Now(), Outgoing: true},
		{ID: "3", TS: time.Now().Add(-30 * 24 * time.Hour)},
		{TS: time.Now()},
	}
	require.Equal(t, []string{"1"}, s.unread(ms))
	require.Empty(t, s.unread(ms), "a receipt goes out once")
}

func TestDataURI(t *testing.T) {
	mime, b, ok := DataURI("data:image/png;base64,aGk=")
	require.True(t, ok)
	require.Equal(t, "image/png", mime)
	require.Equal(t, "hi", string(b))
	_, _, ok = DataURI("data:text/html;base64,aGk=")
	require.False(t, ok)
	_, _, ok = DataURI("")
	require.False(t, ok)
}

func TestJoinArgs(t *testing.T) {
	require.Equal(t, "skychat:invite:abc", JoinArgs(" skychat:invite:abc ").Invite)
	a := JoinArgs("skychat://0123/room")
	require.Empty(t, a.Invite)
	require.Equal(t, "skychat://0123/room", a.Address)
}

type groupHistoryStub struct {
	stored []visorapi.GroupMessage
}

func (s groupHistoryStub) GroupHistory(string, int) ([]visorapi.GroupMessage, error) {
	return s.stored, nil
}

func TestGroupMsgsWithHistory(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	at := func(h int, text string) visorapi.GroupMessage {
		return visorapi.GroupMessage{GroupID: "g", SenderPK: pk, Text: text, TS: time.Date(2026, 12, h, 12, 0, 0, 0, time.UTC)}
	}
	stored := []visorapi.GroupMessage{at(1, "old"), at(10, "stored and live")}
	// The inbox lists by arrival: a backfilled old message came in last.
	inbox := []visorapi.GroupMessage{at(10, "stored and live"), at(13, "today"), at(2, "backfilled")}

	got := GroupMsgsWithHistory(groupHistoryStub{stored: stored}, "g", inbox)
	var texts []string
	for _, m := range got {
		texts = append(texts, m.Text)
	}
	require.Equal(t, []string{"old", "backfilled", "stored and live", "today"}, texts)
}

func TestGroupKind(t *testing.T) {
	require.Equal(t, "channel", string(groupKind("channel")))
	require.Equal(t, "public", string(groupKind("bogus")))
}

// roomStub is a visor with one room whose members publish profiles.
type roomStub struct {
	Visor
	room     visorapi.GroupInfo
	profiles map[cipher.PubKey]visorapi.Profile
	book     []contacts.Contact
}

func (v roomStub) GroupGet(string) (visorapi.GroupInfo, error) { return v.room, nil }
func (v roomStub) ContactsList() ([]contacts.Contact, error)   { return v.book, nil }
func (v roomStub) ProfileGet() (visorapi.Profile, error)       { return visorapi.Profile{}, nil }
func (v roomStub) ProfileFetch(pk cipher.PubKey) (visorapi.Profile, error) {
	if p, ok := v.profiles[pk]; ok {
		return p, nil
	}
	return visorapi.Profile{}, errors.New("unreachable")
}

// TestMentionPopNamesMembers checks the composer's member list, as its reload
// serves it, names each member and shows its picture once the profiles are in.
func TestMentionPopNamesMembers(t *testing.T) {
	me, _ := cipher.GenerateKeyPair()
	alice, _ := cipher.GenerateKeyPair()
	bob, _ := cipher.GenerateKeyPair()
	gone, _ := cipher.GenerateKeyPair()
	pic := "data:image/png;base64,iVBORw0KGgo="
	v := roomStub{
		room: visorapi.GroupInfo{ID: "g1", Name: "room", OwnerPK: alice, Members: []cipher.PubKey{me, alice, bob, gone}},
		profiles: map[cipher.PubKey]visorapi.Profile{
			alice: {Name: "Alice", Avatar: pic},
			bob:   {Name: "Bob from profile"},
		},
		book: []contacts.Contact{{Name: "Bobby", Keys: []cipher.PubKey{bob}}},
	}
	s := &Server{Host: &skychatStub{}}
	serve := func(op, form string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.Serve(w, httptest.NewRequest(http.MethodGet, "/x?"+form, nil), op, Target{PK: me.Hex(), Visor: v})
		return w
	}

	out := serve("gmention", "group=g1").Body.String()
	require.Contains(t, out, `data-mention-reload="visors/`+me.Hex()+`/chat/groups/mention?group=g1"`, "profiles still coming, so the list reloads")
	require.Contains(t, out, `<span class="tg-mention-name">Bobby</span>`, "a contact is named before any profile arrives")
	require.NotContains(t, out, "Alice")

	require.Eventually(t, func() bool {
		s.state.mu.Lock()
		defer s.state.mu.Unlock()
		_, a := s.state.profiles[alice.Hex()]
		_, g := s.state.profiles[gone.Hex()]
		return a && g
	}, 5*time.Second, 10*time.Millisecond)
	out = serve("gmention", "group=g1").Body.String()
	require.NotContains(t, out, "data-mention-reload", "every profile answered or failed")
	require.Contains(t, out, `<span class="tg-mention-name">Alice</span>`)
	require.Contains(t, out, `<span class="tg-mention-name">Bobby</span>`, "the contact name wins over the profile name")
	require.NotContains(t, out, "Bob from profile")
	require.Contains(t, out, "chat/avatar?pk="+alice.Hex())
	for _, pk := range []cipher.PubKey{alice, bob, gone} {
		require.Contains(t, out, `<span class="tg-mention-key mono">`+pk.Hex()+`</span>`, "each row shows the whole key")
	}
	require.NotContains(t, out, `data-mention-pick="{&#34;pk&#34;:&#34;`+me.Hex(), "this visor is not offered")
	require.Equal(t, 3, strings.Count(out, "data-mention-pick="))

	w := serve("avatar", "pk="+alice.Hex())
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "image/png", w.Header().Get("Content-Type"))
	w = serve("avatar", "pk="+gone.Hex())
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"), "a failed fetch is not cached by the browser")
}

// The web server catches a panic only in its own goroutine.
func TestAtOncePassesPanicsOn(t *testing.T) {
	ran := false
	require.PanicsWithValue(t, "broken", func() {
		atOnce(func() { panic("broken") }, func() { ran = true })
	})
	require.True(t, ran)
}
