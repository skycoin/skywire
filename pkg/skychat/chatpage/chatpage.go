// Package chatpage pkg/skychat/chatpage/chatpage.go c3-vis-core
//
// Package chatpage serves the skychat web page from the pkg/visor/ui2 chat templates, both
// as the hypervisor's Chat tab and from the skychat app, with or without a visor.
package chatpage

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	skychataddr "github.com/skycoin/skywire/pkg/skychat/address"
	skychatgroup "github.com/skycoin/skywire/pkg/skychat/group"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// Host is the program serving the page: the hypervisor or skychat.
type Host interface {
	// PageContext is the request context carrying the ui2.Page settings.
	PageContext(r *http.Request) context.Context
	// SkychatCall runs one request against the skychat HTTP API of the
	// visor visorPK. An error answer comes back as an error.
	SkychatCall(visorPK, method, path, query string, body any) ([]byte, int, error)
}

// Target is the chat a request opens: the visor's key, the Visor to reach it
// through, and whether its calls play on this machine.
type Target struct {
	PK    string
	Visor Visor
	Voice bool
}

// Server serves the page for one Host.
type Server struct {
	Host  Host
	state pageState
}

// Route is one URL of the page, under visors/<pk>/. Op names the action.
type Route struct {
	Method string
	Path   string
	Op     string
}

// Routes are the page's URLs. The voice strip's are VoiceRoutes.
var Routes = []Route{
	{http.MethodGet, "chat", ""},
	{http.MethodGet, "chat/log", "log"},
	{http.MethodGet, "chat/list", "list"},
	{http.MethodGet, "chat/avatar", "avatar"},
	{http.MethodPost, "chat/send", "send"},
	{http.MethodPost, "chat/delete", "delete"},
	{http.MethodGet, "chat/groups/log", "glog"},
	{http.MethodPost, "chat/groups/send", "gsend"},
	{http.MethodPost, "chat/groups/create", "gcreate"},
	{http.MethodPost, "chat/groups/join", "gjoin"},
	{http.MethodGet, "chat/groups/info", "ginfo"},
	{http.MethodGet, "chat/groups/mention", "gmention"},
	{http.MethodGet, "chat/groups/invite", "ginvite"},
	{http.MethodPost, "chat/groups/add-member", "gadd"},
	{http.MethodPost, "chat/groups/member", "gmember"},
	{http.MethodPost, "chat/groups/request", "grequest"},
	{http.MethodPost, "chat/groups/ask-again", "gask"},
	{http.MethodPost, "chat/groups/leave", "gleave"},
	{http.MethodPost, "chat/groups/delete", "gdelete"},
	{http.MethodPost, "chat/groups/forget", "gforget"},
	{http.MethodPost, "chat/forget", "forget"},
	{http.MethodPost, "chat/forget-message", "forgetmsg"},
	{http.MethodGet, "chat/search", "search"},
	{http.MethodPost, "chat/privacy", "privacy"},
	{http.MethodPost, "chat/profile", "profile"},
	{http.MethodPost, "chat/contact", "contact"},
	{http.MethodPost, "chat/groups/unsend", "gunsend"},
	{http.MethodPost, "chat/groups/remove", "gremove"},
	{http.MethodPost, "chat/groups/settings", "gsettings"},
	{http.MethodPost, "chat/groups/pin", "gpin"},
	{http.MethodGet, "chat/groups/permissions", "gperms"},
	{http.MethodPost, "chat/groups/permissions", "gperms"},
	{http.MethodPost, "chat/password", "password"},
	{http.MethodPost, "chat/notify", "notify"},
	{http.MethodPost, "chat/pin", "pin"},
	{http.MethodGet, "chat/info", "info"},
	{http.MethodPost, "chat/forward", "forward"},
	{http.MethodPost, "chat/scan", "scan"},
}

// Unavailable renders the page saying why the chat of pk cannot be shown.
func (s *Server) Unavailable(w http.ResponseWriter, r *http.Request, pk, why string) {
	s.render(w, r, ui2.ChatPage(ui2.Chat{PK: pk, Unavailable: why}))
}

