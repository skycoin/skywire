// Package group pkg/skychat/group/permissions.go c3-app-chat
// what members may post, and slow mode.
//
// One admin-signed ModOpPermissions record carries the whole state: a
// bitmask of member rights and the slow mode interval. It sits at the
// stable path mod/perm, so republishing overwrites rather than grows the
// feed, and the newest IssuedAt wins. Admins are exempt from all of it.
//
// Enforcement is cooperative, like mute. Every honest reader drops a
// member leaf that needs a right the group withholds, admins drop it before
// they mirror it, and the sender's composer refuses it with a reason. Both
// rules apply only to leaves dated at or after the record, so changing a
// setting never rewrites history.
//
// Slow mode is decided per fixed window. The windows start at the Unix
// epoch and last one interval, and a member's first message in a window is
// the one that counts. Every reader sees the same windows and the same
// signed timestamps, so every reader reaches the same verdict. A reader
// only counts an earlier leaf that passes the other gates, because an
// admin that dropped it did not mirror it.
package group

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
)

// MemberPermissions is the set of rights a group grants its non-admin
// members, one bit per right.
type MemberPermissions uint32

// The member rights. Media kinds follow what skychat can send. Polls,
// stickers, reactions and tags have no skychat counterpart. GIFs are
// images.
const (
	PermSendMessages MemberPermissions = 1 << iota
	PermSendPhotos
	PermSendVideos
	PermSendVideoMessages
	PermSendMusic
	PermSendVoiceMessages
	PermSendFiles
	PermEmbedLinks
	PermAddMembers
	PermPinMessages
	PermChangeInfo

	// PermissionsAll is every defined right.
	PermissionsAll = PermChangeInfo<<1 - 1

	// PermissionsDefault is what a group grants until an admin sets
	// otherwise: everything members could already do before this record
	// existed. Adding members, pinning and renaming stay with admins.
	PermissionsDefault = PermSendMessages | PermSendPhotos | PermSendVideos |
		PermSendVideoMessages | PermSendMusic | PermSendVoiceMessages |
		PermSendFiles | PermEmbedLinks
)

// PermissionNames maps each right to its name on the CLI, the RPC and in
// the UI, in display order.
var PermissionNames = []struct {
	Name string
	Perm MemberPermissions
}{
	{"send_messages", PermSendMessages},
	{"photos", PermSendPhotos},
	{"videos", PermSendVideos},
	{"video_messages", PermSendVideoMessages},
	{"music", PermSendMusic},
	{"voice_messages", PermSendVoiceMessages},
	{"files", PermSendFiles},
	{"links", PermEmbedLinks},
	{"add_members", PermAddMembers},
	{"pin_messages", PermPinMessages},
	{"change_info", PermChangeInfo},
}

// PermissionByName returns the right called name.
func PermissionByName(name string) (MemberPermissions, bool) {
	for _, p := range PermissionNames {
		if p.Name == name {
			return p.Perm, true
		}
	}
	return 0, false
}

// Map returns the rights as name to granted.
func (p MemberPermissions) Map() map[string]bool {
	out := make(map[string]bool, len(PermissionNames))
	for _, n := range PermissionNames {
		out[n.Name] = p&n.Perm != 0
	}
	return out
}

// permissionBlockReasons say why a member may not post a kind of message.
var permissionBlockReasons = map[MemberPermissions]string{
	PermSendMessages:      "members can't send messages in this group",
	PermSendPhotos:        "members can't send photos in this group",
	PermSendVideos:        "members can't send videos in this group",
	PermSendVideoMessages: "members can't send video messages in this group",
	PermSendMusic:         "members can't send music in this group",
	PermSendVoiceMessages: "members can't send voice messages in this group",
	PermSendFiles:         "members can't send files in this group",
	PermEmbedLinks:        "members can't send links in this group",
}

// SlowModeIntervals are the slow mode settings an admin can pick, in
// seconds. Zero is off. Each divides a day, so a window never straddles
// the day directories messages are stored under.
var SlowModeIntervals = []uint32{0, 10, 30, 60, 300, 900, 3600}

// SlowModeValid reports whether sec is one of SlowModeIntervals.
func SlowModeValid(sec uint32) bool {
	for _, v := range SlowModeIntervals {
		if v == sec {
			return true
		}
	}
	return false
}

