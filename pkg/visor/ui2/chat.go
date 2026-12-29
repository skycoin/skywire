// Package ui2 pkg/visor/ui2/chat.go c3-vis-core
package ui2

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"net/url"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/a-h/templ"

	"github.com/skycoin/skywire/pkg/cipher"
	skychataddr "github.com/skycoin/skywire/pkg/skychat/address"
	skychatgroup "github.com/skycoin/skywire/pkg/skychat/group"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// The chat tab, as skychat.component.ts. It shows direct messages via skychat's history and
// /message endpoint, plus the visor's group rooms.

// ChatMsg is one direct message, as skychat's /history serves it
// (pkg/skychat/history.Message).
type ChatMsg struct {
	Peer     string    `json:"peer"`
	From     string    `json:"from"`
	Outgoing bool      `json:"outgoing"`
	Text     string    `json:"text"`
	Message  string    `json:"message"`
	TS       time.Time `json:"timestamp"`
	ID       string    `json:"id"`
	ReplyTo  string    `json:"reply_to"`
	Deleted  bool      `json:"deleted"`

	FileID         string `json:"file_id"`
	FileName       string `json:"file_name"`
	FileSize       int64  `json:"file_size"`
	FileStatus     string `json:"file_status"`
	FileURL        string `json:"file_url"`
	FileLimit      int64  `json:"file_limit"`
	ReplyToPreview string `json:"reply_to_preview"`
	Forwarded      bool   `json:"forwarded"`
	ForwardFrom    string `json:"forward_from"`
	// Pair is whether the message went over the CXO feed of a pairing.
	Pair bool `json:"pair"`
}

// Body is the text, from whichever field skychat filled.
func (m ChatMsg) Body() string {
	if m.Text != "" {
		return m.Text
	}
	return m.Message
}

// Chat is the chat tab.
type Chat struct {
	PK string
	// Unavailable says why this visor's chat cannot be reached, such as a
	// remote visor too old to serve it. The page shows it in place of the chat.
	Unavailable string
	Mode        string // "dm" or "groups"
	Err         string

	// SavedName is what the chat with this visor's own key is called.
	SavedName string
	// Names maps a public key to its contact book or profile name.
	Names map[string]string
	// Online is whether each watched peer answered skychat's presence probe;
	// nil when that skychat probes no one.
	Online map[string]bool
	// Contacts are the keys the contact book names.
	Contacts map[string]bool
	// NamesPending is whether profiles of the open room's members are still
	// being fetched, so its member list reloads once they arrive.
	NamesPending bool

	// Direct messages.
	History bool
	// Pairs are the pairings that are not ended, by the peer's key.
	Pairs map[string]ChatPair
	Peers []string
	Peer  string
	// Compose is the new message view, where the recipient is typed.
	Compose bool
	Msgs    []ChatMsg
	all     []ChatMsg
	Draft   string
	ReplyTo string

	// PwSet is whether the skychat password gates the standalone page.
	PwSet bool
	PwErr string
	// PwOff is a skychat with no visor to keep its password, so the page
	// offers none.
	PwOff bool

	Voice Voice

	// Groups. AllGMsgs holds every room's messages, for the list previews.
	Groups   []visorapi.GroupInfo
	Group    *visorapi.GroupInfo
	GMsgs    []visorapi.GroupMessage
	AllGMsgs []visorapi.GroupMessage
	Invite   string
	// Join is the room address or invite of a ?join= link. The join dialog
	// opens with it filled in and waits for a click.
	Join string

	// Notify is the skychat notification settings, nil on a skychat without them.
	Notify *ChatNotify

	// ShowEnded lists the rooms this visor left or deleted.
	ShowEnded bool

	// Privacy is who may message this visor, nil on a skychat without it.
	Privacy *ChatPrivacy
	// Profile is this visor's own skychat profile, nil when grouping is off.
	Profile *visorapi.Profile
	// Query and Hits are a message search.
	Query string
	Hits  []ChatHit

	// Requests are the open join requests of Group, for its admins.
	Requests []visorapi.GroupJoinRequest

	// Pins are the keys pinned to the top of the list, top first, nil on a
	// skychat without pinning.
	Pins []string

	// BridgeName is the Telegram sender named by the bridged message whose
	// profile panel is open, or "" when the bridge did not relay it.
	BridgeName string
}

// ParseChatHistory reads skychat's /history and sorts it oldest first.
func ParseChatHistory(b []byte) ([]ChatMsg, error) {
	var ms []ChatMsg
	if err := json.Unmarshal(b, &ms); err != nil {
		return nil, err
	}
	sort.SliceStable(ms, func(i, j int) bool { return ms[i].TS.Before(ms[j].TS) })
	return ms, nil
}

// ChatOf picks the peers, newest conversation first, and peer's messages.
// Paired peers without messages follow.
func ChatOf(c Chat, ms []ChatMsg) Chat {
	seen := map[string]bool{}
	for i := len(ms) - 1; i >= 0; i-- {
		p := ms[i].Peer
		if p != "" && !seen[p] {
			seen[p] = true
			c.Peers = append(c.Peers, p)
		}
	}
	if c.Peer != "" && !seen[c.Peer] {
		c.Peers = append([]string{c.Peer}, c.Peers...)
	}
	for _, m := range ms {
		if m.Peer == c.Peer {
			c.Msgs = append(c.Msgs, m)
		}
	}
	c.all = ms
	var quiet []string
	for p := range c.Pairs {
		if !seen[p] && p != c.Peer {
			quiet = append(quiet, p)
		}
	}
	slices.SortFunc(quiet, func(a, b string) int {
		return cmp.Or(c.Pairs[b].EstablishedAt.Compare(c.Pairs[a].EstablishedAt), strings.Compare(a, b))
	})
	c.Peers = append(c.Peers, quiet...)
	return c
}

