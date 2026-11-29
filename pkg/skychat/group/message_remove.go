// Package group pkg/skychat/group/message_remove.go c3-app-chat
// admin "delete for everyone" of another member's message.
//
// The record is a ModerationMutation with ModOpMessageRemove. PeerPK is the
// sender, and MessageTSNano plus MessageSHA256 (of the plaintext body) pin
// one message, so a signed record can never be retargeted. It is applied
// only when issued by a current admin, and only the founder may remove a
// founder's message, matching the founder immunity of ban and mute.
//
// Unlike the other moderation leaves it lives at a stable path,
// mod/rm/<sender>/<ts>, so republishing it overwrites rather than grows the
// feed. Every visor that mirrors leaves also re-puts a newly applied record
// verbatim, so it spreads the same way the message did.
//
// Enforcement, once applied:
//   - every visor deletes the leaf from its own feed, which covers the
//     sender, admin aggregators and peer backfill mirrors
//   - the reader gate in applyUpdates drops the leaf before it is mirrored
//     or delivered, and ReplayHistoryThrough skips it
//   - the message removed handler lets the visor drop copies it already
//     delivered to its inbox and history store
//
// A member that already archived the message, or runs a client that
// ignores the record, keeps its copy. This is a moderation control, not
// erasure.
package group

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
)

// RemovedMessagesCap bounds Record.RemovedMessages. The oldest entry goes
// first. A message that old has normally been pruned from every honest
// feed already, so dropping its record costs little.
const RemovedMessagesCap = 1024

// removalPathPrefix is where message remove records go on a feed. Under
// ModerationPathPrefix so older readers route it to the moderation
// reconciler, which drops the unknown op.
const removalPathPrefix = ModerationPathPrefix + "/rm"

// ErrMessageRemoveNotAdmin is returned when a non-admin asks to remove a
// message. Members remove their own messages with Unsend.
var ErrMessageRemoveNotAdmin = errors.New("group: only admins can remove other members' messages; use unsend for your own")

// ErrMessageRemoveFounder is returned when a promoted admin tries to remove
// a message of the founder.
var ErrMessageRemoveFounder = errors.New("group: only the founder can remove the founder's messages")

// RemovedMessage is one message an admin deleted for everyone.
type RemovedMessage struct {
	SenderPK  cipher.PubKey `json:"sender_pk"`
	TSNano    int64         `json:"ts_nano"`
	SHA256    string        `json:"sha256"`
	RemovedAt time.Time     `json:"removed_at"`
	RemovedBy cipher.PubKey `json:"removed_by"`
}