// ErrPermissionsNotAdmin is returned when a non-admin sets permissions.
var ErrPermissionsNotAdmin = errors.New("group: only admins can change member permissions")

// permissionsPath is the stable feed path of the permissions record.
const permissionsPath = ModerationPathPrefix + "/perm"

// Permissions returns the rights the group grants its members.
func (r Record) Permissions() MemberPermissions {
	if !r.MemberPermissionsSet {
		return PermissionsDefault
	}
	return r.MemberPermissions & PermissionsAll
}

// MemberMay reports whether pk holds perm: admins always do.
func (r Record) MemberMay(pk cipher.PubKey, perm MemberPermissions) bool {
	return r.AdministeredBy(pk) || r.Permissions()&perm == perm
}

// linkPattern matches what a reader would take for a link.
var linkPattern = regexp.MustCompile(`(?i)(https?://|www\.)\S`)

// contentEnvelope is the union of the skychat bodies that wrap or replace
// plain text. Only the fields that decide a message's kind are decoded.
type contentEnvelope struct {
	File *struct {
		Name string `json:"name"`
	} `json:"skychat_file"`
	Reply *struct {
		Text string `json:"text"`
	} `json:"skychat_reply"`
	Forward *struct {
		Text string `json:"text"`
	} `json:"skychat_forward"`
	Delete *struct {
		ToTSNano int64 `json:"to_ts_nano"`
	} `json:"skychat_delete"`
}

// PermissionsNeeded returns the rights a member needs to post text, a
// message body as it sits on the feed. A delete tombstone needs none.
func PermissionsNeeded(text string) MemberPermissions {
	return permissionsNeeded(text, 0)
}

func permissionsNeeded(text string, depth int) MemberPermissions {
	t := strings.TrimSpace(text)
	if depth < 3 && strings.HasPrefix(t, "{") && strings.Contains(t, "skychat_") {
		var env contentEnvelope
		if json.Unmarshal([]byte(t), &env) == nil {
			switch {
			case env.File != nil:
				return fileKindPermission(env.File.Name)
			case env.Reply != nil:
				return permissionsNeeded(env.Reply.Text, depth+1)
			case env.Forward != nil:
				return permissionsNeeded(env.Forward.Text, depth+1)
			case env.Delete != nil:
				return 0
			}
		}
	}
	if linkPattern.MatchString(t) {
		return PermSendMessages | PermEmbedLinks
	}
	return PermSendMessages
}

var (
	voiceMessageName = regexp.MustCompile(`(?i)^voice-\d`)
	videoMessageName = regexp.MustCompile(`(?i)^video-(sq-)?\d`)
)

// fileKindPermission maps a file name to its media right, using the same
// extensions and recorded clip names the skychat UI uses to render it.
func fileKindPermission(name string) MemberPermissions {
	base := path.Base(strings.ReplaceAll(name, "\\", "/"))
	switch strings.ToLower(path.Ext(base)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".svg", ".avif":
		return PermSendPhotos
	case ".mp4", ".m4v", ".webm", ".ogv", ".mov", ".mkv":
		if videoMessageName.MatchString(base) {
			return PermSendVideoMessages
		}
		return PermSendVideos
	case ".mp3", ".ogg", ".oga", ".opus", ".wav", ".m4a", ".aac", ".flac", ".weba":
		if voiceMessageName.MatchString(base) {
			return PermSendVoiceMessages
		}
		return PermSendMusic
	}
	return PermSendFiles
}

// permissionsBlock is why a member holding granted may not post a message
// needing need, or "" when it may.
func permissionsBlock(granted, need MemberPermissions) string {
	missing := need &^ granted
	if missing == 0 {
		return ""
	}
	if missing&PermSendMessages != 0 {
		return permissionBlockReasons[PermSendMessages]
	}
	for _, p := range PermissionNames {
		if missing&p.Perm != 0 {
			return permissionBlockReasons[p.Perm]
		}
	}
	return "not permitted in this group"
}

// slowModeWindowStart is the start of the slow mode window ts falls in.
func slowModeWindowStart(ts time.Time, sec uint32) int64 {
	n := ts.UnixNano()
	w := int64(sec) * int64(time.Second)
	start := n - n%w
	if n < 0 && n%w != 0 {
		start -= w
	}
	return start
}