// Saved is whether the open chat is Saved Messages, the chat with this
// visor's own key, whose messages are only stored.
func (c Chat) Saved() bool { return c.Mode != "groups" && c.Peer != "" && c.Peer == c.PK }

// Paired is whether the open chat can use the CXO feed of a pairing.
func (c Chat) Paired() bool { return c.Pairs[c.Peer].Status == "active" }

// QuoteOf is the start of the message a reply points to, or "".
func (c Chat) QuoteOf(id string) string {
	for _, m := range c.Msgs {
		if m.ID == id {
			return chatClip(m.Body(), 80)
		}
	}
	return ""
}

func chatClip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	b := []rune(s)
	if len(b) > n {
		for n < len(b) && chatHexRune(b[n]) && chatHexRune(b[n-1]) {
			n++
		}
		if n < len(b) {
			return string(b[:n]) + "…"
		}
	}
	return s
}

// chatHexRune is whether r is a hex digit, so a clip never cuts a key.
func chatHexRune(r rune) bool {
	return r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F'
}

func chatTime(ctx context.Context, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return InZone(ctx, t).Format("15:04")
}

// chatListTime is the time of a list row: the clock today, else the date.
func chatListTime(ctx context.Context, t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	t, now = InZone(ctx, t), InZone(ctx, now)
	switch {
	case sameDay(t, now):
		return t.Format("15:04")
	case t.Year() == now.Year():
		return t.Format("01-02")
	default:
		return t.Format("2006-01-02")
	}
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}

// chatDay is the separator above the first message of a day.
func chatDay(ctx context.Context, t, now time.Time) string {
	t, now = InZone(ctx, t), InZone(ctx, now)
	switch {
	case sameDay(t, now):
		return T(ctx, "ui2.chat.today")
	case sameDay(t, now.AddDate(0, 0, -1)):
		return T(ctx, "ui2.chat.yesterday")
	default:
		return t.Format("2006-01-02")
	}
}

func (c Chat) url(rest string) string { return VisorURL(c.PK, "chat") + rest }

// ThreadOpen is whether a phone shows the thread rather than the list.
func (c Chat) ThreadOpen() bool {
	if c.Mode == "groups" {
		return c.Group != nil
	}
	return c.Peer != "" || c.Compose
}

// chatGroupTerm is a group mode or role (public, private, owner, member) in
// the page language, or v itself when it has no translation.
func chatGroupTerm(ctx context.Context, v string) string {
	key := "ui2.chat." + v
	if s := T(ctx, key); s != key {
		return s
	}
	return v
}

// NameOf is the name of a key from the contact book or its profile, or "".
func (c Chat) NameOf(pk string) string { return c.Names[pk] }

// SenderNameOf names the sender of a bubble in the open room. A channel
// speaks as itself, so its owner's posts carry the channel's name.
func (c Chat) SenderNameOf(pk string) string {
	if g := c.Group; g != nil && g.Name != "" && g.OwnerPK.Hex() == pk &&
		(g.Kind == skychatgroup.KindChannel || g.Kind == skychatgroup.KindChannelPrivate) {
		return g.Name
	}
	return c.NameOf(pk)
}

// chatAvatarImagePrefixes are the data URL starts of the avatars skychat
// stores: profile.ValidateAvatar accepts PNG and JPEG, groups the same.
var chatAvatarImagePrefixes = []string{"data:image/png;base64,", "data:image/jpeg;base64,"}

// chatAvatarURL is an avatar as an img src. templ's URL check refuses every
// data: URL, which rendered each stored avatar as about:invalid.
func chatAvatarURL(img string) templ.SafeURL {
	for _, prefix := range chatAvatarImagePrefixes {
		if strings.HasPrefix(img, prefix) {
			return templ.SafeURL(img)
		}
	}
	return templ.URL(img)
}

// chatInitials are the letters on an avatar: the first letters of the first
// two words of a name, or two characters of a key after its 02/03 prefix.
func chatInitials(name, id string) string {
	var out []rune
	for _, w := range strings.Fields(name) {
		for _, r := range w {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				out = append(out, unicode.ToUpper(r))
				break
			}
		}
		if len(out) == 2 {
			break
		}
	}
	if len(out) > 0 {
		return string(out)
	}
	if len(id) >= 4 {
		return strings.ToUpper(id[2:4])
	}
	return strings.ToUpper(id)
}

// chatHue picks one of the seven avatar colors from an id, as Telegram does.
func chatHue(id string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(id)) //nolint:errcheck
	return "av" + strconv.Itoa(int(h.Sum32()%7))
}

// ChatRow is one conversation in the list.
type ChatRow struct {
	ID      string
	Href    string
	Name    string // empty shows ID, which the page's labels may replace
	Mono    bool
	Avatar  string
	Preview string
	Mine    bool // the preview is a message this visor sent
	Time    time.Time
	Inbound []int64 // unix ms of the latest inbound messages, for the unread badge
	// Mentioned are the unix ms of the inbound messages that mention this
	// visor, for the mention badge.
	Mentioned []int64
	Active    bool
	// Pair is the status of the pairing with this peer, or "".
	Pair     string
	Group    *visorapi.GroupInfo
	Disabled string // a room's pending or declined state
	// Kind is "dm" or "group", for the folder tabs.
	Kind   string
	Pinned bool
}

// roleAttr is what the row menu may do to a room: "owner" deletes it,
// "ended" forgets it, "member" leaves it. A direct chat has none.
func (r ChatRow) roleAttr() string {
	switch {
	case r.Group == nil:
		return ""
	case ChatGroupEnded(string(r.Group.Status)) || r.Disabled == "denied":
		return "ended"
	case r.Group.Role == "owner":
		return "owner"
	}
	return "member"
}

// chatRowFresh is whether a row is the chat just opened with no message yet.
func chatRowFresh(r ChatRow) bool { return r.Active && r.Time.IsZero() }