// Avatar serves a peer's profile picture, or 404 when it has none.
func (s *Server) Avatar(w http.ResponseWriter, r *http.Request, t Target) {
	var pk cipher.PubKey
	if pk.Set(r.FormValue("pk")) != nil {
		http.NotFound(w, r)
		return
	}
	p, ok := s.state.profile(t.Visor, pk)
	mime, data, found := DataURI(p.Avatar)
	// A failed fetch is retried soon (profileRetry), so the browser must
	// not keep its 404 for long.
	if ok {
		w.Header().Set("Cache-Control", "private, max-age=600")
	} else {
		w.Header().Set("Cache-Control", "no-store")
	}
	if !ok || !found {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", mime)
	_, _ = w.Write(data) //nolint:errcheck,gosec
}

// names are the names the contact book and the cached profiles give to
// keys, and the keys the contact book names. The contact book wins.
func (s *Server) names(api Visor, pks []string) (map[string]string, map[string]bool) {
	names, book := map[string]string{}, map[string]bool{}
	for _, pk := range pks {
		if n := s.state.profileName(pk); n != "" {
			names[pk] = n
		}
	}
	if all, err := api.ContactsList(); err == nil {
		for _, c := range all {
			for _, k := range c.Keys {
				if c.Name != "" {
					book[k.Hex()] = true
				}
				if c.Name != "" && c.Name != k.Hex() {
					names[k.Hex()] = c.Name
				}
			}
		}
	}
	return names, book
}

// direct fills the direct message view.
func (s *Server) direct(api Visor, c ui2.Chat) ui2.Chat {
	c.History = true
	var b []byte
	var code int
	var err error
	var ms, own []ui2.ChatMsg
	atOnce(
		func() {
			b, code, err = s.Host.SkychatCall(c.PK, http.MethodGet, "history", "limit=500&every_peer=1", nil)
		},
		func() { own = s.peerHistory(c.PK, c.Peer) },
		func() { c.Pairs = s.pairsLive(c.PK) },
		func() { c.Notify = s.notify(c.PK) },
		func() { c.Privacy = s.privacy(c.PK) },
	)
	var gone UnavailableError
	switch {
	case code == http.StatusServiceUnavailable:
		c.History = false
	case errors.As(err, &gone):
		c.Unavailable = err.Error()
	case err != nil:
		c.Err = err.Error()
	default:
		if ms, err = ui2.ParseChatHistory(b); err != nil {
			c.Err = err.Error()
		}
	}
	if own != nil && c.History {
		ms = peerHistoryMerge(c.Peer, ms, own)
	}
	c = ui2.ChatOf(c, ms)
	c.Names, c.Contacts = s.names(api, c.Peers)
	return c
}

// atOnce runs calls side by side and waits for all of them. A remote visor
// answers each one only after a round trip. A panic is passed on to the caller.
func atOnce(calls ...func()) {
	var wg sync.WaitGroup
	panics := make(chan any, len(calls))
	for _, call := range calls {
		wg.Go(func() {
			defer func() {
				if p := recover(); p != nil {
					panics <- p
				}
			}()
			call()
		})
	}
	wg.Wait()
	select {
	case p := <-panics:
		panic(p)
	default:
	}
}

// peerHistory is the newest 500 messages with the open peer, nil without one.
func (s *Server) peerHistory(visorPK, peer string) []ui2.ChatMsg {
	if peer == "" {
		return nil
	}
	b, _, err := s.Host.SkychatCall(visorPK, http.MethodGet, "history", "limit=500&peer="+peer, nil)
	if err != nil {
		return nil
	}
	own, err := ui2.ParseChatHistory(b)
	if err != nil {
		return nil
	}
	return own
}

// peerHistoryMerge is ms with the messages of peer taken from own, as busier chats
// push them out of the shared list.
func peerHistoryMerge(peer string, ms, own []ui2.ChatMsg) []ui2.ChatMsg {
	all := make([]ui2.ChatMsg, 0, len(ms)+len(own))
	for _, m := range ms {
		if m.Peer != peer {
			all = append(all, m)
		}
	}
	for _, m := range own {
		if m.Peer == peer {
			all = append(all, m)
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].TS.Before(all[j].TS) })
	return all
}

// savedNetwork is the /message network that stores a message without sending it.
const savedNetwork = "local"

// sendDirect sends text to the open peer over network, as a reply to the
// message with id replyTo if that is set.
func (s *Server) sendDirect(api Visor, c ui2.Chat, text, replyTo, network string) error {
	if c.Saved() {
		network = savedNetwork
	}
	switch network {
	case savedNetwork:
	case "skynet", "dmsg":
	case "cxo":
		if replyTo != "" {
			var err error
			if text, err = pairReply(s.direct(api, c), text, replyTo); err != nil {
				return err
			}
		}
		_, _, err := s.Host.SkychatCall(c.PK, http.MethodPost, "pair/"+c.Peer+"/message", "", map[string]string{"text": text})
		return err
	default:
		network = "auto"
	}
	body := map[string]any{"recipient": c.Peer, "message": text, "network": network, "receipts": true}
	if replyTo != "" {
		body["reply_to"] = replyTo
	}
	_, _, err := s.Host.SkychatCall(c.PK, http.MethodPost, "message", "", body)
	return err
}

// pairReply is text as a reply to the message with id replyTo in c.
func pairReply(c ui2.Chat, text, replyTo string) (string, error) {
	for _, m := range c.Msgs {
		if m.ID == replyTo {
			sender := c.Peer
			if m.Outgoing {
				sender = c.PK
			}
			return ui2.PairReplyBody(text, m, sender)
		}
	}
	return "", ui2.ErrBadReplyReference
}

// read sends the read receipts of the open conversation's inbound messages.
func (s *Server) read(c ui2.Chat) {
	if c.Peer == "" {
		return
	}
	ids := s.state.unread(c.Msgs)
	if len(ids) == 0 {
		return
	}
	go func() {
		_, _, _ = s.Host.SkychatCall(c.PK, http.MethodPost, "read-receipt", "", map[string]any{"pk": c.Peer, "ids": ids}) //nolint:errcheck
	}()
}

