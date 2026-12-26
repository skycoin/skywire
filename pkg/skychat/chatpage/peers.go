// Package chatpage pkg/skychat/chatpage/peers.go c4-app-chat
package chatpage

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/contacts"
	skychataddr "github.com/skycoin/skywire/pkg/skychat/address"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// PeerRoutes are the panels about peers and rooms beyond the open chat:
// pairing, the call log, a peer link, a visor's room catalog, what an
// address names, and asking a sender for a file again.
var PeerRoutes = []Route{
	{http.MethodGet, "chat/pairs", "pairs"},
	{http.MethodPost, "chat/pairs", "pairs"},
	{http.MethodGet, "chat/pairs/news", "pairnews"},
	{http.MethodGet, "chat/calls", "calls"},
	{http.MethodGet, "chat/link", "link"},
	{http.MethodPost, "chat/link", "link"},
	{http.MethodGet, "chat/groups/catalog", "gcatalog"},
	{http.MethodGet, "chat/groups/resolve", "gresolve"},
	{http.MethodPost, "chat/request-file", "reqfile"},
}

// Peers serves a PeerRoutes op for the chat t.
func (s *Server) Peers(w http.ResponseWriter, r *http.Request, op string, t Target) {
	answerDeadline(w)
	switch op {
	case "pairs":
		if r.Method == http.MethodPost {
			w.Header().Set("HX-Trigger-After-Swap", "chat:pairs, chat:list")
		}
		s.render(w, r, ui2.ChatPairs(s.pairs(r, t)))
	case "pairnews":
		var invites []ui2.ChatPairInvite
		_, _ = s.skychatJSON(t, http.MethodGet, "pair/invites", "", nil, &invites) //nolint:errcheck
		s.render(w, r, ui2.ChatPairNews(t.PK, len(invites), false))
	case "calls":
		s.render(w, r, ui2.ChatCalls(s.calls(r, t)))
	case "link":
		s.render(w, r, ui2.ChatLinkState(s.link(r, t)))
	case "gcatalog":
		s.render(w, r, ui2.ChatCatalog(s.catalog(r, t)))
	case "gresolve":
		s.render(w, r, ui2.ChatResolve(s.resolve(r, t)))
	case "reqfile":
		body := map[string]string{"pk": r.FormValue("from"), "file_id": r.FormValue("file_id"), "file_name": r.FormValue("file_name")}
		if _, _, err := s.Host.SkychatCall(t.PK, http.MethodPost, "request-file", "", body); err != nil {
			s.render(w, r, ui2.Toast(s.errorText(r, err), true))
			return
		}
		s.render(w, r, ui2.Toast(s.text(r, "ui2.chat.file-requested"), false))
	default:
		http.NotFound(w, r)
	}
}

// skychatJSON reads skychat's path into v. It answers with the status too,
// so a caller can tell an endpoint skychat does not serve from a failure.
func (s *Server) skychatJSON(t Target, method, path, query string, body, v any) (int, error) {
	b, code, err := s.Host.SkychatCall(t.PK, method, path, query, body)
	if err != nil {
		return code, err
	}
	return code, json.Unmarshal(b, v)
}

// contactBookNames are the names the contact book gives to keys.
func contactBookNames(api Visor) map[string]string {
	out := map[string]string{}
	if all, err := api.ContactsList(); err == nil {
		for _, c := range all {
			for _, k := range c.Keys {
				if c.Name != "" && c.Name != k.Hex() {
					out[k.Hex()] = c.Name
				}
			}
		}
	}
	return out
}

