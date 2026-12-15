package chatpage

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/contacts"
	"github.com/skycoin/skywire/pkg/visor/ui2"
)

// skychatStub is a Host whose skychat answers from a table, and records
// what was asked.
type skychatStub struct {
	answers map[string]any
	calls   []string
}

func (h *skychatStub) PageContext(*http.Request) context.Context {
	return ui2.With(context.Background(), ui2.Page{Lang: "en"}, ui2.NewCatalog(ui2.Translations()))
}

func (h *skychatStub) SkychatCall(_, method, path, query string, body any) ([]byte, int, error) {
	key := method + " " + path
	b, _ := json.Marshal(body) //nolint:errcheck
	h.calls = append(h.calls, key+" "+query+" "+string(b))
	a, ok := h.answers[key]
	if !ok {
		return nil, http.StatusNotFound, errors.New("skychat: 404 not found")
	}
	out, err := json.Marshal(a)
	return out, http.StatusOK, err
}

type contactsStub struct{ Visor }

func (contactsStub) ContactsList() ([]contacts.Contact, error) { return nil, nil }

func peersServe(t *testing.T, s *Server, method, op, form string) string {
	r := httptest.NewRequest(method, "/x?"+form, nil)
	if method == http.MethodPost {
		r = httptest.NewRequest(method, "/x", strings.NewReader(form))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	w := httptest.NewRecorder()
	s.Peers(w, r, op, Target{PK: "self", Visor: contactsStub{}})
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
	require.Contains(t, body, "not a public key")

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