// rooms fills the room view for the selected room.
func (s *Server) rooms(api Visor, c ui2.Chat, group string) ui2.Chat {
	var gs []visorapi.GroupInfo
	var ms []visorapi.GroupMessage
	var err, pollErr error
	atOnce(
		func() { c.Notify = s.notify(c.PK) },
		func() { gs, err = api.GroupList() },
		func() { ms, pollErr = api.GroupPoll(time.Time{}) },
	)
	if err != nil {
		c.Err = err.Error()
		return c
	}
	c.Groups = gs
	for i := range gs {
		if gs[i].ID == group {
			c.Group = &gs[i]
		}
	}
	// The full record of the open room: the list leaves out its pins.
	if c.Group != nil {
		if g, gerr := api.GroupGet(group); gerr == nil {
			c.Group = &g
		}
	}
	if pollErr != nil {
		c.Err = pollErr.Error()
		return c
	}
	c.AllGMsgs = ms
	var pks []string
	for _, m := range ms {
		pks = append(pks, m.SenderPK.Hex())
		if c.Group != nil && m.GroupID == group {
			c.GMsgs = append(c.GMsgs, m)
		}
	}
	if c.Group != nil {
		c.GMsgs = GroupMsgsWithHistory(api, group, c.GMsgs)
		for _, m := range c.GMsgs {
			pks = append(pks, m.SenderPK.Hex())
		}
	}
	return s.roomNames(api, c, pks)
}

// roomNames names the senders pks and the open room's members, and starts
// fetching the profiles of the members still unnamed.
func (s *Server) roomNames(api Visor, c ui2.Chat, pks []string) ui2.Chat {
	var members []string
	if c.Group != nil {
		for _, m := range c.Group.Members {
			members = append(members, m.Hex())
		}
	}
	pks = append(pks, members...)
	c.Names, c.Contacts = s.names(api, pks)
	if _, ok := c.Names[c.PK]; !ok {
		if p, err := api.ProfileGet(); err == nil && p.Name != "" {
			c.Names[c.PK] = p.Name
		}
	}
	var others []string
	for _, m := range members {
		if _, ok := c.Names[m]; !ok && m != c.PK {
			others = append(others, m)
		}
	}
	c.NamesPending = s.state.profilesFetch(api, others)
	return c
}

// load fills the list with direct chats and rooms, and the open thread. Only the open
// mode's errors show, so a visor with rooms off still reads direct chats cleanly.
func (s *Server) load(api Visor, c ui2.Chat, group string) ui2.Chat {
	var direct, rooms ui2.Chat
	var pins []string
	atOnce(
		func() { direct = s.direct(api, c) },
		func() { rooms = s.rooms(api, c, group) },
		func() { pins = s.pins(c.PK) },
	)
	c = direct
	dmNames, dmErr := c.Names, c.Err
	c.Err, c.Pins = rooms.Err, pins
	c.Groups, c.Group, c.GMsgs, c.AllGMsgs = rooms.Groups, rooms.Group, rooms.GMsgs, rooms.AllGMsgs
	c.Names, c.Contacts, c.NamesPending = rooms.Names, rooms.Contacts, rooms.NamesPending
	if c.Names == nil {
		c.Names = map[string]string{}
	}
	for k, v := range dmNames {
		if _, ok := c.Names[k]; !ok {
			c.Names[k] = v
		}
	}
	if c.Contacts == nil {
		c.Contacts = map[string]bool{}
	}
	if c.Mode != "groups" {
		c.Err = dmErr
	}
	return c
}

// pins reads the pinned chats from skychat's /pins, nil on a skychat
// without them.
func (s *Server) pins(visorPK string) []string {
	b, _, err := s.Host.SkychatCall(visorPK, http.MethodGet, "pins", "", nil)
	if err != nil {
		return nil
	}
	var st struct {
		Pinned []string `json:"pinned"`
	}
	if json.Unmarshal(b, &st) != nil {
		return nil
	}
	if st.Pinned == nil {
		st.Pinned = []string{}
	}
	return st.Pinned
}

// roomInfo fills the room panel: the rooms and, for its admins, the open
// join requests.
func (s *Server) roomInfo(api Visor, c ui2.Chat, group string) ui2.Chat {
	c = s.rooms(api, c, group)
	if c.Names == nil {
		c.Names = map[string]string{}
	}
	if c.Moderator() {
		rs, err := api.GroupJoinRequests(group)
		if err != nil && c.Err == "" {
			c.Err = err.Error()
		}
		for _, q := range rs {
			if q.Status == skychatgroup.JoinStatusPending {
				c.Requests = append(c.Requests, q)
				if _, ok := c.Names[q.PK.Hex()]; !ok {
					if n := s.state.profileName(q.PK.Hex()); n != "" {
						c.Names[q.PK.Hex()] = n
					}
				}
			}
		}
	}
	return c
}