// pairs runs a pairing action, then lists the pairings. Pairing lives in
// skychat (cmd/apps/skychat/commands/pairing.go): the invites and the
// control frames that answer them are its own.
func (s *Server) pairs(r *http.Request, t Target) ui2.ChatPanel {
	p := ui2.ChatPanel{PK: t.PK, Names: contactBookNames(t.Visor)}
	if r.Method == http.MethodPost {
		_, peer, err := pkFieldParse(r.FormValue("peer"))
		if err != nil {
			p.Err = s.errorText(r, err)
		} else {
			switch r.FormValue("action") {
			case "add":
				_, _, err = s.Host.SkychatCall(t.PK, http.MethodPost, "pair", "", map[string]string{"peer_pk": peer})
			case "remove":
				_, _, err = s.Host.SkychatCall(t.PK, http.MethodDelete, "pair/"+peer, "", nil)
			case "accept", "decline":
				_, _, err = s.Host.SkychatCall(t.PK, http.MethodPost, "pair/invites/"+peer+"/"+r.FormValue("action"), "", nil)
			default:
				err = errUnknownAction
			}
			if err != nil {
				p.Err = s.errorText(r, err)
				return p
			}
			if a := r.FormValue("action"); a == "add" || a == "accept" {
				s.contactPaired(t.Visor, peer)
			}
		}
	}
	if code, err := s.skychatJSON(t, http.MethodGet, "pair", "", nil, &p.Pairs); err != nil {
		p.Err = s.pairingOff(r, code, err)
		return p
	}
	_, _ = s.skychatJSON(t, http.MethodGet, "pair/invites", "", nil, &p.Invites) //nolint:errcheck
	sort.Slice(p.Pairs, func(i, j int) bool { return p.Pairs[i].EstablishedAt.After(p.Pairs[j].EstablishedAt) })
	return p
}

// pairsLive are the pairings of visorPK that are not ended, nil on a skychat
// without pairing.
func (s *Server) pairsLive(visorPK string) map[string]ui2.ChatPair {
	b, _, err := s.Host.SkychatCall(visorPK, http.MethodGet, "pair", "", nil)
	if err != nil {
		return nil
	}
	var pairs []ui2.ChatPair
	if json.Unmarshal(b, &pairs) != nil {
		return nil
	}
	live := make(map[string]ui2.ChatPair, len(pairs))
	for _, p := range pairs {
		if p.Status != "revoked" {
			live[p.Peer] = p
		}
	}
	return live
}

// contactPaired adds a paired peer to the contacts, named by its profile or
// else its key. A profile may take a while, so it runs in the background.
func (s *Server) contactPaired(api Visor, peer string) {
	var pk cipher.PubKey
	if pk.Set(peer) != nil || s.contactsAll(api, nil, nil)[peer] {
		return
	}
	go func() {
		name := peer
		if p, ok := s.state.profile(api, pk); ok && strings.TrimSpace(p.Name) != "" {
			name = strings.TrimSpace(p.Name)
		}
		_ = contactName(api, pk, name) //nolint:errcheck // the panel offers no place for it
	}()
}

// contactName names the contact that holds pk, and adds one if there is none.
func contactName(api Visor, pk cipher.PubKey, name string) error {
	c := contacts.Contact{Keys: []cipher.PubKey{pk}}
	if all, err := api.ContactsList(); err == nil {
		if i := slices.IndexFunc(all, func(o contacts.Contact) bool { return o.OwnsKey(pk) }); i >= 0 {
			c = all[i]
		}
	}
	c.Name = name
	_, err := api.ContactsPut(c)
	return err
}