// ListRows are direct chats and rooms in one list, pinned first in pinned order, then
// newest first. A just-opened chat with no message goes above the dated ones.
func (c Chat) ListRows() []ChatRow {
	rows := append(c.PeerRows(), c.RoomRows()...)
	pinAt := make(map[string]int, len(c.Pins))
	for i, k := range c.Pins {
		pinAt[k] = i
	}
	for i := range rows {
		_, rows[i].Pinned = pinAt[rows[i].ID]
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		switch {
		case a.Pinned && b.Pinned:
			return pinAt[a.ID] < pinAt[b.ID]
		case a.Pinned != b.Pinned:
			return a.Pinned
		case chatRowFresh(a) != chatRowFresh(b):
			return chatRowFresh(a)
		}
		return a.Time.After(b.Time)
	})
	return rows
}

// chatInboundMax caps how many inbound times a row carries for its badge.
const chatInboundMax = 99

func (r ChatRow) inboundAttr() string { return chatTimesAttr(r.Inbound) }

func (r ChatRow) mentionedAttr() string { return chatTimesAttr(r.Mentioned) }

func chatTimesAttr(ts []int64) string {
	s := make([]string, len(ts))
	for i, t := range ts {
		s[i] = strconv.FormatInt(t, 10)
	}
	return strings.Join(s, " ")
}

func (r ChatRow) searchAttr() string {
	return strings.ToLower(r.Name + " " + r.ID + " " + r.Preview)
}

// avatarURL is the route that serves a peer's profile picture.
func (c Chat) avatarURL(pk string) string { return c.url("/avatar?pk=" + pk) }

// PeerRows are the direct conversations, newest first.
func (c Chat) PeerRows() []ChatRow {
	byPeer := map[string]*ChatRow{}
	rows := make([]ChatRow, 0, len(c.Peers))
	for _, p := range c.Peers {
		if p == c.PK && c.SavedName != "" {
			rows = append(rows, c.savedRow())
			continue
		}
		rows = append(rows, ChatRow{
			ID: p, Kind: "dm", Href: c.url("?mode=dm&peer=" + p), Name: c.NameOf(p), Mono: c.NameOf(p) == "",
			Avatar: c.avatarURL(p), Active: p == c.Peer,
		})
	}
	for i := range rows {
		byPeer[rows[i].ID] = &rows[i]
	}
	for _, m := range c.all {
		r := byPeer[m.Peer]
		if r == nil {
			continue
		}
		r.Time, r.Mine, r.Preview = m.TS, m.Outgoing, chatPreview(m)
		if !m.Outgoing && !m.TS.IsZero() {
			r.Inbound = append(r.Inbound, m.TS.UnixMilli())
			if len(r.Inbound) > chatInboundMax {
				r.Inbound = r.Inbound[1:]
			}
		}
	}
	for i := range rows {
		pr, ok := c.Pairs[rows[i].ID]
		if !ok {
			continue
		}
		rows[i].Pair = pr.Status
		if rows[i].Time.IsZero() {
			rows[i].Time = pr.EstablishedAt
		}
	}
	return rows
}

// savedRow is the list row of Saved Messages.
func (c Chat) savedRow() ChatRow {
	return ChatRow{ID: c.PK, Kind: "dm", Href: c.url("?mode=dm&peer=" + c.PK), Name: c.SavedName, Active: c.Saved()}
}

func chatPreview(m ChatMsg) string {
	switch {
	case m.Deleted:
		return ""
	case m.FileName != "" && m.Body() == "":
		return "📎 " + m.FileName
	}
	return chatClip(m.Body(), 60)
}

// RoomRows are the rooms, the ones with the newest message first.
func (c Chat) RoomRows() []ChatRow {
	rows := make([]ChatRow, 0, len(c.Groups))
	idx := map[string]int{}
	for i := range c.Groups {
		g := &c.Groups[i]
		if ChatGroupEnded(string(g.Status)) && !c.ShowEnded && (c.Group == nil || c.Group.ID != g.ID) {
			continue
		}
		r := ChatRow{ID: g.ID, Kind: "group", Href: c.url("?mode=groups&group=" + g.ID + c.endedQuery()), Name: g.Name, Group: g,
			Active: c.Group != nil && c.Group.ID == g.ID, Time: g.LastMessageAt}
		if strings.HasPrefix(g.Avatar, "data:image/") {
			r.Avatar = g.Avatar
		}
		switch string(g.Status) {
		case "awaiting_approval", "denied":
			r.Disabled = string(g.Status)
		}
		idx[g.ID] = len(rows)
		rows = append(rows, r)
	}
	for _, m := range c.AllGMsgs {
		if _, tomb := parseGroupDelete(m.Text); tomb {
			continue
		}
		i, ok := idx[m.GroupID]
		if !ok {
			continue
		}
		r := &rows[i]
		mine := m.SenderPK.Hex() == c.PK
		if !m.TS.Before(r.Time) || r.Preview == "" {
			r.Time, r.Mine = m.TS, mine
			r.Preview = chatClip(c.MentionNamed(groupText(m.Text)), 60)
			if n := c.NameOf(m.SenderPK.Hex()); n != "" && !mine {
				r.Preview = n + ": " + r.Preview
			}
		}
		if !mine && !m.TS.IsZero() {
			r.Inbound = append(r.Inbound, m.TS.UnixMilli())
			if len(r.Inbound) > chatInboundMax {
				r.Inbound = r.Inbound[1:]
			}
			if c.mentionsMe(groupText(m.Text)) {
				r.Mentioned = append(r.Mentioned, m.TS.UnixMilli())
				if len(r.Mentioned) > chatInboundMax {
					r.Mentioned = r.Mentioned[1:]
				}
			}
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if !rows[i].Time.Equal(rows[j].Time) {
			return rows[i].Time.After(rows[j].Time)
		}
		return rows[i].Name < rows[j].Name
	})
	return rows
}