// MessageSHA256 is the body hash a remove record pins: lower case hex of
// the SHA-256 of the plaintext text.
func MessageSHA256(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// removalPath is the stable feed path of the remove record for one message.
func removalPath(sender cipher.PubKey, tsNano int64) string {
	return removalPathPrefix + "/" + sender.Hex() + "/" + strconv.FormatInt(tsNano, 10)
}

// MessageRemoved reports whether the message from sender at ts with body
// text was removed by an admin.
func (r Record) MessageRemoved(sender cipher.PubKey, ts time.Time, text string) bool {
	return removedMessagesMatch(r.RemovedMessages, sender, ts.UnixNano(), func() (string, bool) { return text, true })
}

// removedMessagesMatch checks the list, computing the body only when a
// sender and timestamp match, so the common case never hashes or decrypts.
func removedMessagesMatch(list []RemovedMessage, sender cipher.PubKey, tsNano int64, body func() (string, bool)) bool {
	sha := ""
	for _, rm := range list {
		if rm.SenderPK != sender || rm.TSNano != tsNano {
			continue
		}
		if sha == "" {
			text, ok := body()
			if !ok {
				return false
			}
			sha = MessageSHA256(text)
		}
		if rm.SHA256 == sha {
			return true
		}
	}
	return false
}

// SetMessageRemovedHandler installs a callback run after a remove record is
// applied, so the visor can drop copies it already delivered.
func (s *Session) SetMessageRemovedHandler(f func(RemovedMessage)) {
	s.onMessageRemoved = f
}

// RemovedMessages returns the removed messages this session knows.
func (s *Session) RemovedMessages() []RemovedMessage {
	s.membersMu.RLock()
	defer s.membersMu.RUnlock()
	return append([]RemovedMessage(nil), s.cfg.Record.RemovedMessages...)
}

// leafRemoved reports whether a verified message leaf was removed. msg may
// still be sealed, and is opened only when a record names its sender and
// timestamp.
func (s *Session) leafRemoved(msg Message) bool {
	s.membersMu.RLock()
	list := s.cfg.Record.RemovedMessages
	s.membersMu.RUnlock()
	if len(list) == 0 {
		return false
	}
	return removedMessagesMatch(list, msg.SenderPK, msg.TS.UnixNano(), func() (string, bool) {
		return s.leafText(msg)
	})
}

// leafText is the plaintext body of a message leaf.
func (s *Session) leafText(msg Message) (string, bool) {
	if len(msg.Ciphertext) == 0 {
		return msg.Text, true
	}
	plain, err := decryptWithRing(s.decryptionKeys(), msg.Ciphertext, msg.Nonce)
	if err != nil {
		return "", false
	}
	return string(plain), true
}

// messageLeafPrefixes are the feed subtrees that can hold the message from
// sender at tsNano, under the day layout of messagePath and the older one.
func messageLeafPrefixes(sender cipher.PubKey, tsNano int64) []string {
	day := messagePath(sender, time.Unix(0, tsNano), 0)
	return []string{
		day[:strings.LastIndexByte(day, '/')],
		MessagePathPrefix + "/" + sender.Hex() + "/" + strconv.FormatInt(tsNano, 10),
	}
}

// messageLeafFind walks one tree for the leaves of the message from sender
// at tsNano and calls found with each leaf path and its plaintext.
func (s *Session) messageLeafFind(walker func(prefix string, f func(path string, value []byte) bool), sender cipher.PubKey, tsNano int64, found func(path, text string)) {
	type leaf struct {
		path string
		msg  Message
	}
	var leaves []leaf
	for _, prefix := range messageLeafPrefixes(sender, tsNano) {
		walker(prefix, func(path string, value []byte) bool {
			var msg Message
			if decodeErr := json.Unmarshal(value, &msg); decodeErr == nil && msg.SenderPK == sender && msg.TS.UnixNano() == tsNano {
				leaves = append(leaves, leaf{path: path, msg: msg})
			}
			return true
		})
	}
	// Opened after the walk, which holds the tree lock.
	for _, l := range leaves {
		if text, ok := s.leafText(l.msg); ok {
			found(l.path, text)
		}
	}
}

// MessageText returns the plaintext of the message from sender at tsNano
// from any feed this session holds.
func (s *Session) MessageText(sender cipher.PubKey, tsNano int64) (string, bool) {
	var (
		text string
		ok   bool
	)
	found := func(_ string, t string) {
		if !ok {
			text, ok = t, true
		}
	}
	if s.pub != nil {
		s.messageLeafFind(s.pub.Walk, sender, tsNano, found)
	}
	if !ok && s.sub != nil {
		s.messageLeafFind(s.sub.Walk, sender, tsNano, found)
	}
	if !ok {
		s.peerSubsMu.RLock()
		for _, ps := range s.peerSubs {
			s.messageLeafFind(ps.Walk, sender, tsNano, found)
			if ok {
				break
			}
		}
		s.peerSubsMu.RUnlock()
	}
	return text, ok
}

// removedLeavesPrune deletes the leaves of a removed message from this
// visor's own feed, so neither an aggregator, a backfill mirror nor the
// sender serves it again.
func (s *Session) removedLeavesPrune(rm RemovedMessage) {
	if s.pub == nil {
		return
	}
	var paths []string
	s.messageLeafFind(s.pub.Walk, rm.SenderPK, rm.TSNano, func(path, text string) {
		if MessageSHA256(text) == rm.SHA256 {
			paths = append(paths, path)
		}
	})
	for _, p := range paths {
		if err := s.pub.Delete(p); err != nil {
			s.log.WithError(err).WithField("path", p).Debug("group: removing a deleted message from our feed failed")
		}
	}
}

// messageRemoveRecordLocked adds the record of m to the session's list.
// Reports false when it was already there. Caller holds membersMu.
func (s *Session) messageRemoveRecordLocked(m ModerationMutation) (RemovedMessage, bool) {
	rm := RemovedMessage{
		SenderPK:  m.PeerPK,
		TSNano:    m.MessageTSNano,
		SHA256:    m.MessageSHA256,
		RemovedAt: m.IssuedAt.UTC(),
		RemovedBy: m.IssuerPK,
	}
	for _, have := range s.cfg.Record.RemovedMessages {
		if have.SenderPK == rm.SenderPK && have.TSNano == rm.TSNano && have.SHA256 == rm.SHA256 {
			return rm, false
		}
	}
	list := append(s.cfg.Record.RemovedMessages, rm)
	if over := len(list) - RemovedMessagesCap; over > 0 {
		list = append([]RemovedMessage(nil), list[over:]...)
	}
	s.cfg.Record.RemovedMessages = list
	return rm, true
}

// removedMessagesUnion returns a with every entry of b it lacks, capped.
func removedMessagesUnion(a, b []RemovedMessage) []RemovedMessage {
	out := append([]RemovedMessage(nil), a...)
	for _, rm := range b {
		have := false
		for _, x := range out {
			if x.SenderPK == rm.SenderPK && x.TSNano == rm.TSNano && x.SHA256 == rm.SHA256 {
				have = true
				break
			}
		}
		if !have {
			out = append(out, rm)
		}
	}
	if over := len(out) - RemovedMessagesCap; over > 0 {
		out = out[over:]
	}
	return out
}

// messageRemoveEnforce runs the side effects of a newly applied record.
// Called without membersMu.
func (s *Session) messageRemoveEnforce(rm RemovedMessage, st ModState) {
	s.removedLeavesPrune(rm)
	if s.onModChange != nil {
		s.onModChange(st)
	}
	if s.onMessageRemoved != nil {
		s.onMessageRemoved(rm)
	}
}

// PublishMessageRemove signs a remove record for the message from sender at
// tsNano with body hash sha, writes it to this session's feed and applies
// it here. Admin only.
func (s *Session) PublishMessageRemove(sender cipher.PubKey, tsNano int64, sha string) error {
	return s.publishMessageRemoveAt(sender, tsNano, sha, time.Now().UTC(), true)
}

func (s *Session) publishMessageRemoveAt(sender cipher.PubKey, tsNano int64, sha string, at time.Time, apply bool) error {
	if s == nil || s.pub == nil {
		return errors.New("group: PublishMessageRemove: no live publisher")
	}
	gid, err := uuid.Parse(s.cfg.Record.ID)
	if err != nil {
		return fmt.Errorf("group: PublishMessageRemove: group id %q: %w", s.cfg.Record.ID, err)
	}
	s.membersMu.RLock()
	admin := s.cfg.Record.AdministeredBy(s.cfg.MyPK)
	founderTarget := sender == s.cfg.Record.OwnerPK && s.cfg.MyPK != s.cfg.Record.OwnerPK
	s.membersMu.RUnlock()
	if !admin {
		return ErrMessageRemoveNotAdmin
	}
	if founderTarget {
		return ErrMessageRemoveFounder
	}
	m := ModerationMutation{
		GroupID:       gid,
		Op:            ModOpMessageRemove,
		PeerPK:        sender,
		IssuedAt:      at.UTC(),
		MessageTSNano: tsNano,
		MessageSHA256: sha,
	}
	if err := SignMod(&m, s.cfg.MySK); err != nil {
		return fmt.Errorf("group: PublishMessageRemove: sign: %w", err)
	}
	body, err := MarshalMod(m)
	if err != nil {
		return fmt.Errorf("group: PublishMessageRemove: marshal: %w", err)
	}
	if body, err = s.sealGossipBody(body); err != nil {
		return fmt.Errorf("group: PublishMessageRemove: seal: %w", err)
	}
	if err := s.pub.Put(removalPath(sender, tsNano), body); err != nil {
		return fmt.Errorf("group: PublishMessageRemove: put: %w", err)
	}
	if !apply {
		return nil
	}
	s.membersMu.Lock()
	rm, changed := s.messageRemoveRecordLocked(m)
	st := s.moderationLocked()
	s.membersMu.Unlock()
	if changed {
		s.messageRemoveEnforce(rm, st)
	}
	return nil
}

// removalsBroadcast re-puts the records this admin holds that its feed is
// missing, so a feed kept in memory, or a record learned from another admin
// while that admin was the only source, still reaches a late joiner.
func (s *Session) removalsBroadcast(list []RemovedMessage) {
	for _, rm := range list {
		if _, ok := s.pub.Get(removalPath(rm.SenderPK, rm.TSNano)); ok {
			continue
		}
		if err := s.publishMessageRemoveAt(rm.SenderPK, rm.TSNano, rm.SHA256, rm.RemovedAt, false); err != nil {
			s.log.WithError(err).WithField("sender", rm.SenderPK.String()).
				Debug("group: BroadcastModeration: message remove publish failed")
		}
	}
}

// SetMessageRemovedHandler installs a callback run after any group applies
// a message remove record, so the caller can drop copies it already holds.
func (m *Manager) SetMessageRemovedHandler(f func(groupID string, rm RemovedMessage)) {
	m.onMessageMu.Lock()
	m.onMessageRemoved = f
	m.onMessageMu.Unlock()
}

func (m *Manager) messageRemovedNotify(id string, rm RemovedMessage) {
	m.onMessageMu.RLock()
	f := m.onMessageRemoved
	m.onMessageMu.RUnlock()
	if f != nil {
		f(id, rm)
	}
}

// MessageRemoved reports whether an admin removed the message from sender
// at ts with body text in group id.
func (m *Manager) MessageRemoved(id string, sender cipher.PubKey, ts time.Time, text string) bool {
	m.mu.RLock()
	sess, live := m.sessions[id]
	m.mu.RUnlock()
	if live {
		sess.membersMu.RLock()
		defer sess.membersMu.RUnlock()
		return sess.cfg.Record.MessageRemoved(sender, ts, text)
	}
	r, ok, err := m.store.Get(id)
	return err == nil && ok && r.MessageRemoved(sender, ts, text)
}

// MessageText returns the plaintext of the message from sender at tsNano
// from the feeds group id holds.
func (m *Manager) MessageText(id string, sender cipher.PubKey, tsNano int64) (string, bool) {
	m.mu.RLock()
	sess, live := m.sessions[id]
	m.mu.RUnlock()
	if !live {
		return "", false
	}
	return sess.MessageText(sender, tsNano)
}

// RemoveMessage deletes the message from sender at tsNano with body text
// for everyone in group id. Admin only, and only the founder may remove a
// founder's message.
func (m *Manager) RemoveMessage(id string, sender cipher.PubKey, tsNano int64, text string) error {
	r, ok, err := m.store.Get(id)
	if err != nil {
		return fmt.Errorf("group: RemoveMessage: get: %w", err)
	}
	if !ok {
		return fmt.Errorf("group: RemoveMessage: no record for %s", id)
	}
	if !r.AdministeredBy(m.myPK) {
		return ErrMessageRemoveNotAdmin
	}
	if r.FoundedBy(sender) && !r.FoundedBy(m.myPK) {
		return ErrMessageRemoveFounder
	}
	m.mu.RLock()
	sess, live := m.sessions[id]
	m.mu.RUnlock()
	if !live {
		return fmt.Errorf("group: RemoveMessage: no live session for %s", id)
	}
	return sess.PublishMessageRemove(sender, tsNano, MessageSHA256(text))
}
