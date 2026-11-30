// Package group pkg/skychat/group/message_pin.go c3-app-chat
// pinned messages.
//
// A pin or unpin is a ModerationMutation with ModOpMessagePin or
// ModOpMessageUnpin. It names the message the way a remove record does, by
// sender, timestamp and body hash, and lives at the stable path
// mod/pin/<sender>/<ts>, so an unpin overwrites the pin it undoes. Visors
// that mirror leaves re-put a newly applied record verbatim.
//
// Admins may always pin. Members may when the group grants
// PermPinMessages. Only the founder may unpin a pin the founder made,
// matching the founder immunity of ban, mute and remove. The newest record
// for a message wins, so every reader converges on the same pins in the
// same order: newest first, at most PinnedMessagesCap of them.
//
// This is not the chat list pin in pkg/skychat/pin, which is one
// operator's own ordering of their chats.
package group

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// PinnedMessagesCap bounds the pins a group shows. Pinning one more drops
// the oldest from view.
const PinnedMessagesCap = 20

// pinRecordsCap bounds Record.PinnedMessages, unpinned entries included.
// They are kept so a stale pin arriving late cannot undo a newer unpin.
const pinRecordsCap = 256

// pinPathPrefix is where pin records go on a feed. Under
// ModerationPathPrefix so older readers hand it to the moderation
// reconciler, which drops the unknown op.
const pinPathPrefix = ModerationPathPrefix + "/pin"

// ErrPinNotPermitted is returned when a member of a group that does not
// let members pin asks to pin or unpin.
var ErrPinNotPermitted = errors.New("group: members of this group can't pin messages")

// ErrPinFounder is returned when someone other than the founder tries to
// unpin a pin the founder made.
var ErrPinFounder = errors.New("group: only the founder can unpin the founder's pin")

// PinnedMessage is the latest pin or unpin of one message.
type PinnedMessage struct {
	SenderPK cipher.PubKey `json:"sender_pk"`
	TSNano   int64         `json:"ts_nano"`
	SHA256   string        `json:"sha256"`
	At       time.Time     `json:"at"`
	By       cipher.PubKey `json:"by"`
	Unpinned bool          `json:"unpinned,omitempty"`
}

// pinPath is the stable feed path of the pin record for one message.
func pinPath(sender cipher.PubKey, tsNano int64) string {
	return pinPathPrefix + "/" + sender.Hex() + "/" + strconv.FormatInt(tsNano, 10)
}

// Pins returns the pinned messages, newest first, at most
// PinnedMessagesCap.
func (r Record) Pins() []PinnedMessage {
	var out []PinnedMessage
	for _, p := range r.PinnedMessages {
		if !p.Unpinned {
			out = append(out, p)
		}
	}
	pinnedSort(out)
	if len(out) > PinnedMessagesCap {
		out = out[:PinnedMessagesCap]
	}
	return out
}

// pinnedSort orders pins newest first, breaking ties by sender and time so
// every reader lists them the same way.
func pinnedSort(list []PinnedMessage) {
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if !a.At.Equal(b.At) {
			return a.At.After(b.At)
		}
		if a.SenderPK != b.SenderPK {
			return a.SenderPK.Hex() < b.SenderPK.Hex()
		}
		return a.TSNano > b.TSNano
	})
}

func pinSameMessage(a, b PinnedMessage) bool {
	return a.SenderPK == b.SenderPK && a.TSNano == b.TSNano && a.SHA256 == b.SHA256
}

// pinNewer reports whether p should replace have. At a tie an unpin wins,
// so two readers holding both records agree.
func pinNewer(p, have PinnedMessage) bool {
	if p.At.Equal(have.At) {
		return p.Unpinned && !have.Unpinned
	}
	return p.At.After(have.At)
}