// ChatLine is one bubble of the thread, for both direct messages and rooms.
type ChatLine struct {
	ID        string
	From      string
	Out       bool
	Text      string
	TS        time.Time
	ReplyTo   string
	Quote     string
	Deleted   bool
	Forwarded bool
	// ForwardFrom is who wrote a forwarded message, when the forwarder said so.
	ForwardFrom string
	File        ChatFile
	// TSNano names a group message for delete for everyone.
	TSNano int64
	// Bridged is the Telegram sender of a line the bridge relayed, with the
	// reply note the bridge wrote for it. Text is then the message alone.
	Bridged     string
	BridgeReply string
	// Mention is whether an inbound room message mentions this visor.
	Mention bool

	Day   string // set on the first line of a day
	First bool   // first of a run from one sender
	Last  bool   // last of that run
}

// ChatFile is a file a message carries.
type ChatFile struct {
	Name   string
	Size   int64
	Status string
	Limit  int64  // the size limit a "refused-size" file was over
	URL    string // the download through the hypervisor's skychat proxy
	Thumb  string // a thumbnail, for an image
	Video  string // the URL a video element plays, for a video
	Audio  string // the URL an audio element plays, for a voice message
	// Request asks the sender to send the file again, for a file this
	// visor does not hold: the form URL, the file id and the sender.
	Request, ID, From string
}

// chatFileStatus is a file's status for its card. A refusal names the limit.
func chatFileStatus(ctx context.Context, f ChatFile) string {
	switch f.Status {
	case "refused-size":
		size := Bytes(uint64(max(f.Limit, 0)))
		if f.Limit > 0 && f.Limit%(1<<20) == 0 {
			size = strconv.FormatInt(f.Limit>>20, 10) + " MB"
		}
		return T(ctx, "ui2.chat.refused-size", "size", size)
	case "refused-full":
		return T(ctx, "ui2.chat.refused-full")
	}
	return chatGroupTerm(ctx, f.Status)
}

// chatRunGap ends a run of bubbles from one sender, as Telegram groups them.
const chatRunGap = 10 * time.Minute

// Lines is the open thread as bubbles, with day separators and runs.
func (c Chat) Lines(ctx context.Context, now time.Time) []ChatLine {
	var ls []ChatLine
	if c.Mode == "groups" {
		gone := map[string]bool{}
		for _, m := range c.GMsgs {
			if d, ok := parseGroupDelete(m.Text); ok {
				gone[m.SenderPK.Hex()+"|"+strconv.FormatInt(d.ToTSNano, 10)] = true
			}
		}
		for _, m := range c.GMsgs {
			if _, tomb := parseGroupDelete(m.Text); tomb || gone[m.SenderPK.Hex()+"|"+strconv.FormatInt(m.TS.UnixNano(), 10)] {
				continue
			}
			l := ChatLine{ID: GroupMsgID(m.SenderPK.Hex(), m.TS.Format(time.RFC3339Nano)), From: m.SenderPK.Hex(), Out: m.SenderPK.Hex() == c.PK, Text: m.Text, TS: m.TS, TSNano: m.TS.UnixNano()}
			switch {
			case isGroupReply(m.Text):
				r, _ := ParseGroupReply(m.Text)
				l.Text, l.Quote = r.Text, chatClip(c.MentionNamed(r.ToPreview), 80)
				l.ReplyTo = GroupMsgID(r.ToSender, r.ToTS)
			case isGroupFile(m.Text):
				f, _ := parseGroupFile(m.Text)
				l.Text, l.File = "", c.groupFileOf(f, m.SenderPK.Hex(), l.Out)
			case isGroupForward(m.Text):
				f, _ := parseGroupForward(m.Text)
				l.Text, l.Forwarded, l.ForwardFrom = f.Text, true, f.From
			}
			l.Mention = !l.Out && c.mentionsMe(l.Text)
			if name, reply, body, ok := chatBridgeSplit(l.Text); ok {
				l.Bridged, l.BridgeReply, l.Text = name, reply, body
			}
			ls = append(ls, l)
		}
	} else {
		for _, m := range c.Msgs {
			l := ChatLine{ID: m.ID, From: m.Peer, Out: m.Outgoing, Text: m.Body(), TS: m.TS, ReplyTo: m.ReplyTo,
				Deleted: m.Deleted, Forwarded: m.Forwarded, ForwardFrom: m.ForwardFrom}
			if m.ReplyTo != "" {
				l.Quote = c.QuoteOf(m.ReplyTo)
				if l.Quote == "" {
					l.Quote = chatClip(m.ReplyToPreview, 80)
				}
			}
			if m.FileName != "" {
				l.File = c.fileOf(m)
			}
			ls = append(ls, l)
		}
	}
	for i := range ls {
		l := &ls[i]
		if i == 0 || !sameDay(InZone(ctx, ls[i-1].TS), InZone(ctx, l.TS)) {
			l.Day = chatDay(ctx, l.TS, now)
		}
		l.First = i == 0 || l.Day != "" || ls[i-1].Out != l.Out || ls[i-1].From != l.From || ls[i-1].Bridged != l.Bridged || l.TS.Sub(ls[i-1].TS) > chatRunGap
		if i > 0 && l.First {
			ls[i-1].Last = true
		}
	}
	if len(ls) > 0 {
		ls[len(ls)-1].Last = true
	}
	return ls
}

var chatImageExt = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".bmp": true}