// permissionsStateLocked returns the live permission state. Caller holds
// membersMu.
func (s *Session) permissionsStateLocked() (MemberPermissions, uint32, time.Time) {
	r := s.cfg.Record
	return r.Permissions(), r.SlowModeSec, r.PermissionsSince
}

// leafPostBlock is the reader gate for permissions and slow mode: why a
// verified leaf from a member may not be shown, or "" when it may. msg may
// still be sealed, and is opened only when a rule needs its body.
func (s *Session) leafPostBlock(msg Message) string {
	s.membersMu.RLock()
	admin := s.cfg.Record.AdministeredBy(msg.SenderPK)
	granted, slow, since := s.permissionsStateLocked()
	s.membersMu.RUnlock()
	if admin || (granted&PermissionsDefault == PermissionsDefault && slow == 0) || !afterOrEqual(msg.TS, since) {
		return ""
	}
	text, ok := s.leafText(msg)
	if !ok {
		return ""
	}
	need := PermissionsNeeded(text)
	if why := permissionsBlock(granted, need); why != "" {
		return why
	}
	if slow > 0 && need != 0 && s.slowModeEarlierLeaf(msg.SenderPK, msg.TS, slow) {
		return "slow mode"
	}
	return ""
}

// slowModeEarlierLeaf reports whether any feed this session holds has a
// message from sender earlier than ts in the same slow mode window, which
// would itself be shown.
func (s *Session) slowModeEarlierLeaf(sender cipher.PubKey, ts time.Time, sec uint32) bool {
	start := slowModeWindowStart(ts, sec)
	end := ts.UnixNano()
	day := messagePath(sender, ts, 0)
	prefix := day[:strings.LastIndexByte(day, '/')]
	prefix = prefix[:strings.LastIndexByte(prefix, '/')]
	var earlier []Message
	walk := func(_ string, value []byte) bool {
		var m Message
		if json.Unmarshal(value, &m) != nil || m.SenderPK != sender || Heartbeat(m) {
			return true
		}
		if n := m.TS.UnixNano(); n >= start && n < end {
			earlier = append(earlier, m)
		}
		return true
	}
	s.leafWalkAll(prefix, walk)
	granted, _, _ := func() (MemberPermissions, uint32, time.Time) {
		s.membersMu.RLock()
		defer s.membersMu.RUnlock()
		return s.permissionsStateLocked()
	}()
	for _, m := range earlier {
		if VerifyMessage(m) != nil {
			continue
		}
		if ok, _ := s.senderAllowedToPost(m.SenderPK, m.TS); !ok || s.leafRemoved(m) {
			continue
		}
		text, ok := s.leafText(m)
		if !ok {
			continue
		}
		if need := PermissionsNeeded(text); need != 0 && permissionsBlock(granted, need) == "" {
			return true
		}
	}
	return false
}

// leafWalkAll walks prefix on every tree this session holds: its own feed,
// the legacy owner feed and every peer feed.
func (s *Session) leafWalkAll(prefix string, f func(path string, value []byte) bool) {
	if s.pub != nil {
		s.pub.Walk(prefix, f)
	}
	if s.sub != nil {
		s.sub.Walk(prefix, f)
	}
	s.peerSubsMu.RLock()
	subs := make([]*treestore.Subscriber, 0, len(s.peerSubs))
	for _, ps := range s.peerSubs {
		subs = append(subs, ps)
	}
	s.peerSubsMu.RUnlock()
	for _, ps := range subs {
		ps.Walk(prefix, f)
	}
}

// SlowModeWait is how long this visor must wait before its next message
// is shown, or zero.
func (s *Session) SlowModeWait() time.Duration {
	return s.slowModeWaitAt(time.Now().UTC())
}

