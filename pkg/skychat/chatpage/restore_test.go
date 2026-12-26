// Package chatpage pkg/skychat/chatpage/restore_test.go c4-app-chat
package chatpage

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/contacts"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// roomlessStub is contactsStub on a visor with no rooms.
type roomlessStub struct {
	contactsStub
	banned *[]string
}

func newRoomlessStub(cs ...contacts.Contact) roomlessStub {
	return roomlessStub{contactsStub: newContactsStub(cs...), banned: &[]string{}}
}

func (roomlessStub) GroupList() ([]visorapi.GroupInfo, error) { return nil, nil }
func (roomlessStub) GroupPoll(time.Time) ([]visorapi.GroupMessage, error) {
	return nil, nil
}
func (roomlessStub) ProfileGet() (visorapi.Profile, error) {
	return visorapi.Profile{}, errors.New("no profile")
}
func (c roomlessStub) ContactsDelete(uid string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	*c.book = slices.DeleteFunc(*c.book, func(o contacts.Contact) bool { return o.UID == uid })
	return nil
}
func (c roomlessStub) GroupBanMember(id string, pk cipher.PubKey) (visorapi.GroupInfo, error) {
	*c.banned = append(*c.banned, "ban "+id+" "+pk.Hex())
	return visorapi.GroupInfo{}, nil
}
func (c roomlessStub) GroupUnbanMember(id string, pk cipher.PubKey) (visorapi.GroupInfo, error) {
	*c.banned = append(*c.banned, "unban "+id+" "+pk.Hex())
	return visorapi.GroupInfo{}, nil
}

func pageServe(s *Server, self string, v Visor, op string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	s.Serve(w, r, op, Target{PK: self, Visor: v})
	return w
}

func TestSendFailedKeepsTheText(t *testing.T) {
	self, _ := cipher.GenerateKeyPair()
	peer, _ := cipher.GenerateKeyPair()
	h := &skychatStub{answers: map[string]any{"GET history": []any{}}}
	s := &Server{Host: h}
	form := url.Values{"to": {peer.Hex()}, "message": {"hello"}}
	w := pageServe(s, self.Hex(), newRoomlessStub(), "send", form)
	require.Equal(t, "1", w.Header().Get(failedHeader))
	require.Contains(t, w.Body.String(), "404 not found")

	h.answers["POST message"] = map[string]any{"ok": true}
	w = pageServe(s, self.Hex(), newRoomlessStub(), "send", form)
	require.Empty(t, w.Header().Get(failedHeader))
}

func TestSavedMessagesStayOnTheVisor(t *testing.T) {
	self, _ := cipher.GenerateKeyPair()
	peer, _ := cipher.GenerateKeyPair()
	h := &skychatStub{answers: map[string]any{
		"GET history":  []ui2.ChatMsg{{Peer: self.Hex(), Outgoing: true, ID: "n1", Text: "a note", TS: time.Unix(5, 0)}},
		"POST message": map[string]any{"ok": true},
	}}
	s := &Server{Host: h}
	w := pageServe(s, self.Hex(), newRoomlessStub(), "send", url.Values{"to": {self.Hex()}, "message": {"x"}})
	require.Contains(t, w.Body.String(), "a note")
	require.Contains(t, w.Body.String(), "Saved Messages")
	require.NotContains(t, w.Body.String(), "data-tick")
	require.Contains(t, h.calls[0], `"network":"local"`)

	h.calls = nil
	pageServe(s, self.Hex(), newRoomlessStub(), "forward", url.Values{"kind": {"dm"}, "to": {self.Hex()}, "text": {"x"}, "stay": {"1"}})
	require.Contains(t, h.calls[0], `"network":"local"`)
	h.calls = nil
	w = pageServe(s, self.Hex(), newRoomlessStub(), "forward", url.Values{"kind": {"dm"}, "to": {peer.Hex()}, "text": {"x"}})
	require.Contains(t, h.calls[0], `"network":"auto"`)
	require.NotEmpty(t, w.Header().Get("HX-Redirect"))
}