// contactRemove takes pk off its contacts. One left with no key, mail or
// payment address is deleted, as in contacts.Store.KeyForget.
func contactRemove(api Visor, pk cipher.PubKey) error {
	all, err := api.ContactsList()
	if err != nil {
		return err
	}
	for _, c := range all {
		if !c.OwnsKey(pk) {
			continue
		}
		c.Keys = slices.DeleteFunc(slices.Clone(c.Keys), func(k cipher.PubKey) bool { return k == pk })
		if len(c.Keys)+len(c.Mail)+len(c.Payments) == 0 {
			err = api.ContactsDelete(c.UID)
		} else {
			_, err = api.ContactsPut(c)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// pairingOff is why pairing is not there. Skychat serves /pair only with a
// visor and --pair-enable (404 without), and refuses it while the visor RPC
// is down (503).
func (s *Server) pairingOff(r *http.Request, code int, err error) string {
	if code == http.StatusNotFound || code == http.StatusServiceUnavailable {
		return s.text(r, "ui2.chat.pairs-off")
	}
	return s.errorText(r, err)
}

// calls is skychat's call log.
func (s *Server) calls(r *http.Request, t Target) ui2.ChatPanel {
	p := ui2.ChatPanel{PK: t.PK, Names: contactBookNames(t.Visor)}
	if _, err := s.skychatJSON(t, http.MethodGet, "calls", "", nil, &p.Calls); err != nil {
		p.Err = s.errorText(r, err)
	}
	return p
}

// link reads how skychat reaches the peer, and starts a dial when nothing
// is known yet or the operator asks again, as the old page did.
func (s *Server) link(r *http.Request, t Target) ui2.ChatLink {
	l := ui2.ChatLink{PK: t.PK, Peer: r.FormValue("peer")}
	var pk cipher.PubKey
	if pk.Set(l.Peer) != nil {
		l.Off = true
		return l
	}
	dial := func() error {
		_, err := s.skychatJSON(t, http.MethodPost, "link", "", map[string]string{"pk": l.Peer, "network": "auto"}, &l)
		return err
	}
	if r.Method == http.MethodPost {
		if dial() != nil {
			l.Off = true
		}
		return l
	}
	if _, err := s.skychatJSON(t, http.MethodGet, "link", "pk="+url.QueryEscape(l.Peer), nil, &l); err != nil {
		l.Off = true
		return l
	}
	if !l.Ready && !l.Connecting && l.Err == "" && dial() != nil {
		l.Off = true
	}
	return l
}

// catalog lists the rooms a visor publishes: the one the form names, by key
// or skychat:// address, or this visor when it names none.
func (s *Server) catalog(r *http.Request, t Target) ui2.ChatPanel {
	p := ui2.ChatPanel{PK: t.PK, Host: strings.TrimSpace(r.FormValue("host"))}
	var host cipher.PubKey
	if p.Host != "" {
		if a, err := skychataddr.Parse(p.Host); err == nil {
			host = a.PK
		} else if err := host.Set(p.Host); err != nil {
			p.Err = s.text(r, "ui2.chat.bad-key")
			return p
		}
	}
	entries, _, err := t.Visor.GroupCatalog(host)
	if err != nil {
		p.Err = s.errorText(r, err)
		return p
	}
	p.Catalog = entries
	return p
}

// resolve says what the join dialog's address names. A half typed address
// says nothing rather than an error.
func (s *Server) resolve(r *http.Request, t Target) ui2.ChatResolved {
	v := ui2.ChatResolved{PK: t.PK}
	addr := pkFieldClean(r.FormValue("invite"))
	if addr == "" {
		return v
	}
	if res, err := t.Visor.GroupResolve(visorapi.GroupResolveArgs{Address: addr}); err == nil {
		v.Result = &res
	}
	return v
}

// presence is whether each peer of the list answered skychat's last probe,
// and nil when skychat probes no one (it does so only with a visor and
// --pair-enable). Posting the list also sets what skychat watches.
func (s *Server) presence(t Target, c ui2.Chat) map[string]bool {
	var pks []string
	for _, row := range c.PeerRows() {
		pks = append(pks, row.ID)
	}
	if c.Peer != "" && !slices.Contains(pks, c.Peer) {
		pks = append(pks, c.Peer)
	}
	if len(pks) == 0 {
		return nil
	}
	var snap struct {
		Peers map[string]struct {
			Online bool `json:"online"`
		} `json:"peers"`
	}
	if _, err := s.skychatJSON(t, http.MethodPost, "presence", "", map[string]any{"pks": pks}, &snap); err != nil {
		return nil
	}
	out := make(map[string]bool, len(snap.Peers))
	for pk, p := range snap.Peers {
		out[pk] = p.Online
	}
	return out
}