// pinsMerge returns list with p applied, and whether it changed. ownerPK is
// the founder, whose pins only the founder can undo.
func pinsMerge(list []PinnedMessage, p PinnedMessage, ownerPK cipher.PubKey) ([]PinnedMessage, bool) {
	for i, have := range list {
		if !pinSameMessage(have, p) {
			continue
		}
		if !pinNewer(p, have) {
			return list, false
		}
		if p.Unpinned && !have.Unpinned && have.By == ownerPK && p.By != ownerPK {
			return list, false
		}
		out := append([]PinnedMessage(nil), list...)
		out[i] = p
		return out, true
	}
	out := append(append([]PinnedMessage(nil), list...), p)
	if len(out) > pinRecordsCap {
		pinnedSort(out)
		out = out[:pinRecordsCap]
	}
	return out, true
}

// pinsUnion merges every entry of b into a.
func pinsUnion(a, b []PinnedMessage, ownerPK cipher.PubKey) []PinnedMessage {
	out := append([]PinnedMessage(nil), a...)
	for _, p := range b {
		out, _ = pinsMerge(out, p, ownerPK)
	}
	return out
}

func pinOf(m ModerationMutation) PinnedMessage {
	return PinnedMessage{
		SenderPK: m.PeerPK,
		TSNano:   m.MessageTSNano,
		SHA256:   m.MessageSHA256,
		At:       m.IssuedAt.UTC(),
		By:       m.IssuerPK,
		Unpinned: m.Op == ModOpMessageUnpin,
	}
}

// pinIssuerAllowedLocked reports whether pk may pin: an admin, or a member
// in good standing of a group that lets members pin. Caller holds
// membersMu.
func (s *Session) pinIssuerAllowedLocked(pk cipher.PubKey) bool {
	return s.memberMayLocked(pk, PermPinMessages)
}

// memberMayLocked reports whether pk holds perm: an admin, or a current
// member that is neither banned nor muted. Caller holds membersMu.
func (s *Session) memberMayLocked(pk cipher.PubKey, perm MemberPermissions) bool {
	r := s.cfg.Record
	if r.AdministeredBy(pk) {
		return true
	}
	if !containsPK(r.Members, pk) || s.isBannedLocked(pk) || s.isMutedLocked(pk) {
		return false
	}
	return r.Permissions()&perm == perm
}

// pinApplyLocked applies a verified pin record. Caller holds membersMu.
func (s *Session) pinApplyLocked(m ModerationMutation) bool {
	if !s.pinIssuerAllowedLocked(m.IssuerPK) {
		return false
	}
	list, changed := pinsMerge(s.cfg.Record.PinnedMessages, pinOf(m), s.cfg.Record.OwnerPK)
	if changed {
		s.cfg.Record.PinnedMessages = list
	}
	return changed
}

// Pins returns the pinned messages this session knows, newest first.
func (s *Session) Pins() []PinnedMessage {
	s.membersMu.RLock()
	defer s.membersMu.RUnlock()
	return s.cfg.Record.Pins()
}

// PublishPin signs a pin (or, with pin false, an unpin) of the message from
// sender at tsNano with body hash sha, writes it to this session's feed and
// applies it here.
func (s *Session) PublishPin(sender cipher.PubKey, tsNano int64, sha string, pin bool) error {
	return s.publishPinAt(sender, tsNano, sha, pin, time.Now().UTC(), true)
}

func (s *Session) publishPinAt(sender cipher.PubKey, tsNano int64, sha string, pin bool, at time.Time, apply bool) error {
	if s == nil || s.pub == nil {
		return errors.New("group: PublishPin: no live publisher")
	}
	s.membersMu.RLock()
	allowed := s.pinIssuerAllowedLocked(s.cfg.MyPK)
	founderPin := false
	for _, p := range s.cfg.Record.PinnedMessages {
		if p.SenderPK == sender && p.TSNano == tsNano && p.SHA256 == sha && !p.Unpinned {
			founderPin = p.By == s.cfg.Record.OwnerPK
		}
	}
	notFounder := s.cfg.MyPK != s.cfg.Record.OwnerPK
	s.membersMu.RUnlock()
	if !allowed {
		return ErrPinNotPermitted
	}
	if !pin && founderPin && notFounder {
		return ErrPinFounder
	}
	op := ModOpMessagePin
	if !pin {
		op = ModOpMessageUnpin
	}
	m := ModerationMutation{Op: op, PeerPK: sender, IssuedAt: at.UTC(), MessageTSNano: tsNano, MessageSHA256: sha}
	if err := s.modRecordPut(&m, pinPath(sender, tsNano)); err != nil {
		return fmt.Errorf("group: PublishPin: %w", err)
	}
	if !apply {
		return nil
	}
	s.membersMu.Lock()
	changed := s.pinApplyLocked(m)
	st := s.moderationLocked()
	s.membersMu.Unlock()
	if changed && s.onModChange != nil {
		s.onModChange(st)
	}
	return nil
}

