package chatpage

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/contacts"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// skychatStub is a Host whose skychat answers from a table, and records
// what was asked.
type skychatStub struct {
	answers map[string]any
	mu      sync.Mutex
	calls   []string
}

func (h *skychatStub) PageContext(*http.Request) context.Context {
	return ui2.With(context.Background(), ui2.Page{Lang: "en"}, ui2.NewCatalog(ui2.Translations()))
}

func (h *skychatStub) SkychatCall(_, method, path, query string, body any) ([]byte, int, error) {
	key := method + " " + path
	b, _ := json.Marshal(body) //nolint:errcheck
	h.mu.Lock()
	h.calls = append(h.calls, key+" "+query+" "+string(b))
	h.mu.Unlock()
	a, ok := h.answers[key]
	if !ok {
		return nil, http.StatusNotFound, errors.New("skychat: 404 not found")
	}
	out, err := json.Marshal(a)
	return out, http.StatusOK, err
}

// contactsStub is a visor with a contact book and no profiles.
type contactsStub struct {
	Visor
	mu   *sync.Mutex
	book *[]contacts.Contact
}

func newContactsStub(cs ...contacts.Contact) contactsStub {
	return contactsStub{mu: &sync.Mutex{}, book: &cs}
}

func (c contactsStub) ContactsList() ([]contacts.Contact, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(*c.book), nil
}

func (c contactsStub) ContactsPut(n contacts.Contact) (*contacts.Contact, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	*c.book = append(slices.DeleteFunc(*c.book, func(o contacts.Contact) bool { return o.UID == n.UID }), n)
	return &n, nil
}

func (contactsStub) ProfileFetch(cipher.PubKey) (visorapi.Profile, error) {
	return visorapi.Profile{}, errors.New("no profile")
}

func peersServe(t *testing.T, s *Server, method, op, form string) string {
	return peersServeFor(t, s, newContactsStub(), method, op, form)
}