func (s *Session) slowModeWaitAt(now time.Time) time.Duration {
	s.membersMu.RLock()
	admin := s.cfg.Record.AdministeredBy(s.cfg.MyPK)
	_, slow, _ := s.permissionsStateLocked()
	s.membersMu.RUnlock()
	if admin || slow == 0 || s.pub == nil {
		return 0
	}
	start := slowModeWindowStart(now, slow)
	day := messagePath(s.cfg.MyPK, now, 0)
	prefix := day[:strings.LastIndexByte(day, '/')]
	prefix = prefix[:strings.LastIndexByte(prefix, '/')]
	sent := false
	s.pub.Walk(prefix, func(_ string, value []byte) bool {
		var m Message
		if json.Unmarshal(value, &m) != nil || m.SenderPK != s.cfg.MyPK || Heartbeat(m) {
			return true
		}
		if n := m.TS.UnixNano(); n >= start && n <= now.UnixNano() {
			if text, ok := s.leafText(m); ok && PermissionsNeeded(text) != 0 {
				sent = true
				return false
			}
		}
		return true
	})
	if !sent {
		return 0
	}
	return time.Duration(start + int64(slow)*int64(time.Second) - now.UnixNano())
}

// CanPostText is the send-side gate for one message body: whether this
// visor may post text now, and why not.
func (s *Session) CanPostText(text string) (bool, string) {
	if ok, why := s.CanPostLocally(); !ok {
		return false, why
	}
	s.membersMu.RLock()
	admin := s.cfg.Record.AdministeredBy(s.cfg.MyPK)
	granted, _, _ := s.permissionsStateLocked()
	s.membersMu.RUnlock()
	if admin {
		return true, ""
	}
	need := PermissionsNeeded(text)
	if why := permissionsBlock(granted, need); why != "" {
		return false, why
	}
	if need != 0 {
		if wait := s.SlowModeWait(); wait > 0 {
			return false, fmt.Sprintf("slow mode is on: wait %s", wait.Round(time.Second))
		}
	}
	return true, ""
}

// permissionsApplyLocked applies a verified ModOpPermissions record when it
// is newer than the state held. Caller holds membersMu.
func (s *Session) permissionsApplyLocked(m ModerationMutation) bool {
	r := &s.cfg.Record
	if r.MemberPermissionsSet && !m.IssuedAt.After(r.PermissionsSince) {
		return false
	}
	r.MemberPermissions = m.Permissions
	r.MemberPermissionsSet = true
	r.SlowModeSec = m.SlowModeSec
	r.PermissionsSince = m.IssuedAt.UTC()
	return true
}

// PublishPermissions signs the member permissions and slow mode interval,
// writes them to this session's feed and applies them here. Admin only.
func (s *Session) PublishPermissions(perms MemberPermissions, slowSec uint32) error {
	return s.publishPermissionsAt(perms, slowSec, time.Now().UTC(), true)
}

func (s *Session) publishPermissionsAt(perms MemberPermissions, slowSec uint32, at time.Time, apply bool) error {
	if s == nil || s.pub == nil {
		return errors.New("group: PublishPermissions: no live publisher")
	}
	s.membersMu.RLock()
	admin := s.cfg.Record.AdministeredBy(s.cfg.MyPK)
	s.membersMu.RUnlock()
	if !admin {
		return ErrPermissionsNotAdmin
	}
	m := ModerationMutation{Op: ModOpPermissions, IssuedAt: at.UTC(), Permissions: perms, SlowModeSec: slowSec}
	if err := s.modRecordPut(&m, permissionsPath); err != nil {
		return fmt.Errorf("group: PublishPermissions: %w", err)
	}
	if !apply {
		return nil
	}
	s.membersMu.Lock()
	changed := s.permissionsApplyLocked(m)
	st := s.moderationLocked()
	s.membersMu.Unlock()
	if changed && s.onModChange != nil {
		s.onModChange(st)
	}
	return nil
}

// modRecordPut signs m as this visor, seals it for an encrypted group and
// writes it at path on this session's feed. m.GroupID is filled in.
func (s *Session) modRecordPut(m *ModerationMutation, at string) error {
	gid, err := uuid.Parse(s.cfg.Record.ID)
	if err != nil {
		return err
	}
	m.GroupID = gid
	if err := SignMod(m, s.cfg.MySK); err != nil {
		return fmt.Errorf("sign: %w", err)
	}
	body, err := MarshalMod(*m)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	if body, err = s.sealGossipBody(body); err != nil {
		return fmt.Errorf("seal: %w", err)
	}
	if err := s.pub.Put(at, body); err != nil {
		return fmt.Errorf("put %s: %w", at, err)
	}
	return nil
}