func (c Chat) fileOf(m ChatMsg) ChatFile {
	f := ChatFile{Name: m.FileName, Size: m.FileSize, Status: m.FileStatus, Limit: m.FileLimit}
	if name := strings.TrimPrefix(m.FileURL, "/files/"); name != m.FileURL && name != "" && !strings.Contains(name, "/") {
		c.fileMedia(&f, name)
	} else if !m.Outgoing && m.FileID != "" && m.FileStatus != "refused-size" && m.FileStatus != "refused-full" {
		f.Request, f.ID, f.From = c.url("/request-file"), m.FileID, m.Peer
	}
	return f
}

// groupFileOf is the card of a room file. Sent files are kept as <id><ext> and received ones
// by name (findFileByID in skychat's filebackfill.go), so the link must match.
func (c Chat) groupFileOf(g groupFile, sender string, out bool) ChatFile {
	f := ChatFile{Name: g.Name, Size: g.Size}
	name := chatSafeFileName(g.Name, g.ID)
	if out {
		name = g.ID + path.Ext(g.Name)
	} else {
		f.Request, f.ID, f.From = c.url("/request-file"), g.ID, sender
	}
	c.fileMedia(&f, name)
	return f
}

// chatSafeFileName is skychat's safeFileName (filexfer.go): the last path element without
// leading dots, or file-<id> when nothing safe is left.
func chatSafeFileName(name, id string) string {
	name = strings.ReplaceAll(name, `\`, "/")
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	name = strings.TrimLeft(name, ".")
	if name == "" || strings.Contains(name, "..") {
		name = "file-" + id
	}
	return name
}

// fileMedia sets the links of a file skychat serves as name.
func (c Chat) fileMedia(f *ChatFile, name string) {
	f.URL = c.skychatURL("files/" + url.PathEscape(name))
	extension := strings.ToLower(path.Ext(name))
	switch {
	case chatImageExt[extension]:
		f.Thumb = c.skychatURL("thumb/" + url.PathEscape(name))
	case chatAudioExt[extension]:
		f.Audio = f.URL
	case chatVideoExt[extension]:
		f.Video = f.URL
	}
}

// chatAudioExt are the audio files a browser plays in an audio element.
var chatAudioExt = map[string]bool{".weba": true, ".mp3": true, ".m4a": true, ".ogg": true, ".oga": true, ".opus": true, ".wav": true, ".flac": true, ".aac": true}

// skychatURL is rest of the skychat HTTP API of this chat's visor, through
// the hypervisor's skychat proxy. The skychat app serves the same path.
func (c Chat) skychatURL(rest string) string {
	return "api/visors/" + c.PK + "/skychat/proxy/" + rest
}

// ContactKeys are the keys the contact book names, by name, then the
// contacts without a name by key.
func (c Chat) ContactKeys() []string {
	var pks []string
	for pk, ok := range c.Contacts {
		if ok {
			pks = append(pks, pk)
		}
	}
	sort.Slice(pks, func(i, j int) bool {
		if a, b := c.Names[pks[i]], c.Names[pks[j]]; a != b {
			return b == "" || (a != "" && a < b)
		}
		return pks[i] < pks[j]
	})
	return pks
}

// ChatContact is a contact the contact picker offers.
type ChatContact struct {
	PK   string
	Name string
	// Href opens the direct chat with PK.
	Href string
}

// ContactRows are the contact book's entries for the contact picker, by name.
func (c Chat) ContactRows() []ChatContact {
	keys := c.ContactKeys()
	rows := make([]ChatContact, 0, len(keys))
	for _, pk := range keys {
		rows = append(rows, ChatContact{PK: pk, Name: c.NameOf(pk), Href: c.url("?mode=dm&peer=" + pk)})
	}
	return rows
}

// chatVideoExt are the video files a browser plays in a video element.
var chatVideoExt = map[string]bool{".mp4": true, ".m4v": true, ".webm": true, ".mov": true, ".ogv": true}

// Title is the open thread's name.
func (c Chat) Title() string {
	if c.Group != nil {
		return c.Group.Name
	}
	return c.NameOf(c.Peer)
}

// MemberRows are the members of the open room, owner and admins first.
func (c Chat) MemberRows() []ChatMember {
	if c.Group == nil {
		return nil
	}
	g := c.Group
	in := func(list []string, pk string) bool {
		for _, x := range list {
			if x == pk {
				return true
			}
		}
		return false
	}
	var admins, muted []string
	for _, a := range g.Admins {
		admins = append(admins, a.Hex())
	}
	for _, a := range g.Muted {
		muted = append(muted, a.Hex())
	}
	out := make([]ChatMember, 0, len(g.Members))
	for _, m := range g.Members {
		pk := m.Hex()
		r := ChatMember{PK: pk, Name: c.NameOf(pk), Muted: in(muted, pk), Self: pk == c.PK, Contact: c.Contacts[pk]}
		switch {
		case m == g.OwnerPK:
			r.Role = "owner"
		case in(admins, pk):
			r.Role = "admin"
		}
		out = append(out, r)
	}
	rank := map[string]int{"owner": 0, "admin": 1, "": 2}
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].Role] < rank[out[j].Role] })
	return out
}

// ChatMember is one member of a room.
type ChatMember struct {
	PK    string
	Name  string
	Role  string // owner, admin or ""
	Muted bool
	Self  bool
	// Contact is whether the contact book has the member.
	Contact bool
}

// chatMentionSearch is what the composer matches a typed name against: any
// part of the label, or the start of the key after the last space.
func chatMentionSearch(label, pk string) string { return strings.ToLower(label + " " + pk) }

// mentionPickJSON is the composer's pick of member m, for the page script.
func (c Chat) mentionPickJSON(m ChatMember) string {
	b, _ := json.Marshal(ChatMentionPick{PK: m.PK, Name: c.LabelOf(m.PK)}) //nolint:errcheck
	return string(b)
}

// Moderator is whether this visor may manage the open room's members.
func (c Chat) Moderator() bool {
	if c.Group == nil {
		return false
	}
	if c.Group.Role == "owner" {
		return true
	}
	for _, a := range c.Group.Admins {
		if a.Hex() == c.PK {
			return true
		}
	}
	return false
}

// RemoveAllowed is whether this visor may delete another member's room
// message for everyone. Only the founder may delete the founder's messages.
func (c Chat) RemoveAllowed(l ChatLine) bool {
	if c.Mode != "groups" || l.Out || l.TSNano == 0 || !c.Moderator() {
		return false
	}
	return l.From != c.Group.OwnerPK.Hex() || c.Owner()
}

// Owner is whether this visor owns the open room.
func (c Chat) Owner() bool { return c.Group != nil && c.Group.Role == "owner" }

func chatMode(c Chat) string {
	if c.Mode == "groups" {
		return "groups"
	}
	return "dm"
}

// chatOpenID is the open conversation's id, whose messages count as read.
func chatOpenID(c Chat) string {
	if c.Group != nil {
		return c.Group.ID
	}
	return c.Peer
}

func chatGroupAvatar(c Chat) string {
	if c.Group != nil && strings.HasPrefix(c.Group.Avatar, "data:image/") {
		return c.Group.Avatar
	}
	return ""
}

// chatMemberVerb is the action a member button posts: mute or unmute,
// promote or demote, remove.
func chatMemberVerb(action string, on bool) string {
	switch action {
	case "mute":
		if on {
			return "unmute"
		}
		return "mute"
	case "admin":
		if on {
			return "demote"
		}
		return "promote"
	}
	return action
}

// chatMemberIcon is the icon of a member action. The bundled icon font is an
// older Material Icons, so newer names such as add_moderator do not draw.
func chatMemberIcon(action string, on bool) string {
	switch action {
	case "mute":
		if on {
			return "volume_up"
		}
		return "volume_off"
	case "admin":
		if on {
			return "star"
		}
		return "star_border"
	}
	if action == "ban" {
		return "block"
	}
	return "remove_circle"
}

func chatMemberConfirm(ctx context.Context, action string) string {
	if action == "remove" || action == "ban" {
		return T(ctx, "ui2.chat."+action+"-confirm")
	}
	return ""
}

func chatPwTitle(ctx context.Context, set bool) string {
	if set {
		return T(ctx, "skychat.password.change")
	}
	return T(ctx, "skychat.password.set")
}

// ChatNotify is skychat's notification settings (/notify-settings).
type ChatNotify struct {
	Enabled bool     `json:"enabled"`
	Muted   []string `json:"muted"`
}

// MutedKey is whether the conversation key is muted.
func (n *ChatNotify) MutedKey(key string) bool {
	if n == nil {
		return false
	}
	for _, k := range n.Muted {
		if k == key {
			return true
		}
	}
	return false
}

// GroupReply is a quoted reply in a group message body, the
// {"skychat_reply":...} envelope of cmd/apps/skychat/commands/reply.go.
type GroupReply struct {
	ToSender  string `json:"to_sender,omitempty"`
	ToTS      string `json:"to_ts,omitempty"`
	ToPreview string `json:"to_preview,omitempty"`
	Text      string `json:"text"`
}

type groupReplyEnvelope struct {
	Reply *GroupReply `json:"skychat_reply"`
}

// ParseGroupReply reads a reply envelope from a group message body.
func ParseGroupReply(text string) (GroupReply, bool) {
	t := strings.TrimSpace(text)
	if t == "" || t[0] != '{' || !strings.Contains(t, "skychat_reply") {
		return GroupReply{}, false
	}
	var env groupReplyEnvelope
	if err := json.Unmarshal([]byte(t), &env); err != nil || env.Reply == nil {
		return GroupReply{}, false
	}
	return *env.Reply, true
}

// ErrBadReplyReference is a reply to a message id GroupMsgID did not make.
var ErrBadReplyReference = errors.New("bad reply reference")

// GroupReplyBody is the body that sends text as a reply to the message
// GroupMsgID names, quoting preview.
func GroupReplyBody(text, msgID, preview string) (string, error) {
	sender, ts, ok := strings.Cut(strings.TrimPrefix(msgID, "g|"), "|")
	if !ok || !strings.HasPrefix(msgID, "g|") {
		return "", ErrBadReplyReference
	}
	b, err := json.Marshal(groupReplyEnvelope{Reply: &GroupReply{ToSender: sender, ToTS: ts, ToPreview: chatClip(preview, 120), Text: text}})
	return string(b), err
}

// PairReplyBody is a reply over the feed of a pairing, whose messages have no
// field for the message they answer.
func PairReplyBody(text string, to ChatMsg, sender string) (string, error) {
	b, err := json.Marshal(groupReplyEnvelope{Reply: &GroupReply{ToSender: sender, ToTS: to.TS.Format(time.RFC3339Nano), ToPreview: chatClip(to.Body(), 120), Text: text}})
	return string(b), err
}

// GroupMsgID names a group message by its sender and RFC 3339 time, as the
// reply envelope locates its parent.
func GroupMsgID(sender, ts string) string { return "g|" + sender + "|" + ts }

func groupText(s string) string {
	if r, ok := ParseGroupReply(s); ok {
		return r.Text
	}
	if f, ok := parseGroupFile(s); ok {
		return "📎 " + f.Name
	}
	if f, ok := parseGroupForward(s); ok {
		return f.Text
	}
	return s
}

// ChatGroupEnded is whether a room's status means this visor is out of it
// for good: left, deleted, banned or removed. Such a room can be forgotten.
func ChatGroupEnded(status string) bool {
	switch status {
	case "left", "revoked", "banned", "removed":
		return true
	}
	return false
}

// EndedCount is how many rooms the list hides as ended.
func (c Chat) EndedCount() int {
	n := 0
	for _, g := range c.Groups {
		if ChatGroupEnded(string(g.Status)) {
			n++
		}
	}
	return n
}

func (c Chat) endedQuery() string {
	if c.ShowEnded {
		return "&ended=1"
	}
	return ""
}

// The group message envelopes of skychat (group.go, forward.go). A delete tombstone hides an
// earlier message by the same author.
type groupFile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type groupForward struct {
	From string `json:"from,omitempty"`
	Text string `json:"text"`
}

type groupDelete struct {
	ToTSNano int64 `json:"to_ts_nano"`
}

type groupEnvelope struct {
	File    *groupFile    `json:"skychat_file,omitempty"`
	Forward *groupForward `json:"skychat_forward,omitempty"`
	Delete  *groupDelete  `json:"skychat_delete,omitempty"`
}

func parseGroupEnvelope(text, key string) (groupEnvelope, bool) {
	t := strings.TrimSpace(text)
	if t == "" || t[0] != '{' || !strings.Contains(t, key) {
		return groupEnvelope{}, false
	}
	var env groupEnvelope
	if err := json.Unmarshal([]byte(t), &env); err != nil {
		return groupEnvelope{}, false
	}
	return env, true
}

func parseGroupFile(text string) (groupFile, bool) {
	env, ok := parseGroupEnvelope(text, "skychat_file")
	if !ok || env.File == nil || env.File.ID == "" {
		return groupFile{}, false
	}
	return *env.File, true
}

func parseGroupForward(text string) (groupForward, bool) {
	env, ok := parseGroupEnvelope(text, "skychat_forward")
	if !ok || env.Forward == nil {
		return groupForward{}, false
	}
	return *env.Forward, true
}

func parseGroupDelete(text string) (groupDelete, bool) {
	env, ok := parseGroupEnvelope(text, "skychat_delete")
	if !ok || env.Delete == nil || env.Delete.ToTSNano == 0 {
		return groupDelete{}, false
	}
	return *env.Delete, true
}

func isGroupReply(s string) bool   { _, ok := ParseGroupReply(s); return ok }
func isGroupFile(s string) bool    { _, ok := parseGroupFile(s); return ok }
func isGroupForward(s string) bool { _, ok := parseGroupForward(s); return ok }

// chatTSAttr names a room message for delete for everyone, "" for a direct one.
func chatTSAttr(l ChatLine) string {
	if l.TSNano == 0 {
		return ""
	}
	return strconv.FormatInt(l.TSNano, 10)
}

// ForwardBody wraps text in the {"skychat_forward":...} envelope of skychat's forward.go,
// which skychat reads in direct chats and rooms.
func ForwardBody(text string) (string, error) {
	b, err := json.Marshal(groupEnvelope{Forward: &groupForward{Text: text}})
	return string(b), err
}

// ForwardRows are the chats a message can be forwarded to: Saved Messages and
// every listed chat but the rooms this visor is pending, declined or out of.
func (c Chat) ForwardRows() []ChatRow {
	var out []ChatRow
	if c.SavedName != "" {
		out = append(out, c.savedRow())
	}
	for _, r := range c.ListRows() {
		if r.Disabled == "" && r.roleAttr() != "ended" && (r.ID != c.PK || c.SavedName == "") {
			out = append(out, r)
		}
	}
	return out
}

// GroupDeleteBody is the tombstone that hides this visor's message tsNano
// for everyone in the group.
func GroupDeleteBody(tsNano int64) (string, error) {
	b, err := json.Marshal(groupEnvelope{Delete: &groupDelete{ToTSNano: tsNano}})
	return string(b), err
}

// ChatPrivacy is who may message this visor, skychat's /privacy.
type ChatPrivacy struct {
	Approval bool     `json:"approval"`
	Blocked  []string `json:"blocked"`
	Requests []string `json:"requests"`
}

// Requesting is whether pk's messages wait to be accepted or blocked.
func (p *ChatPrivacy) Requesting(pk string) bool { return p != nil && slices.Contains(p.Requests, pk) }

// BlockedKey is whether pk is blocked.
func (p *ChatPrivacy) BlockedKey(pk string) bool { return p != nil && slices.Contains(p.Blocked, pk) }

// ChatHit is one message skychat's /search found.
type ChatHit struct {
	Peer     string    `json:"peer,omitempty"`
	GroupID  string    `json:"group_id,omitempty"`
	From     string    `json:"from,omitempty"`
	Outgoing bool      `json:"outgoing,omitempty"`
	Text     string    `json:"text"`
	TS       time.Time `json:"ts"`
}

// HitHref opens the conversation a hit belongs to.
func (c Chat) HitHref(h ChatHit) string {
	if h.GroupID != "" {
		return c.url("?mode=groups&ended=1&group=" + h.GroupID)
	}
	return c.url("?mode=dm&peer=" + h.Peer)
}

// HitTitle names the conversation a hit belongs to.
func (c Chat) HitTitle(h ChatHit) string {
	if h.GroupID != "" {
		for _, g := range c.Groups {
			if g.ID == h.GroupID {
				return g.Name
			}
		}
		return h.GroupID
	}
	if n := c.NameOf(h.Peer); n != "" {
		return n
	}
	return h.Peer
}

// b01Approval is the privacy action that flips approval.
func b01Approval(on bool) string {
	if on {
		return "approval-off"
	}
	return "approval-on"
}

// MyRole is this visor's role in the open room: owner, admin from the
// room's admin list, or member.
func (c Chat) MyRole() string {
	if c.Group == nil {
		return ""
	}
	if c.Owner() {
		return "owner"
	}
	for _, a := range c.Group.Admins {
		if a.Hex() == c.PK {
			return "admin"
		}
	}
	return string(c.Group.Role)
}

// LabelOf is how the page names a key: its contact or profile name, else
// the whole key.
func (c Chat) LabelOf(pk string) string {
	if n := c.NameOf(pk); n != "" {
		return n
	}
	return pk
}

// ChatTextPart is a piece of a bubble's text: plain text, a mention of PK
// written as @ and its label, or a link to URL.
type ChatTextPart struct {
	Text string
	PK   string
	URL  string
}

// TextParts splits a message into text, links and, in a room, mentions
// (skychatgroup.MentionParts).
func (c Chat) TextParts(text string) []ChatTextPart {
	var out []ChatTextPart
	for _, p := range c.mentionParts(text) {
		if p.PK != "" {
			out = append(out, p)
			continue
		}
		out = append(out, chatLinkParts(p.Text)...)
	}
	return out
}

// mentionParts splits a room message into text and mentions. A direct
// message is all text.
func (c Chat) mentionParts(text string) []ChatTextPart {
	if c.Mode != "groups" {
		return []ChatTextPart{{Text: text}}
	}
	ps := skychatgroup.MentionParts(text)
	out := make([]ChatTextPart, 0, len(ps))
	for _, p := range ps {
		if p.PK.Null() {
			out = append(out, ChatTextPart{Text: p.Text})
			continue
		}
		pk := p.PK.Hex()
		out = append(out, ChatTextPart{Text: skychatgroup.MentionPrefix + c.LabelOf(pk), PK: pk})
	}
	return out
}

// MentionNamed is text with each mention written as @ and its label, for a
// preview or a quote.
func (c Chat) MentionNamed(text string) string {
	if !strings.Contains(text, skychatgroup.MentionPrefix) {
		return text
	}
	var b strings.Builder
	for _, p := range c.mentionParts(text) {
		b.WriteString(p.Text)
	}
	return b.String()
}

// mentionsMe is whether a room message mentions this visor.
func (c Chat) mentionsMe(text string) bool {
	var pk cipher.PubKey
	return pk.Set(c.PK) == nil && skychatgroup.MentionIncludes(text, pk)
}

// MentionRows are the members the composer offers after @, this visor left
// out.
func (c Chat) MentionRows() []ChatMember {
	var out []ChatMember
	for _, m := range c.MemberRows() {
		if !m.Self {
			out = append(out, m)
		}
	}
	return out
}

// ChatMentionPick is a member the composer offered and the label it wrote
// after @ in the draft.
type ChatMentionPick struct {
	PK   string `json:"pk"`
	Name string `json:"name"`
}

// GroupMentionBody turns each picked member's @label into its mention, longest labels first.
// A label followed by a letter or digit is part of a longer word.
func GroupMentionBody(text, picks string) string {
	var ps []ChatMentionPick
	if picks == "" || json.Unmarshal([]byte(picks), &ps) != nil {
		return text
	}
	sort.SliceStable(ps, func(i, j int) bool { return len(ps[i].Name) > len(ps[j].Name) })
	for _, p := range ps {
		var pk cipher.PubKey
		if strings.TrimSpace(p.Name) == "" || pk.Set(p.PK) != nil {
			continue
		}
		text = chatMentionReplace(text, skychatgroup.MentionPrefix+p.Name, skychatgroup.MentionText(pk))
	}
	return text
}

func chatMentionReplace(text, label, mention string) string {
	var b strings.Builder
	for {
		i := strings.Index(text, label)
		if i < 0 {
			b.WriteString(text)
			return b.String()
		}
		end := i + len(label)
		next, _ := utf8.DecodeRuneInString(text[end:])
		b.WriteString(text[:i])
		if end < len(text) && (unicode.IsLetter(next) || unicode.IsDigit(next)) {
			b.WriteString(label)
		} else {
			b.WriteString(mention)
		}
		text = text[end:]
	}
}

// chatBridgePrefix mirrors bridge.TelegramPrefix (pkg/skychat/bridge), which
// starts each line the Telegram bridge relays into a room.
const chatBridgePrefix = "[TG] "

// ChatBridgeName is the Telegram sender of a line the bridge relayed as
// "[TG] Name: text" or "[TG] Name (reply to …): text", or "".
func ChatBridgeName(text string) string {
	rest, ok := strings.CutPrefix(text, chatBridgePrefix)
	if !ok {
		return ""
	}
	end := strings.Index(rest, ": ")
	if r := strings.Index(rest, " (reply to "); r >= 0 && (end < 0 || r < end) {
		end = r
	}
	if end <= 0 {
		return ""
	}
	return chatClip(rest[:end], 64)
}

// RoleOf is pk's role in the open room: owner, admin or member, or "" when
// no room is open or pk is not in it.
func (c Chat) RoleOf(pk string) string {
	for _, m := range c.MemberRows() {
		if m.PK == pk {
			if m.Role == "" {
				return "member"
			}
			return m.Role
		}
	}
	return ""
}

// chatAddress is the skychat:// address of pk's direct chat, or "".
func chatAddress(pk string) string {
	var k cipher.PubKey
	if k.Set(pk) != nil {
		return ""
	}
	return skychataddr.DM(k).String()
}

// infoURL is the profile panel of pk, opened from a message in the open
// room, where bridgeName is the Telegram sender the message names.
func (c Chat) infoURL(pk, bridgeName string) string {
	q := url.Values{"peer": {pk}}
	if c.Group != nil {
		q.Set("group", c.Group.ID)
	}
	if bridgeName != "" {
		q.Set("bridge", bridgeName)
	}
	return c.url("/info?" + q.Encode())
}

// mentionPickOf is the composer's pick of pk, for the profile panel.
func (c Chat) mentionPickOf(pk string) string {
	return c.mentionPickJSON(ChatMember{PK: pk})
}

// MentionAllowed is whether the profile panel may offer to mention pk in
// the open room's composer.
func (c Chat) MentionAllowed(pk string) bool {
	return c.Group != nil && c.BridgeName == "" && pk != c.PK && c.Group.CanPost && c.RoleOf(pk) != ""
}