// pinsBroadcast re-puts the pin records this admin holds that its feed is
// missing, so a late joiner learns them from an admin it follows.
func (s *Session) pinsBroadcast(list []PinnedMessage) {
	for _, p := range list {
		if _, ok := s.pub.Get(pinPath(p.SenderPK, p.TSNano)); ok {
			continue
		}
		if err := s.publishPinAt(p.SenderPK, p.TSNano, p.SHA256, !p.Unpinned, p.At, false); err != nil {
			s.log.WithError(err).WithField("sender", p.SenderPK.String()).
				Debug("group: BroadcastModeration: pin publish failed")
		}
	}
}

// PinnedMessageText is a pin with the body of its message when this visor
// holds it.
type PinnedMessageText struct {
	PinnedMessage
	Text string `json:"text,omitempty"`
}

// Pins returns the pinned messages of group id, newest first, with their
// text where a feed this visor holds still has the message.
func (m *Manager) Pins(id string) ([]PinnedMessageText, error) {
	m.mu.RLock()
	sess, live := m.sessions[id]
	m.mu.RUnlock()
	var pins []PinnedMessage
	if live {
		pins = sess.Pins()
	} else {
		r, ok, err := m.store.Get(id)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("group: Pins: no record for %s", id)
		}
		pins = r.Pins()
	}
	out := make([]PinnedMessageText, 0, len(pins))
	for _, p := range pins {
		pt := PinnedMessageText{PinnedMessage: p}
		if live {
			if text, ok := sess.MessageText(p.SenderPK, p.TSNano); ok && MessageSHA256(text) == p.SHA256 {
				pt.Text = text
			}
		}
		out = append(out, pt)
	}
	return out, nil
}

// PinMessage pins the message from sender at tsNano with body text in
// group id. Admins may, and members when the group lets them.
func (m *Manager) PinMessage(id string, sender cipher.PubKey, tsNano int64, text string) error {
	sess, err := m.pinSession(id)
	if err != nil {
		return err
	}
	return sess.PublishPin(sender, tsNano, MessageSHA256(text), true)
}

// UnpinMessage unpins the message from sender at tsNano in group id.
func (m *Manager) UnpinMessage(id string, sender cipher.PubKey, tsNano int64) error {
	sess, err := m.pinSession(id)
	if err != nil {
		return err
	}
	for _, p := range sess.Pins() {
		if p.SenderPK == sender && p.TSNano == tsNano {
			return sess.PublishPin(sender, tsNano, p.SHA256, false)
		}
	}
	return fmt.Errorf("group: UnpinMessage: that message is not pinned")
}

func (m *Manager) pinSession(id string) (*Session, error) {
	r, ok, err := m.store.Get(id)
	if err != nil {
		return nil, fmt.Errorf("group: pin: get: %w", err)
	}
	if !ok {
		return nil, fmt.Errorf("group: pin: no record for %s", id)
	}
	if !r.MemberMay(m.myPK, PermPinMessages) {
		return nil, ErrPinNotPermitted
	}
	m.mu.RLock()
	sess, live := m.sessions[id]
	m.mu.RUnlock()
	if !live {
		return nil, fmt.Errorf("group: pin: no live session for %s", id)
	}
	return sess, nil
}