// Serve runs the page action op for the chat t.
func (s *Server) Serve(w http.ResponseWriter, r *http.Request, op string, t Target) {
	answerDeadline(w)
	switch op {
	case "avatar":
		s.Avatar(w, r, t)
		return
	case "scan":
		s.Scan(w, r)
		return
	}
	api := t.Visor
	c := ui2.Chat{PK: t.PK, Mode: r.FormValue("mode"), Peer: r.FormValue("peer"), Compose: r.FormValue("new") != "", ShowEnded: r.FormValue("ended") != "", SavedName: s.text(r, "ui2.chat.saved")}
	var pk cipher.PubKey
	group := r.FormValue("group")
	switch op {
	case "":
		if c.Peer != "" && pk.Set(c.Peer) != nil {
			c.Peer = ""
		}
		c.Join = JoinLink(r.FormValue("join"))
		if c.Join != "" && group == "" {
			group = JoinGroupID(c.Join)
			c.Mode = "groups"
		}
		switch {
		case group != "":
			c.Mode = "groups"
		case c.Peer != "" || c.Compose:
			c.Mode = "dm"
		}
		// Call audio plays through the serving machine's visor, so calls stay
		// off on a remote visor's chat.
		c.Voice = ui2.Voice{PK: c.PK, Peer: c.Peer, Off: true}
		if t.Voice {
			c.Voice = VoiceState(api, ui2.Voice{PK: c.PK, Peer: c.Peer, CanCall: c.Mode != "groups" && !c.Saved()})
		}
		var pwErr error
		c.PwSet, pwErr = api.SkychatPasswordIsSet()
		c.PwOff = pwErr != nil
		c.Privacy = s.privacy(c.PK)
		if p, err := api.ProfileGet(); err == nil {
			c.Profile = &p
		}
		c = s.load(api, c, group)
		if c.Group != nil {
			// A ?join= link to a room already in the list opens the room.
			c.Join = ""
		}
		c.Contacts = s.contactsAll(api, c.Contacts, c.Names)
		c.Online = s.presence(t, c)
		s.read(c)
		s.render(w, r, ui2.ChatPage(c))
	case "log":
		c = s.load(api, c, group)
		c.Online = s.presence(t, c)
		s.read(c)
		s.renderPolled(w, r, ui2.ChatLog(c), ui2.ChatList(c, true))
	case "list":
		c = s.load(api, c, "")
		c.Online = s.presence(t, c)
		s.render(w, r, ui2.ChatList(c, true))
	case "send", "delete":
		var err error
		if op == "send" {
			if _, c.Peer, err = pkFieldParse(r.FormValue("to")); err == nil {
				err = s.sendDirect(api, c, r.FormValue("message"), r.FormValue("reply_to"), r.FormValue("network"))
			}
		} else {
			err = eachForm(r, "id", func(id string) error {
				_, _, err := s.Host.SkychatCall(c.PK, http.MethodPost, "delete", "", map[string]string{"pk": c.Peer, "id": id})
				return err
			})
		}
		if err == nil && op == "send" && r.FormValue("new") != "" {
			w.Header().Set("HX-Redirect", embedLocation(r, ui2.VisorURL(c.PK, "chat")+"?mode=dm&peer="+c.Peer))
			return
		}
		c = s.load(api, c, group)
		if err != nil {
			s.renderFailed(w, r, err, ui2.ChatLog(c))
			return
		}
		s.render(w, r, ui2.ChatLog(c), ui2.ChatList(c, true))
	case "glog":
		c.Mode = "groups"
		c = s.load(api, c, group)
		s.renderPolled(w, r, ui2.ChatRoomLog(c), ui2.ChatList(c, true), ui2.ChatPins(c, true))
	case "gmention":
		c.Mode = "groups"
		if g, err := api.GroupGet(group); err == nil {
			c.Groups = []visorapi.GroupInfo{g}
			c.Group = &c.Groups[0]
		}
		c = s.roomNames(api, c, nil)
		s.render(w, r, ui2.ChatMentionPop(c))
	case "gsend":
		c.Mode = "groups"
		text, err := ui2.GroupMentionBody(r.FormValue("text"), r.FormValue("mentions")), error(nil)
		if rt := r.FormValue("reply_to"); rt != "" {
			text, err = ui2.GroupReplyBody(text, rt, r.FormValue("reply_preview"))
		}
		if err == nil {
			err = api.GroupSend(visorapi.GroupSendArgs{ID: group, Text: text})
		}
		c = s.load(api, c, group)
		if err != nil {
			s.renderFailed(w, r, err, ui2.ChatRoomLog(c))
			return
		}
		s.render(w, r, ui2.ChatRoomLog(c), ui2.ChatList(c, true))
	case "notify":
		s.notifySet(w, r, api, c)
	case "forward":
		kind, to := r.FormValue("kind"), r.FormValue("to")
		if kind != "group" {
			to = pkFieldClean(to)
		}
		if err := s.forward(api, c.PK, kind, to, r.Form["text"]); err != nil {
			s.render(w, r, ui2.Toast(s.errorText(r, err), true))
			return
		}
		if r.FormValue("stay") != "" {
			s.render(w, r, ui2.Toast(s.text(r, "ui2.chat.save-done"), false))
			return
		}
		loc := ui2.VisorURL(c.PK, "chat") + "?mode=dm&peer=" + url.QueryEscape(to)
		if kind == "group" {
			loc = ui2.VisorURL(c.PK, "chat") + "?mode=groups&group=" + url.QueryEscape(to)
		}
		w.Header().Set("HX-Redirect", embedLocation(r, loc))
	case "info":
		if pk.Set(c.Peer) != nil {
			http.Error(w, s.text(r, "ui2.errors.bad-request"), http.StatusBadRequest)
			return
		}
		c.Mode = "dm"
		if group != "" {
			c.Mode = "groups"
			b := []rune(strings.TrimSpace(r.FormValue("bridge")))
			c.BridgeName = string(b[:min(len(b), 64)])
			if gs, err := api.GroupList(); err == nil {
				for i := range gs {
					if gs[i].ID == group {
						c.Group = &gs[i]
					}
				}
			}
		}
		c.NamesPending = s.state.profilesFetch(api, []string{c.Peer})
		c.Names, c.Contacts = s.names(api, []string{c.Peer})
		c.Privacy = s.privacy(c.PK)
		s.render(w, r, ui2.ChatPeerInfo(c))
	case "pin":
		key := r.FormValue("key")
		_, _, err := s.Host.SkychatCall(c.PK, http.MethodPost, "pins", "", map[string]any{"key": key, "pinned": r.FormValue("pinned") == "1"})
		c = s.load(api, c, group)
		if err != nil {
			s.render(w, r, ui2.ChatList(c, false), ui2.Toast(s.errorText(r, err), true))
			return
		}
		s.render(w, r, ui2.ChatList(c, false))
	case "password":
		s.render(w, r, ui2.ChatPassword(s.password(r, api, c)))
	case "forgetmsg", "search", "privacy", "profile", "contact", "gunsend", "gremove", "gsettings", "gpin", "gperms":
		s.more(w, r, api, c, op)
	case "forget":
		_, _, err := s.Host.SkychatCall(c.PK, http.MethodPost, "history/forget", "", map[string]any{"pk": c.Peer, "all": true})
		if _, paired := s.pairsLive(c.PK)[c.Peer]; paired && err == nil {
			// A live pairing would keep the chat in the list.
			_, _, err = s.Host.SkychatCall(c.PK, http.MethodDelete, "pair/"+c.Peer, "", nil)
		}
		if err != nil {
			s.render(w, r, ui2.Toast(s.errorText(r, err), true))
			return
		}
		w.Header().Set("HX-Redirect", embedLocation(r, ui2.VisorURL(c.PK, "chat")+"?mode=dm"))
	case "gcreate", "gjoin", "gask", "gleave", "gdelete", "gforget":
		c.Mode = "groups"
		var err error
		var info visorapi.GroupInfo
		switch op {
		case "gcreate":
			info, _, err = api.GroupCreate(visorapi.GroupCreateArgs{Name: strings.TrimSpace(r.FormValue("name")), Kind: groupKind(r.FormValue("mode"))})
		case "gjoin":
			args := JoinArgs(r.FormValue("invite"))
			if err = joinAddressCheck(args.Address); err == nil {
				info, err = api.GroupJoin(args)
			}
		case "gask":
			info, err = api.GroupAskAgain(group)
		case "gleave":
			err = api.GroupLeave(group)
		case "gdelete":
			err = api.GroupDelete(group)
		case "gforget":
			err = api.GroupForget(group)
		}
		if err != nil {
			c = s.load(api, c, group)
			s.render(w, r, ui2.ChatList(c, false), ui2.Toast(s.errorText(r, err), true))
			return
		}
		loc := ui2.VisorURL(c.PK, "chat") + "?mode=groups"
		if info.ID != "" {
			loc += "&group=" + info.ID
		}
		w.Header().Set("HX-Redirect", embedLocation(r, loc))
	case "ginfo", "ginvite", "gadd", "gmember", "grequest":
		c.Mode = "groups"
		var err error
		var invite string
		if op != "ginfo" && op != "ginvite" {
			pk, _, err = pkFieldParse(r.FormValue("pk"))
		}
		if err == nil {
			switch op {
			case "ginvite":
				invite, err = api.GroupInvite(group)
			case "gadd":
				_, err = api.GroupAddMember(group, pk)
			case "gmember":
				err = moderate(api, group, pk, r.FormValue("action"))
			case "grequest":
				if r.FormValue("action") == "approve" {
					_, err = api.GroupApproveJoin(group, pk)
				} else {
					err = api.GroupDenyJoin(group, pk)
				}
			}
		}
		c = s.roomInfo(api, c, group)
		c.Invite = invite
		if err != nil {
			c.Err = s.errorText(r, err)
		}
		s.render(w, r, ui2.ChatRoomInfo(c))
	default:
		http.NotFound(w, r)
	}
}