func peersServeFor(t *testing.T, s *Server, v Visor, method, op, form string) string {
	r := httptest.NewRequest(method, "/x?"+form, nil)
	if method == http.MethodPost {
		r = httptest.NewRequest(method, "/x", strings.NewReader(form))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	w := httptest.NewRecorder()
	s.Peers(w, r, op, Target{PK: "self", Visor: v})
	require.Equal(t, http.StatusOK, w.Code)
	return w.Body.String()
}

func TestPeersPairs(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	h := &skychatStub{answers: map[string]any{
		"GET pair":         []ui2.ChatPair{{Peer: pk.Hex(), Status: "active"}},
		"GET pair/invites": []ui2.ChatPairInvite{},
		"POST pair":        map[string]string{},
	}}
	s := &Server{Host: h}
	body := peersServe(t, s, http.MethodGet, "pairs", "")
	require.Contains(t, body, pk.Hex())

	peersServe(t, s, http.MethodPost, "pairs", url.Values{"action": {"add"}, "peer": {pk.Hex()}}.Encode())
	require.Contains(t, strings.Join(h.calls, "\n"), `POST pair  {"peer_pk":"`+pk.Hex()+`"}`)

	body = peersServe(t, s, http.MethodPost, "pairs", url.Values{"action": {"add"}, "peer": {"nope"}}.Encode())
	require.Contains(t, body, "this one has 4.")

	off := &Server{Host: &skychatStub{}}
	require.Contains(t, peersServe(t, off, http.MethodGet, "pairs", ""), "--pair-enable", "a skychat without pairing says so")
}

func TestPeersLinkDialsOnce(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	h := &skychatStub{answers: map[string]any{
		"GET link":  map[string]any{},
		"POST link": map[string]any{"connecting": true},
	}}
	s := &Server{Host: h}
	body := peersServe(t, s, http.MethodGet, "link", "peer="+pk.Hex())
	require.Contains(t, body, "every 2s")
	require.Len(t, h.calls, 2, "an idle link is dialed")

	h.answers["GET link"] = map[string]any{"ready": true, "network": "dmsg"}
	body = peersServe(t, s, http.MethodGet, "link", "peer="+pk.Hex())
	require.Contains(t, body, "dmsg")
	require.Len(t, h.calls, 3, "a ready link is only read")

	body = peersServe(t, &Server{Host: &skychatStub{}}, http.MethodGet, "link", "peer="+pk.Hex())
	require.Contains(t, body, "hidden", "a skychat without /link shows nothing")
}

func TestPeersPresence(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	h := &skychatStub{answers: map[string]any{
		"POST presence": map[string]any{"peers": map[string]any{pk.Hex(): map[string]any{"online": true}}},
	}}
	s := &Server{Host: h}
	c := ui2.Chat{PK: "self", Peers: []string{pk.Hex()}}
	require.Equal(t, map[string]bool{pk.Hex(): true}, s.presence(Target{PK: "self"}, c))
	require.Nil(t, (&Server{Host: &skychatStub{}}).presence(Target{PK: "self"}, c))

	open := ui2.Chat{PK: "self", Peer: pk.Hex()}
	require.Equal(t, map[string]bool{pk.Hex(): true}, s.presence(Target{PK: "self"}, open))
}

func TestPeersPairAddsContactOnce(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	known, _ := cipher.GenerateKeyPair()
	h := &skychatStub{answers: map[string]any{"GET pair": []ui2.ChatPair{}, "POST pair": map[string]string{}}}
	s, v := &Server{Host: h}, newContactsStub(contacts.Contact{UID: "k", Name: "Known", Keys: []cipher.PubKey{known}})
	for _, p := range []cipher.PubKey{known, pk} {
		peersServeFor(t, s, v, http.MethodPost, "pairs", url.Values{"action": {"add"}, "peer": {p.Hex()}}.Encode())
	}
	require.Eventually(t, func() bool {
		all, _ := v.ContactsList() //nolint:errcheck
		return len(all) == 2
	}, 5*time.Second, 5*time.Millisecond)
	all, _ := v.ContactsList() //nolint:errcheck
	require.Equal(t, "Known", all[0].Name)
	require.Equal(t, pk.Hex(), all[1].Name)
	names, book := s.names(v, nil)
	require.True(t, book[pk.Hex()])
	require.NotContains(t, names, pk.Hex(), "a contact named by its key has no name to show")

	require.NoError(t, contactName(v, pk, "Alice"))
	all, _ = v.ContactsList() //nolint:errcheck
	require.Len(t, all, 2, "naming a contact again must not add a second one")
}

func TestPairedPeersInTheList(t *testing.T) {
	quiet, _ := cipher.GenerateKeyPair()
	asked, _ := cipher.GenerateKeyPair()
	ended, _ := cipher.GenerateKeyPair()
	h := &skychatStub{answers: map[string]any{
		"GET history": []any{},
		"GET pair": []ui2.ChatPair{
			{Peer: quiet.Hex(), Status: "active", EstablishedAt: time.Unix(1, 0)},
			{Peer: asked.Hex(), Status: "pending", EstablishedAt: time.Unix(2, 0)},
			{Peer: ended.Hex(), Status: "revoked"},
		},
	}}
	s := &Server{Host: h}
	c := s.direct(newContactsStub(), ui2.Chat{PK: "self", Mode: "dm"})
	require.Equal(t, []string{asked.Hex(), quiet.Hex()}, c.Peers)
	rows := c.ListRows()
	require.Equal(t, "pending", rows[0].Pair)
	require.Equal(t, "active", rows[1].Pair)

	c.Peer = quiet.Hex()
	require.True(t, c.Paired())
	c.Peer = asked.Hex()
	require.False(t, c.Paired())
}

func TestSendDirectOverThePair(t *testing.T) {
	peer, _ := cipher.GenerateKeyPair()
	send := "POST pair/" + peer.Hex() + "/message"
	h := &skychatStub{answers: map[string]any{
		send:          map[string]string{},
		"GET history": []ui2.ChatMsg{{Peer: peer.Hex(), From: peer.Hex(), ID: "m1", Text: "question", TS: time.Unix(5, 0).UTC(), Pair: true}},
	}}
	s := &Server{Host: h}
	c := ui2.Chat{PK: "self", Peer: peer.Hex()}
	require.NoError(t, s.sendDirect(newContactsStub(), c, "hi", "", "cxo"))
	require.Equal(t, send+`  {"text":"hi"}`, h.calls[0])
	require.NoError(t, s.sendDirect(newContactsStub(), c, "answer", "m1", "cxo"))
	last := h.calls[len(h.calls)-1]
	require.Contains(t, last, "skychat_reply")
	require.Contains(t, last, "question")
	require.Error(t, s.sendDirect(newContactsStub(), c, "answer", "unknown", "cxo"))
}