// quietStub answers the shared history without the quiet peer's older messages.
type quietStub struct {
	skychatStub
	shared, own []ui2.ChatMsg
}

func (h *quietStub) SkychatCall(pk, method, path, query string, body any) ([]byte, int, error) {
	if path != "history" {
		return h.skychatStub.SkychatCall(pk, method, path, query, body)
	}
	ms := h.shared
	if strings.Contains(query, "peer=0") {
		ms = h.own
	}
	b, err := json.Marshal(ms)
	return b, http.StatusOK, err
}

func TestQuietPeerShowsItsOwnHistory(t *testing.T) {
	quiet, _ := cipher.GenerateKeyPair()
	busy, _ := cipher.GenerateKeyPair()
	old := ui2.ChatMsg{Peer: quiet.Hex(), ID: "q1", Text: "older", TS: time.Unix(1, 0)}
	last := ui2.ChatMsg{Peer: quiet.Hex(), ID: "q2", Text: "newest", TS: time.Unix(2, 0)}
	h := &quietStub{shared: []ui2.ChatMsg{last, {Peer: busy.Hex(), ID: "b", Text: "busy", TS: time.Unix(9, 0)}}, own: []ui2.ChatMsg{old, last}}
	s := &Server{Host: h}
	c := s.direct(newContactsStub(), ui2.Chat{PK: "self", Mode: "dm", Peer: quiet.Hex()})
	require.Equal(t, []string{busy.Hex(), quiet.Hex()}, c.Peers)
	require.Len(t, c.Msgs, 2)
	require.Equal(t, "older", c.Msgs[0].Text)
}

func TestContactRemove(t *testing.T) {
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	v := newRoomlessStub(
		contacts.Contact{UID: "1", Name: "one", Keys: []cipher.PubKey{a}},
		contacts.Contact{UID: "2", Name: "two", Keys: []cipher.PubKey{a, b}},
		contacts.Contact{UID: "3", Name: "mail", Keys: []cipher.PubKey{a}, Mail: []string{"x@example.com"}})
	require.NoError(t, contactRemove(v, a))
	all, _ := v.ContactsList() //nolint:errcheck
	require.Len(t, all, 2)
	for _, c := range all {
		require.False(t, c.OwnsKey(a))
	}
}

func TestModerateBan(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	v := newRoomlessStub()
	require.NoError(t, moderate(v, "g", pk, "ban"))
	require.NoError(t, moderate(v, "g", pk, "unban"))
	require.Equal(t, []string{"ban g " + pk.Hex(), "unban g " + pk.Hex()}, *v.banned)
}

// slowStub is a skychat that takes a while to answer a message.
type slowStub struct{ skychatStub }

func (h *slowStub) SkychatCall(pk, method, path, query string, body any) ([]byte, int, error) {
	if path == "message" {
		time.Sleep(300 * time.Millisecond)
		return nil, http.StatusBadRequest, errors.New("peer not reachable")
	}
	return h.skychatStub.SkychatCall(pk, method, path, query, body)
}

func TestSlowSendAnswersPastWriteTimeout(t *testing.T) {
	self, _ := cipher.GenerateKeyPair()
	peer, _ := cipher.GenerateKeyPair()
	s := &Server{Host: &slowStub{}}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.Serve(w, r, "send", Target{PK: self.Hex(), Visor: newRoomlessStub()})
	}))
	srv.Config.WriteTimeout = 100 * time.Millisecond
	srv.Start()
	defer srv.Close()
	resp, err := http.PostForm(srv.URL, url.Values{"to": {peer.Hex()}, "message": {"x"}}) //nolint:noctx
	require.NoError(t, err)
	defer resp.Body.Close() //nolint:errcheck
	require.Equal(t, "1", resp.Header.Get(failedHeader))
}