// groupKind is the kind the create form picked, a public room by default.
func groupKind(v string) skychatgroup.Kind {
	k := skychatgroup.Kind(v)
	if !k.IsValid() {
		return skychatgroup.KindPublic
	}
	return k
}

// contactsAll marks every key the contact book names, so the new message
// form can offer them, and adds their names.
func (s *Server) contactsAll(api Visor, book map[string]bool, names map[string]string) map[string]bool {
	if book == nil {
		book = map[string]bool{}
	}
	all, err := api.ContactsList()
	if err != nil {
		return book
	}
	for _, c := range all {
		for _, k := range c.Keys {
			if c.Name != "" {
				book[k.Hex()] = true
				if names != nil && c.Name != k.Hex() {
					names[k.Hex()] = c.Name
				}
			}
		}
	}
	return book
}

// eachForm runs act on each value of the form field key, as a selection of
// messages sends one per message, and stops at the first error.
func eachForm(r *http.Request, key string, act func(string) error) error {
	_ = r.ParseForm() //nolint:errcheck,gosec // FormValue would have parsed it the same way
	vs := r.Form[key]
	if len(vs) == 0 {
		return errNothingChosen
	}
	for _, v := range vs {
		if err := act(v); err != nil {
			return err
		}
	}
	return nil
}

