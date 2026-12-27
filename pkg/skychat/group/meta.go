// Package group pkg/skychat/group/meta.go c3-app-chat
//
// Group name and picture. They are not gossiped since nothing trusts them. The founder's
// record is authoritative, and members refresh it with RefreshMeta, so they may be stale.
package group

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/skychat/profile"
)

// metaMaxNameLen bounds a group name in bytes, matching maxCatalogNameLen, beyond which a
// name would only display truncated.
const metaMaxNameLen = maxCatalogNameLen

// Rename changes a group's name. The founder edits its record. Admins, and members with
// PermChangeInfo, use a signed ModOpGroupInfo record. The founder publishes one too.
func (m *Manager) Rename(id, name string) (Record, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Record{}, errors.New("group: rename: a group needs a name")
	}
	if len(name) > metaMaxNameLen {
		return Record{}, fmt.Errorf("group: rename: name too long (max %d bytes)", metaMaxNameLen)
	}
	r, ok, err := m.store.Get(id)
	if err != nil {
		return Record{}, fmt.Errorf("group: rename: get: %w", err)
	}
	if !ok {
		return Record{}, fmt.Errorf("group: rename: no record for %s", id)
	}
	if r.Status.Terminal() {
		return Record{}, errors.New("group: rename: this group is over")
	}
	founder := r.FoundedBy(m.myPK)
	if !founder && !r.MemberMay(m.myPK, PermChangeInfo) {
		return Record{}, errors.New("group: rename: members of this group can't change its info")
	}
	if r.Name == name {
		return r, nil
	}
	m.mu.RLock()
	sess, live := m.sessions[id]
	m.mu.RUnlock()
	if !live && !founder {
		return Record{}, fmt.Errorf("group: rename: no live session for %s", id)
	}
	at := time.Now().UTC()
	if live {
		if err := sess.PublishGroupInfo(name, at); err != nil {
			if !founder {
				return Record{}, fmt.Errorf("group: rename: %w", err)
			}
			m.log.WithError(err).WithField("id", id).Debug("group: rename: info record publish failed; members re-learn it from the founder")
		}
	}
	if err := m.store.update(id, func(rec *Record) { rec.Name, rec.NameSetAt = name, at }); err != nil {
		return Record{}, fmt.Errorf("group: rename: store: %w", err)
	}
	m.log.WithField("id", id).WithField("name", name).Info("group: renamed")
	r, _, err = m.store.Get(id)
	return r, err
}

// PublishGroupInfo signs a rename to name issued at at, writes it to this
// session's feed and applies it here.
func (s *Session) PublishGroupInfo(name string, at time.Time) error {
	if s == nil || s.pub == nil {
		return errors.New("group: PublishGroupInfo: no live publisher")
	}
	m := ModerationMutation{Op: ModOpGroupInfo, IssuedAt: at.UTC(), GroupName: name}
	if err := s.modRecordPut(&m, groupInfoPath); err != nil {
		return fmt.Errorf("group: PublishGroupInfo: %w", err)
	}
	s.membersMu.Lock()
	s.groupInfoApplyLocked(m)
	s.membersMu.Unlock()
	return nil
}

// groupInfoPath is the stable feed path of the rename record.
const groupInfoPath = ModerationPathPrefix + "/info"

// groupInfoApplyLocked applies a verified rename from an allowed issuer when it is newer
// than the name held. Caller holds membersMu.
func (s *Session) groupInfoApplyLocked(m ModerationMutation) bool {
	r := &s.cfg.Record
	if !s.memberMayLocked(m.IssuerPK, PermChangeInfo) && !r.FoundedBy(m.IssuerPK) {
		return false
	}
	if !m.IssuedAt.After(r.NameSetAt) {
		return false
	}
	r.Name, r.NameSetAt = m.GroupName, m.IssuedAt.UTC()
	return true
}

// SetInfoChangeHandler installs a callback run after a rename record is
// applied, so the manager can persist the name.
func (s *Session) SetInfoChangeHandler(f func(name string, at time.Time)) {
	s.onInfoChange = f
}

// persistName returns the info change callback installed on every session.
func (m *Manager) persistName(id string) func(string, time.Time) {
	return func(name string, at time.Time) {
		err := m.store.update(id, func(r *Record) {
			if at.After(r.NameSetAt) {
				r.Name, r.NameSetAt = name, at
			}
		})
		if err != nil {
			m.log.WithError(err).WithField("id", id).Debug("group: persistName: store update failed")
		}
	}
}