// PostingLimits is what a group lets this visor post right now, for a
// composer to lock or hide what is not allowed.
type PostingLimits struct {
	// Block is why this visor cannot post at all, or "".
	Block string `json:"block,omitempty"`
	// Admin is true when the member rules do not apply.
	Admin bool `json:"admin"`
	// Permissions are the member rights by name.
	Permissions map[string]bool `json:"permissions"`
	// SlowModeSec is the slow mode interval, zero when off.
	SlowModeSec uint32 `json:"slow_mode_sec"`
	// SlowModeWaitMs is how long until this visor may post again.
	SlowModeWaitMs int64 `json:"slow_mode_wait_ms"`
}

// PostingLimits reports what this session may post.
func (s *Session) PostingLimits() PostingLimits {
	_, block := s.CanPostLocally()
	s.membersMu.RLock()
	admin := s.cfg.Record.AdministeredBy(s.cfg.MyPK)
	granted, slow, _ := s.permissionsStateLocked()
	s.membersMu.RUnlock()
	return PostingLimits{
		Block:          block,
		Admin:          admin,
		Permissions:    granted.Map(),
		SlowModeSec:    slow,
		SlowModeWaitMs: s.SlowModeWait().Milliseconds(),
	}
}

// PostingLimits reports what this visor may post in group id.
func (m *Manager) PostingLimits(id string) (PostingLimits, error) {
	m.mu.RLock()
	sess, live := m.sessions[id]
	m.mu.RUnlock()
	if live {
		return sess.PostingLimits(), nil
	}
	r, ok, err := m.store.Get(id)
	if err != nil {
		return PostingLimits{}, err
	}
	if !ok {
		return PostingLimits{}, fmt.Errorf("group: PostingLimits: no record for %s", id)
	}
	_, block := r.CanPost(m.myPK)
	return PostingLimits{
		Block:       block,
		Admin:       r.AdministeredBy(m.myPK),
		Permissions: r.Permissions().Map(),
		SlowModeSec: r.SlowModeSec,
	}, nil
}

// SetPermissions sets the member rights and slow mode interval of group id.
// Admin only.
func (m *Manager) SetPermissions(id string, perms MemberPermissions, slowSec uint32) (Record, error) {
	if perms&^PermissionsAll != 0 {
		return Record{}, fmt.Errorf("group: SetPermissions: unknown permission bits %#x", uint32(perms&^PermissionsAll))
	}
	if !SlowModeValid(slowSec) {
		return Record{}, fmt.Errorf("group: SetPermissions: slow mode must be one of %v seconds", SlowModeIntervals)
	}
	r, ok, err := m.store.Get(id)
	if err != nil {
		return Record{}, fmt.Errorf("group: SetPermissions: get: %w", err)
	}
	if !ok {
		return Record{}, fmt.Errorf("group: SetPermissions: no record for %s", id)
	}
	if !r.AdministeredBy(m.myPK) {
		return Record{}, ErrPermissionsNotAdmin
	}
	m.mu.RLock()
	sess, live := m.sessions[id]
	m.mu.RUnlock()
	if !live {
		return Record{}, fmt.Errorf("group: SetPermissions: no live session for %s", id)
	}
	if err := sess.PublishPermissions(perms, slowSec); err != nil {
		return Record{}, err
	}
	r, _, err = m.store.Get(id)
	return r, err
}

// ParseSlowMode reads a slow mode setting: "off", "0", a Go duration such
// as "30s" or "1h", or a bare number of seconds.
func ParseSlowMode(v string) (uint32, error) {
	v = strings.TrimSpace(strings.ToLower(v))
	var sec uint32
	switch v {
	case "", "off", "0":
		return 0, nil
	default:
		if d, err := time.ParseDuration(v); err == nil {
			sec = uint32(d / time.Second) //nolint:gosec // checked against SlowModeIntervals below
		} else if _, err := fmt.Sscanf(v, "%d", &sec); err != nil {
			return 0, fmt.Errorf("slow mode %q: use off or one of 10s, 30s, 1m, 5m, 15m, 1h", v)
		}
	}
	if !SlowModeValid(sec) {
		return 0, fmt.Errorf("slow mode %q: use off or one of 10s, 30s, 1m, 5m, 15m, 1h", v)
	}
	return sec, nil
}