// forward sends each text to the chat to as a forward, through the same
// paths as a typed message.
func (s *Server) forward(api Visor, visorPK, kind, to string, texts []string) error {
	if len(texts) == 0 {
		return errNothingToForward
	}
	if kind != "group" {
		if _, _, err := pkFieldParse(to); err != nil {
			return err
		}
	}
	for _, t := range texts {
		body, err := ui2.ForwardBody(t)
		if err != nil {
			return err
		}
		if kind == "group" {
			err = api.GroupSend(visorapi.GroupSendArgs{ID: to, Text: body})
		} else {
			network := "auto"
			if to == visorPK {
				network = savedNetwork
			}
			_, _, err = s.Host.SkychatCall(visorPK, http.MethodPost, "message", "", map[string]any{"recipient": to, "message": body, "network": network, "receipts": true})
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// moderate runs one member action of the room panel.
func moderate(api Visor, group string, pk cipher.PubKey, action string) error {
	var err error
	switch action {
	case "remove":
		_, err = api.GroupRemoveMember(group, pk)
	case "ban":
		_, err = api.GroupBanMember(group, pk)
	case "unban":
		_, err = api.GroupUnbanMember(group, pk)
	case "mute":
		_, err = api.GroupMuteMember(group, pk)
	case "unmute":
		_, err = api.GroupUnmuteMember(group, pk)
	case "promote":
		_, err = api.GroupPromoteAdmin(group, pk)
	case "demote":
		_, err = api.GroupDemoteAdmin(group, pk)
	default:
		err = errUnknownAction
	}
	return err
}

// password sets or clears the skychat password: 6 to 64 characters, typed
// twice, and the current one to change or clear a set password.
func (s *Server) password(r *http.Request, api Visor, c ui2.Chat) ui2.Chat {
	c.PwSet, _ = api.SkychatPasswordIsSet() //nolint:errcheck
	old, nw := r.FormValue("old"), r.FormValue("new")
	var err error
	switch {
	case r.FormValue("clear") != "":
		if old == "" {
			c.PwErr = s.text(r, "skychat.password.errors.old-required")
			return c
		}
		err = api.ClearSkychatPassword(old)
	case len(nw) < 6 || len(nw) > 64:
		c.PwErr = s.text(r, "skychat.password.errors.length")
		return c
	case nw != r.FormValue("confirm"):
		c.PwErr = s.text(r, "skychat.password.errors.mismatch")
		return c
	default:
		err = api.SetSkychatPassword(old, nw)
	}
	if err != nil {
		c.PwErr = err.Error()
		return c
	}
	c.PwSet, _ = api.SkychatPasswordIsSet() //nolint:errcheck
	return c
}

// notify reads skychat's notification settings, nil on a skychat that has
// none.
func (s *Server) notify(visorPK string) *ui2.ChatNotify {
	b, _, err := s.Host.SkychatCall(visorPK, http.MethodGet, "notify-settings", "", nil)
	if err != nil {
		return nil
	}
	var n ui2.ChatNotify
	if json.Unmarshal(b, &n) != nil {
		return nil
	}
	return &n
}

// notifySet turns notifications on or off or mutes one chat. It answers with the changed
// button, or the chat list when the list's row menu asked.
func (s *Server) notifySet(w http.ResponseWriter, r *http.Request, api Visor, c ui2.Chat) {
	key := r.FormValue("key")
	body := map[string]any{"key": key, "muted": r.FormValue("muted") == "1"}
	if key == "" {
		body = map[string]any{"enabled": r.FormValue("enabled") == "1"}
	}
	_, _, err := s.Host.SkychatCall(c.PK, http.MethodPost, "notify-settings", "", body)
	c.Notify = s.notify(c.PK)
	out := ui2.ChatNotifyAll(c)
	switch {
	case key != "" && r.FormValue("list") != "":
		out = ui2.ChatList(s.load(api, c, r.FormValue("group")), false)
	case key != "":
		out = ui2.ChatMute(c, key)
	}
	if err != nil {
		s.render(w, r, out, ui2.Toast(s.errorText(r, err), true))
		return
	}
	s.render(w, r, out)
}

// privacy reads skychat's /privacy, nil on a skychat without it.
func (s *Server) privacy(visorPK string) *ui2.ChatPrivacy {
	b, _, err := s.Host.SkychatCall(visorPK, http.MethodGet, "privacy", "", nil)
	if err != nil {
		return nil
	}
	var p ui2.ChatPrivacy
	if json.Unmarshal(b, &p) != nil {
		return nil
	}
	return &p
}

// more runs the other actions, such as local delete, search, blocking, the profile,
// contacts, delete for everyone and room settings.
func (s *Server) more(w http.ResponseWriter, r *http.Request, api Visor, c ui2.Chat, op string) {
	group := r.FormValue("group")
	reload := func() {
		w.Header().Set("HX-Refresh", "true")
	}
	switch op {
	case "forgetmsg":
		err := eachForm(r, "id", func(id string) error {
			_, _, err := s.Host.SkychatCall(c.PK, http.MethodPost, "history/forget", "", map[string]string{"pk": c.Peer, "id": id})
			return err
		})
		c = s.load(api, c, group)
		if err != nil {
			c.Err = err.Error()
		}
		s.render(w, r, ui2.ChatLog(c), ui2.ChatList(c, true))
	case "search":
		c.Query = strings.TrimSpace(r.FormValue("q"))
		if c.Query != "" {
			b, _, err := s.Host.SkychatCall(c.PK, http.MethodGet, "search", "q="+url.QueryEscape(c.Query), nil)
			if err == nil {
				_ = json.Unmarshal(b, &c.Hits) //nolint:errcheck
			}
			if gs, err := api.GroupList(); err == nil {
				c.Groups = gs
			}
			var pks []string
			for _, h := range c.Hits {
				pks = append(pks, h.Peer)
			}
			c.Names, c.Contacts = s.names(api, pks)
		}
		s.render(w, r, ui2.ChatHits(c))
	case "privacy":
		var path string
		var body map[string]any
		switch a := r.FormValue("action"); a {
		case "accept":
			path, body = "privacy/accept", map[string]any{"pk": r.FormValue("pk")}
		case "block", "unblock":
			path, body = "privacy/block", map[string]any{"pk": r.FormValue("pk"), "blocked": a == "block"}
		case "approval-on", "approval-off":
			path, body = "privacy", map[string]any{"approval": a == "approval-on"}
		default:
			http.Error(w, s.errorText(r, errUnknownAction), http.StatusBadRequest)
			return
		}
		_, _, err := s.Host.SkychatCall(c.PK, http.MethodPost, path, "", body)
		if err != nil {
			s.render(w, r, ui2.Toast(s.errorText(r, err), true))
			return
		}
		if r.FormValue("peer") != "" {
			reload()
			return
		}
		s.settingsRender(w, r, api, c)
	case "profile":
		p, err := api.ProfileGet()
		if err == nil {
			args := visorapi.ProfileSetArgs{Name: strings.TrimSpace(r.FormValue("name")), Avatar: p.Avatar}
			if a := r.FormValue("avatar"); a != "" {
				args.Avatar = a
			}
			if r.FormValue("clear_avatar") != "" {
				args.Avatar = ""
			}
			_, err = api.ProfileSet(args)
		}
		if err != nil {
			s.render(w, r, ui2.Toast(s.errorText(r, err), true))
			return
		}
		s.settingsRender(w, r, api, c)
	case "contact":
		var pk cipher.PubKey
		name := strings.TrimSpace(r.Header.Get("HX-Prompt"))
		if name == "" {
			name = strings.TrimSpace(r.FormValue("name"))
		}
		pk, _, err := pkFieldParse(r.FormValue("peer"))
		switch {
		case err != nil:
		case r.FormValue("action") == "remove":
			err = contactRemove(api, pk)
		case name == "":
			err = errors.New(s.text(r, "ui2.chat.add-contact-prompt"))
		default:
			err = contactName(api, pk, name)
		}
		if group != "" {
			c.Mode = "groups"
			c = s.roomInfo(api, c, group)
			if err != nil {
				c.Err = s.errorText(r, err)
			}
			s.render(w, r, ui2.ChatRoomInfo(c))
			return
		}
		if err != nil {
			s.render(w, r, ui2.Toast(s.errorText(r, err), true))
			return
		}
		reload()
	case "gunsend":
		c.Mode = "groups"
		err := eachForm(r, "ts", func(v string) error {
			ts, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return err
			}
			tomb, err := ui2.GroupDeleteBody(ts)
			if err == nil {
				err = api.GroupSend(visorapi.GroupSendArgs{ID: group, Text: tomb})
			}
			if err == nil {
				// The tombstone still hides it when the unsend fails.
				_ = api.GroupUnsend(visorapi.GroupUnsendArgs{ID: group, TS: ts}) //nolint:errcheck
			}
			return err
		})
		c = s.rooms(api, c, group)
		if err != nil {
			s.render(w, r, ui2.ChatRoomLog(c), ui2.Toast(s.errorText(r, err), true))
			return
		}
		s.render(w, r, ui2.ChatRoomLog(c))
	case "gremove":
		c.Mode = "groups"
		var from cipher.PubKey
		err := from.Set(r.FormValue("from"))
		if err == nil {
			var ts int64
			if ts, err = strconv.ParseInt(r.FormValue("ts"), 10, 64); err == nil {
				err = api.GroupRemoveMessage(visorapi.GroupRemoveMessageArgs{ID: group, SenderPK: from, TS: ts})
			}
		}
		c = s.rooms(api, c, group)
		if err != nil {
			s.render(w, r, ui2.ChatRoomLog(c), ui2.Toast(s.errorText(r, err), true))
			return
		}
		s.render(w, r, ui2.ChatRoomLog(c))
	case "gpin":
		c.Mode = "groups"
		var from cipher.PubKey
		err := from.Set(r.FormValue("from"))
		if err == nil {
			var ts int64
			if ts, err = strconv.ParseInt(r.FormValue("ts"), 10, 64); err == nil {
				_, err = api.GroupPin(visorapi.GroupPinArgs{ID: group, SenderPK: from, TS: ts, Pin: r.FormValue("pin") == "1"})
			}
		}
		c = s.rooms(api, c, group)
		if err != nil {
			s.render(w, r, ui2.ChatRoomLog(c), ui2.ChatPins(c, true), ui2.Toast(s.errorText(r, err), true))
			return
		}
		s.render(w, r, ui2.ChatRoomLog(c), ui2.ChatPins(c, true))
	case "gperms":
		c.Mode = "groups"
		var err error
		if r.Method == http.MethodPost {
			args := visorapi.GroupPermissionsArgs{ID: group}
			if k := r.FormValue("key"); k != "" {
				args.Set = map[string]bool{k: r.FormValue("on") == "1"}
			}
			if sl := r.FormValue("slow"); sl != "" {
				args.SlowMode = sl
				if sl == "0" {
					args.SlowMode = "off"
				}
			}
			_, err = api.GroupSetPermissions(args)
		}
		c = s.rooms(api, c, group)
		if err != nil {
			c.Err = err.Error()
		}
		s.render(w, r, ui2.ChatPermissions(c))
	case "gsettings":
		c.Mode = "groups"
		on := r.FormValue("on") == "1"
		var err error
		switch r.FormValue("action") {
		case "rename":
			_, err = api.GroupSetMeta(visorapi.GroupSetMetaArgs{ID: group, Name: strings.TrimSpace(r.FormValue("name"))})
		case "readonly":
			_, err = api.GroupSetReadOnly(group, on)
		case "listed":
			_, err = api.GroupSetListed(group, on)
		case "rotate":
			_, err = api.GroupRotateKey(group)
		case "join-pow":
			bits, perr := strconv.ParseUint(r.FormValue("bits"), 10, 8)
			if perr != nil {
				err = errors.New(s.text(r, "ui2.errors.bad-request"))
				break
			}
			_, err = api.GroupSetJoinPoW(group, uint8(bits))
		case "avatar":
			meta := visorapi.GroupSetMetaArgs{ID: group, SetAvatar: true, Avatar: r.FormValue("avatar")}
			if r.FormValue("clear_avatar") == "" && meta.Avatar == "" {
				err = errors.New(s.text(r, "ui2.chat.pick-picture"))
				break
			}
			if r.FormValue("clear_avatar") != "" {
				meta.Avatar = ""
			}
			_, err = api.GroupSetMeta(meta)
		default:
			err = errUnknownAction
		}
		c = s.roomInfo(api, c, group)
		if err != nil {
			c.Err = err.Error()
		}
		s.render(w, r, ui2.ChatRoomInfo(c))
	}
}

func (s *Server) settingsRender(w http.ResponseWriter, r *http.Request, api Visor, c ui2.Chat) {
	c.Privacy = s.privacy(c.PK)
	if p, err := api.ProfileGet(); err == nil {
		c.Profile = &p
	}
	if c.Privacy != nil {
		c.Names, c.Contacts = s.names(api, c.Privacy.Blocked)
	}
	s.render(w, r, ui2.ChatSettings(c))
}

// joinLinkMax bounds the ?join= value the page echoes back. An invite link
// is a few hundred bytes.
const joinLinkMax = 4096

// JoinLink is the ?join= value to fill the join dialog with: a room address
// or an invite link, or "" for anything else.
func JoinLink(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || len(v) > joinLinkMax {
		return ""
	}
	if skychataddr.LooksLikeInvite(v) {
		return v
	}
	if a, err := skychataddr.Parse(v); err == nil && a.TargetsGroup() {
		return v
	}
	return ""
}

// JoinGroupID is the room a joining address names, so a link to a room the
// visor is already in opens it. An invite names no room.
func JoinGroupID(v string) string {
	if a, err := skychataddr.Parse(v); err == nil {
		return strings.ToLower(a.GroupID)
	}
	return ""
}

// JoinArgs sends the join field as an invite link, or as a skychat://
// address when it is one.
func JoinArgs(field string) visorapi.GroupJoinArgs {
	v := pkFieldClean(field)
	if skychataddr.LooksLikeInvite(v) {
		return visorapi.GroupJoinArgs{Invite: v}
	}
	return visorapi.GroupJoinArgs{Address: v}
}

// GroupHistory is the reader GroupMsgsWithHistory needs.
type GroupHistory interface {
	GroupHistory(groupID string, limit int) ([]visorapi.GroupMessage, error)
}

// groupHistoryShown is how many stored messages the open room loads besides
// the inbox, which keeps only what arrived since the visor started.
const groupHistoryShown = 200

// GroupMsgsWithHistory merges a room's newest stored messages with the inbox ones, ordered
// by post time, since arrival order puts backfilled messages out of place.
func GroupMsgsWithHistory(api GroupHistory, group string, inbox []visorapi.GroupMessage) []visorapi.GroupMessage {
	stored, err := api.GroupHistory(group, groupHistoryShown)
	if err != nil {
		stored = nil
	}
	seen := make(map[string]bool, len(stored)+len(inbox))
	out := make([]visorapi.GroupMessage, 0, len(stored)+len(inbox))
	for _, list := range [][]visorapi.GroupMessage{stored, inbox} {
		for _, m := range list {
			k := m.SenderPK.Hex() + "|" + strconv.FormatInt(m.TS.UnixNano(), 10) + "|" + m.Text
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TS.Before(out[j].TS) })
	return out
}