// SetAvatar sets the group picture, or clears it with empty bytes. Founder only. It always
// validates the image, since stored bytes go out on the wire.
func (m *Manager) SetAvatar(id string, avatar []byte) (Record, error) {
	var mime string
	if len(avatar) > 0 {
		var err error
		if mime, err = profile.ValidateAvatar(avatar); err != nil {
			return Record{}, fmt.Errorf("group: set avatar: %w", err)
		}
	}
	r, err := m.metaRecord(id, "set avatar")
	if err != nil {
		return Record{}, err
	}
	if bytes.Equal(r.Avatar, avatar) && r.AvatarMime == mime {
		return r, nil
	}
	r, err = m.store.change(id, func(r *Record) {
		r.Avatar, r.AvatarMime = append([]byte(nil), avatar...), mime
	})
	if err != nil {
		return Record{}, fmt.Errorf("group: set avatar: store: %w", err)
	}
	m.log.WithField("id", id).WithField("bytes", len(avatar)).Info("group: avatar changed")
	return r, nil
}

// metaRecord loads a group and applies the gates shared by both edits.
func (m *Manager) metaRecord(id, op string) (Record, error) {
	r, ok, err := m.store.Get(id)
	if err != nil {
		return Record{}, fmt.Errorf("group: %s: get: %w", op, err)
	}
	if !ok {
		return Record{}, fmt.Errorf("group: %s: no record for %s", op, id)
	}
	if r.OwnerPK != m.myPK {
		return Record{}, fmt.Errorf("group: %s: only the founding visor can change this — members take name and picture from it", op)
	}
	if r.Status.Terminal() {
		return Record{}, fmt.Errorf("group: %s: this group is over", op)
	}
	return r, nil
}

// RefreshMeta re-reads name and avatar from the founder and reports whether they changed. An
// unreachable founder is not an error, only local store problems are.
func (m *Manager) RefreshMeta(ctx context.Context, id string) (Record, bool, error) {
	r, ok, err := m.store.Get(id)
	if err != nil {
		return Record{}, false, fmt.Errorf("group: refresh meta: get: %w", err)
	}
	if !ok {
		return Record{}, false, fmt.Errorf("group: refresh meta: no record for %s", id)
	}
	if r.Status.Terminal() || r.OwnerPK == m.myPK || m.dmsgC == nil {
		return r, false, nil
	}
	// Straight to the wire, NOT ProbeGroup: its local shortcut would hand
	// back the very record being refreshed.
	resp, err := sendProbe(ctx, m.dmsgC, r.OwnerPK, id, m.myPK)
	if err != nil {
		m.log.WithError(err).WithField("id", id).Debug("group: refresh meta: founder unreachable")
		return r, false, nil
	}
	if resp.Status != JoinStatusInfo {
		// Banned, dropped, or an older founder build — none of these are
		// this path's business to act on.
		return r, false, nil
	}
	changed := false
	if name := truncate(strings.TrimSpace(resp.Name), metaMaxNameLen); name != "" && name != r.Name {
		r.Name = name
		changed = true
	}
	// The founder having no picture clears ours: the picture only ever
	// came from there, so absence is an answer, not missing data.
	avatar, mime := sanitizeAvatar(resp.Avatar)
	if !bytes.Equal(avatar, r.Avatar) || mime != r.AvatarMime {
		r.Avatar, r.AvatarMime = avatar, mime
		changed = true
	}
	if !changed {
		return r, false, nil
	}
	name := r.Name
	r, err = m.store.change(id, func(r *Record) {
		r.Name, r.Avatar, r.AvatarMime = name, avatar, mime
	})
	if err != nil {
		return Record{}, false, fmt.Errorf("group: refresh meta: store: %w", err)
	}
	m.log.WithField("id", id).WithField("name", r.Name).
		Info("group: display metadata refreshed from founder")
	return r, true, nil
}

// sanitizeAvatar returns a real image within the profile caps, or nothing. The MIME is the
// detected one, never the peer's declared type.
func sanitizeAvatar(b []byte) ([]byte, string) {
	if len(b) == 0 {
		return nil, ""
	}
	mime, err := profile.ValidateAvatar(b)
	if err != nil {
		return nil, ""
	}
	return append([]byte(nil), b...), mime
}
