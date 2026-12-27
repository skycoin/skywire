// Package group pkg/skychat/group/manager_admission.go c3-app-chat
//
// Admission and moderation half of Manager. Every command persists locally, then applies to
// the live session and publishes gossip, best-effort and in that order. All are idempotent.
package group

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// pendingJoinRetryInterval is how often a queued requester re-asks. It is slow because a
// human decides. A denial is terminal so that this poll never becomes pestering.
const pendingJoinRetryInterval = 30 * time.Second

// joinAttemptBudget is the time one join may take for n candidates. It grows with n so the
// last one still gets a full response window and a queued request is not reported as failed.
func joinAttemptBudget(n int) time.Duration {
	if n < 1 {
		n = 1
	}
	return joinResponseReadTimeout + 5*time.Second +
		time.Duration(n-1)*joinCandidateStagger
}

// SetJoinRequestNotifier installs a callback for a NEW request on the approval queue.
// It does not fire when an already queued requester asks again.
func (m *Manager) SetJoinRequestNotifier(f func(JoinRequest)) {
	m.onJoinRequestMu.Lock()
	m.onJoinRequestNotify = f
	m.onJoinRequestMu.Unlock()
}

// persistModeration returns the callback that writes each session's moderation state to the
// store. It is best-effort, like persistRoster.
func (m *Manager) persistModeration(id string) func(ModState) {
	return func(st ModState) {
		if err := m.store.SetModeration(id, st); err != nil {
			m.log.WithError(err).WithField("id", id).
				Debug("group: persistModeration: store put failed")
		}
	}
}

// persistKeys returns the key-change callback. A failed save is a warning, since a rotation
// is delivered once and after a restart this visor would hold only the retired key.
func (m *Manager) persistKeys(id string) func(KeyState) {
	return func(st KeyState) {
		if err := m.store.SetKeyState(id, st); err != nil {
			m.log.WithError(err).WithField("id", id).WithField("epoch", st.Epoch).
				Warn("group: persisting the rotated group key failed; a restart would leave this visor unable to read the group")
		}
	}
}

// RotateKey mints a new group key and seals a copy to every other member.
// Admin only and encrypted groups only. Eviction rotates through rotateAfterEviction.
func (m *Manager) RotateKey(id string) (Record, error) {
	r, ok, err := m.store.Get(id)
	if err != nil {
		return Record{}, fmt.Errorf("group: RotateKey: get: %w", err)
	}
	if !ok {
		return Record{}, fmt.Errorf("group: RotateKey: no record for %s", id)
	}
	if !r.AdministeredBy(m.myPK) {
		return Record{}, errors.New("group: RotateKey: only admins can rotate the group key")
	}
	if !r.Encrypted() {
		return Record{}, ErrKeyRotationNotEncrypted
	}
	m.mu.RLock()
	sess, live := m.sessions[id]
	m.mu.RUnlock()
	if !live {
		// Without a publisher the new key cannot be distributed, and only this visor would be
		// unable to read the group.
		return Record{}, fmt.Errorf("group: RotateKey: no live session for %s", id)
	}
	if _, err := sess.RotateKeyFor(m.keyRecipients(r)); err != nil {
		return Record{}, err
	}
	// The session's key-change handler has already persisted the new
	// state; re-read so the caller sees it.
	updated, _, err := m.store.Get(id)
	if err != nil {
		return Record{}, fmt.Errorf("group: RotateKey: re-read: %w", err)
	}
	return updated, nil
}

// rotateAfterEviction rotates the key so an evicted peer can no longer read. Call after the
// roster shrank. It is best-effort, never undoes the eviction, and skips plaintext groups.
func (m *Manager) rotateAfterEviction(id string, r Record, evicted cipher.PubKey, why string) {
	if !r.Encrypted() {
		return
	}
	m.mu.RLock()
	sess, live := m.sessions[id]
	m.mu.RUnlock()
	if !live {
		m.log.WithField("id", id).WithField("peer", evicted.Hex()).WithField("op", why).
			Warn("group: no live session to rotate the group key on; the evicted peer still holds the current key — re-run the command once the group is connected")
		return
	}
	epoch, err := sess.RotateKeyFor(m.keyRecipients(r))
	if err != nil {
		m.log.WithError(err).WithField("id", id).WithField("peer", evicted.Hex()).WithField("op", why).
			Warn("group: key rotation after eviction failed; the evicted peer still holds the current key")
		return
	}
	m.log.WithField("id", id).WithField("peer", evicted.Hex()).WithField("op", why).
		WithField("epoch", epoch).Info("group: rotated the group key after eviction")
}

// pendingJoinCount returns how many requests are awaiting a decision.
func (m *Manager) pendingJoinCount(id string) (int, error) {
	reqs, err := m.store.ListJoinRequests(id)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, q := range reqs {
		if q.Pending() {
			n++
		}
	}
	return n, nil
}

// maxPendingJoins is this visor's cap on undecided requests per group.
func (m *Manager) maxPendingJoins() int {
	if m.maxPending > 0 {
		return m.maxPending
	}
	return DefaultMaxPendingJoins
}

// keyRecipients is every member of r except this visor and banned PKs. It reads the stored
// record because the session's Members is stale and would skip later admissions.
func (m *Manager) keyRecipients(r Record) []cipher.PubKey {
	out := make([]cipher.PubKey, 0, len(r.Members))
	for _, pk := range r.Members {
		if pk == m.myPK || pk == (cipher.PubKey{}) || r.Bans(pk) {
			continue
		}
		out = append(out, pk)
	}
	return out
}

// admissionHandler returns the JoinRequestHandler for group id. It runs on the relay
// listener goroutine with the requester already authenticated by the transport.
func (m *Manager) admissionHandler(id string) JoinRequestHandler {
	return func(req JoinRequest) JoinResponseMsg {
		// These answers are Unavailable, not denied. A requester asks several admins, and one stale
		// name in an invite must not end a join that another admin would approve.
		r, ok, err := m.store.Get(id)
		if err != nil || !ok {
			return JoinResponseMsg{Status: JoinStatusUnavailable, Reason: "this visor does not hold that group"}
		}
		if r.Status.Terminal() {
			return JoinResponseMsg{Status: JoinStatusUnavailable, Reason: "this visor has left or deleted the group"}
		}
		if r.Bans(req.PK) {
			return JoinResponseMsg{Status: JoinStatusBanned, Reason: "banned from this group"}
		}
		// Invites name several admins, and any may have been demoted since. Member sessions also
		// answer join requests so they can act as soon as they are promoted.
		if !r.AdministeredBy(m.myPK) {
			return JoinResponseMsg{Status: JoinStatusUnavailable, Reason: "this visor holds no roster authority on the group"}
		}
		// An older build records an unknown kind as another one, which could open a private channel.
		// It is refused even if pre-seeded. Nothing is stored, so it can ask again after upgrading.
		if !req.KindUnderstood(r.Kind) {
			return JoinResponseMsg{Status: JoinStatusDenied, Reason: "this " + string(r.Kind) + " group needs a newer skywire build to join"}
		}
		// A member asks again to recover a lost response, so re-deliver the key. This comes before
		// the cost gates so that an honest member is never throttled out of recovering.
		if containsPK(r.Members, req.PK) {
			return m.admittedResponse(r)
		}

		// Cost gate. From here on the PK was never admitted, as in a Sybil flood, so it pays first.
		if bits := r.JoinPoWRequired(); bits > 0 {
			// Checked at the time the request was asked, which for one left on
			// the inbox is when this visor's host took it.
			asked := req.AskedAt
			if asked.IsZero() {
				asked = time.Now().UTC()
			}
			if ok, why := VerifyJoinPoW(id, req.PK, req.PoW, bits, asked); !ok {
				// A challenge, not a refusal. Nothing is stored, so an attacker that never solves it costs
				// one hash per attempt.
				return JoinResponseMsg{
					Status:  JoinStatusChallenge,
					PoWBits: bits,
					Reason:  why,
				}
			}
		}
		// Rate gate. It bounds what a flood consumes per unit time even when every identity paid.
		if ok, wait := m.joinBucket.allow(id, time.Now()); !ok {
			m.log.WithField("id", id).WithField("peer", req.PK.Hex()).
				WithField("retry_in", wait.Round(time.Second).String()).
				Info("group: admission: join rate limit reached; refusing without queueing")
			return JoinResponseMsg{
				Status:        JoinStatusThrottled,
				RetryAfterSec: int(wait.Round(time.Second).Seconds()),
				Reason:        "this group is accepting new members slowly right now; try again later",
			}
		}

		switch r.JoinPolicy() {
		case JoinOpen:
			updated, err := m.AddMember(id, req.PK)
			if err != nil {
				m.log.WithError(err).WithField("peer", req.PK.Hex()).
					Warn("group: admission: auto-admit failed")
				return JoinResponseMsg{Status: JoinStatusDenied, Reason: "could not add member: " + err.Error()}
			}
			decided := req
			decided.Status = JoinStatusAdmitted
			decided.DecidedAt = time.Now().UTC()
			decided.DecidedBy = m.myPK
			if err := m.store.PutJoinRequest(decided); err != nil {
				// Audit-only; the member is already added.
				m.log.WithError(err).Debug("group: admission: recording auto-admit failed")
			}
			return m.admittedResponse(updated)

		case JoinApproval:
			existing, found, err := m.store.GetJoinRequest(id, req.PK)
			if !found {
				// A long queue buries real requests. At the cap refuse instead of evicting, since dropping a
				// waiting PK for the newest one is what an attacker wants.
				if n, cErr := m.pendingJoinCount(id); cErr == nil && n >= m.maxPendingJoins() {
					m.log.WithField("id", id).WithField("pending", n).
						Info("group: admission: approval queue is full; refusing without queueing")
					return JoinResponseMsg{
						Status:        JoinStatusThrottled,
						RetryAfterSec: int(DefaultJoinRefill.Seconds()),
						Reason:        "this group's approval queue is full; try again later",
					}
				}
			}
			if err == nil && found {
				switch existing.Status {
				case JoinStatusDenied:
					// A denial is terminal for a passive re-ask, so polling cannot refill the queue. AskAgain
					// passed every cost gate, so it replaces the denied record with a pending one.
					if !req.AskAgain {
						return JoinResponseMsg{Status: JoinStatusDenied, Reason: "request was declined"}
					}
				case JoinStatusAdmitted:
					// Approved but not in the roster means kicked since. Trust the roster and queue it again.
				case JoinStatusPending, JoinStatusBanned:
				}
				if existing.Pending() {
					return JoinResponseMsg{Status: JoinStatusPending, Reason: "awaiting admin approval"}
				}
			}
			queued := req
			queued.Status = JoinStatusPending
			if err := m.store.PutJoinRequest(queued); err != nil {
				m.log.WithError(err).Warn("group: admission: queueing request failed")
				return JoinResponseMsg{Status: JoinStatusDenied, Reason: "could not queue request"}
			}
			m.notifyJoinRequest(queued)
			return JoinResponseMsg{Status: JoinStatusPending, Reason: "awaiting admin approval"}
		}
		return JoinResponseMsg{Status: JoinStatusDenied, Reason: "unknown admission policy"}
	}
}

// admittedResponse builds the success reply, with the AES key for an encrypted group. The
// relay stream is Noise encrypted and authenticated, so only the approved PK gets the key.
func (m *Manager) admittedResponse(r Record) JoinResponseMsg {
	resp := JoinResponseMsg{
		Status:  JoinStatusAdmitted,
		GroupID: r.ID,
		Name:    r.Name,
		// This overrides the link. A channel admits like a public group, so without it the joiner
		// would record KindPublic with an unlocked composer.
		GroupKind:            r.Kind,
		Members:              append([]cipher.PubKey(nil), r.Members...),
		Admins:               append([]cipher.PubKey(nil), r.Admins...),
		Muted:                append([]cipher.PubKey(nil), r.Muted...),
		ReadOnly:             r.ReadOnly,
		PeerBackfillDisabled: r.PeerBackfillDisabled,
	}
	if r.Encrypted() {
		resp.AESKey = append([]byte(nil), r.AESKey...)
		resp.KeyEpoch = r.KeyEpoch
	}
	return resp
}

func (m *Manager) notifyJoinRequest(req JoinRequest) {
	m.onJoinRequestMu.RLock()
	f := m.onJoinRequestNotify
	m.onJoinRequestMu.RUnlock()
	if f != nil {
		f(req)
	}
}

// PendingJoins returns a group's join requests, newest first, including decided ones.
// Filter on Pending for the actionable ones.
func (m *Manager) PendingJoins(id string) ([]JoinRequest, error) {
	return m.store.ListJoinRequests(id)
}

// ApproveJoin admits a queued requester and is idempotent. The requester learns on its next
// poll, or from its dmsg-async inbox if offline, with the group key sealed to it.
func (m *Manager) ApproveJoin(id string, pk cipher.PubKey) (Record, error) {
	r, ok, err := m.store.Get(id)
	if err != nil {
		return Record{}, fmt.Errorf("group: ApproveJoin: get: %w", err)
	}
	if !ok {
		return Record{}, fmt.Errorf("group: ApproveJoin: no record for %s", id)
	}
	if !r.AdministeredBy(m.myPK) {
		return Record{}, errors.New("group: ApproveJoin: only admins can approve join requests")
	}
	if r.Bans(pk) {
		return Record{}, errors.New("group: ApproveJoin: peer is banned; unban before approving")
	}
	updated, err := m.AddMember(id, pk)
	if err != nil {
		return Record{}, fmt.Errorf("group: ApproveJoin: add member: %w", err)
	}
	req, found, err := m.store.GetJoinRequest(id, pk)
	if err != nil || !found {
		// Approving a PK that never asked is a legitimate admin action
		// (an out-of-band invite); synthesize the audit entry.
		req = JoinRequest{GroupID: id, PK: pk, AskedAt: time.Now().UTC()}
	}
	req.Status = JoinStatusAdmitted
	req.DecidedAt = time.Now().UTC()
	req.DecidedBy = m.myPK
	if err := m.store.PutJoinRequest(req); err != nil {
		m.log.WithError(err).Debug("group: ApproveJoin: recording decision failed")
	}
	if found {
		resp := m.admittedResponse(updated)
		m.parkDecision(pk, resp)
	}
	return updated, nil
}

// DenyJoin declines a queued request. The requester is told on its next
// poll or from its inbox, and then stops asking.
func (m *Manager) DenyJoin(id string, pk cipher.PubKey) error {
	r, ok, err := m.store.Get(id)
	if err != nil {
		return fmt.Errorf("group: DenyJoin: get: %w", err)
	}
	if !ok {
		return fmt.Errorf("group: DenyJoin: no record for %s", id)
	}
	if !r.AdministeredBy(m.myPK) {
		return errors.New("group: DenyJoin: only admins can decline join requests")
	}
	req, found, err := m.store.GetJoinRequest(id, pk)
	if err != nil || !found {
		req = JoinRequest{GroupID: id, PK: pk, AskedAt: time.Now().UTC()}
	}
	req.Status = JoinStatusDenied
	req.DecidedAt = time.Now().UTC()
	req.DecidedBy = m.myPK
	if err := m.store.PutJoinRequest(req); err != nil {
		return err
	}
	if found {
		m.parkDecision(pk, JoinResponseMsg{Status: JoinStatusDenied, GroupID: id, Reason: "request was declined"})
	}
	return nil
}

// RemoveMember kicks a peer from the roster. A kick is not a ban, and an open group readmits
// the peer at once. Use BanMember to keep them out.
func (m *Manager) RemoveMember(id string, pk cipher.PubKey) (Record, error) {
	r, ok, err := m.store.Get(id)
	if err != nil {
		return Record{}, fmt.Errorf("group: RemoveMember: get: %w", err)
	}
	if !ok {
		return Record{}, fmt.Errorf("group: RemoveMember: no record for %s", id)
	}
	if !r.AdministeredBy(m.myPK) {
		return Record{}, errors.New("group: RemoveMember: only admins can edit roster")
	}
	if r.FoundedBy(pk) {
		return Record{}, errors.New("group: RemoveMember: cannot remove the founder")
	}
	if !containsPK(r.Members, pk) {
		return r, nil // already gone — idempotent
	}
	r, err = m.store.change(id, func(r *Record) {
		r.Members = removePK(r.Members, pk)
		// A removed peer keeping admin authority could re-add itself on the
		// next gossip round, so the eviction has to take the authority too.
		r.Admins = removePK(r.Admins, pk)
		r.EnsureFounderInAdmins()
	})
	if err != nil {
		return Record{}, fmt.Errorf("group: RemoveMember: store: %w", err)
	}
	m.applyRosterToSession(id, r, pk)
	// A kick still ends read access, so rotate or the old key keeps working. Admission hands
	// them the new key if they come back.
	m.rotateAfterEviction(id, r, pk, "kick")
	return r, nil
}

// applyRosterToSession pushes a roster change onto the live session and
// emits the gossip. evicted may be the zero PK when nothing was removed.
func (m *Manager) applyRosterToSession(id string, r Record, evicted cipher.PubKey) {
	m.mu.RLock()
	sess, live := m.sessions[id]
	m.mu.RUnlock()
	if !live {
		return
	}
	dropped, err := sess.SetAllowlist(r.Members)
	if err != nil {
		m.log.WithError(err).WithField("id", id).Debug("group: SetAllowlist after roster change failed")
	}
	for _, pk := range dropped {
		m.peerReconnectClear(id, pk)
	}
	if _, err := sess.SetAdminRoster(r.Admins); err != nil {
		m.log.WithError(err).WithField("id", id).Debug("group: SetAdminRoster after roster change failed")
	}
	if evicted != (cipher.PubKey{}) {
		m.peerReconnectClear(id, evicted)
		if _, err := sess.PublishRosterMutation(RosterOpRemove, evicted, 0); err != nil {
			m.log.WithError(err).WithField("id", id).WithField("peer", evicted.String()).
				Debug("group: roster-remove gossip emit failed; local state still consistent")
		}
	}
}

// BanMember removes a peer from the roster and its allowlist seat, and records the ban so
// the join gate refuses them.
func (m *Manager) BanMember(id string, pk cipher.PubKey) (Record, error) {
	return m.moderate(id, pk, ModOpBan, "BanMember", func(r *Record) bool {
		changed := false
		if !containsPK(r.Banned, pk) {
			r.Banned = append(r.Banned, pk)
			changed = true
		}
		if containsPK(r.Members, pk) {
			r.Members = removePK(r.Members, pk)
			changed = true
		}
		if containsPK(r.Admins, pk) {
			r.Admins = removePK(r.Admins, pk)
			changed = true
		}
		r.EnsureFounderInAdmins()
		return changed
	})
}

// UnbanMember lifts a ban. It does not re-admit, so the peer must ask to join again.
func (m *Manager) UnbanMember(id string, pk cipher.PubKey) (Record, error) {
	return m.moderate(id, pk, ModOpUnban, "UnbanMember", func(r *Record) bool {
		if !containsPK(r.Banned, pk) {
			return false
		}
		r.Banned = removePK(r.Banned, pk)
		return true
	})
}

// MuteMember restricts a peer from posting while leaving their read
// access intact. Forward-only: their existing messages stay visible.
func (m *Manager) MuteMember(id string, pk cipher.PubKey) (Record, error) {
	return m.moderate(id, pk, ModOpMute, "MuteMember", func(r *Record) bool {
		if containsPK(r.Muted, pk) {
			return false
		}
		r.Muted = append(r.Muted, pk)
		if r.MutedSince == nil {
			r.MutedSince = make(map[string]time.Time, 1)
		}
		r.MutedSince[pk.Hex()] = time.Now().UTC()
		return true
	})
}

// UnmuteMember lifts an individual posting restriction.
func (m *Manager) UnmuteMember(id string, pk cipher.PubKey) (Record, error) {
	return m.moderate(id, pk, ModOpUnmute, "UnmuteMember", func(r *Record) bool {
		if !containsPK(r.Muted, pk) {
			return false
		}
		r.Muted = removePK(r.Muted, pk)
		delete(r.MutedSince, pk.Hex())
		return true
	})
}

// SetReadOnly suspends (or resumes) posting for every non-admin — the
// reversible "quiet the room" control.
func (m *Manager) SetReadOnly(id string, readOnly bool) (Record, error) {
	op := ModOpReadWrite
	if readOnly {
		op = ModOpReadOnly
	}
	return m.moderate(id, cipher.PubKey{}, op, "SetReadOnly", func(r *Record) bool {
		if r.ReadOnly == readOnly {
			return false
		}
		r.ReadOnly = readOnly
		if readOnly {
			r.ReadOnlySince = time.Now().UTC()
		} else {
			r.ReadOnlySince = time.Time{}
		}
		return true
	})
}

// SetJoinPoW sets the leading zero bits of work asked of join requests, 0 for none. Admin
// only and local. Older invite links just get one extra challenge round trip.
func (m *Manager) SetJoinPoW(id string, bits uint8) (Record, error) {
	r, ok, err := m.store.Get(id)
	if err != nil {
		return Record{}, fmt.Errorf("group: SetJoinPoW: get: %w", err)
	}
	if !ok {
		return Record{}, fmt.Errorf("group: SetJoinPoW: no record for %s", id)
	}
	if !r.AdministeredBy(m.myPK) {
		return Record{}, errors.New("group: SetJoinPoW: only admins can set the join cost")
	}
	if bits > MaxJoinPoWBits {
		return Record{}, fmt.Errorf("group: SetJoinPoW: %d bits exceeds the %d-bit cap; a higher price would burn a joiner's CPU for minutes", bits, MaxJoinPoWBits)
	}
	r, err = m.store.change(id, func(r *Record) {
		r.JoinPoWBits = bits
		r.JoinPoWConfigured = true
	})
	if err != nil {
		return Record{}, fmt.Errorf("group: SetJoinPoW: store: %w", err)
	}
	m.log.WithField("id", id).WithField("bits", bits).Info("group: join proof-of-work difficulty set")
	return r, nil
}

// SetPeerBackfill sets whether any member, not only admins, may serve history, which keeps a
// group readable with admins offline. Admin only, gossiped, and refused on a channel.
func (m *Manager) SetPeerBackfill(id string, enabled bool) (Record, error) {
	if r, ok, err := m.store.Get(id); err == nil && ok && r.Channel() {
		return Record{}, errors.New("group: SetPeerBackfill: a channel always serves history from its admins; this setting does not apply")
	}
	op := ModOpPeerBackfillOff
	if enabled {
		op = ModOpPeerBackfillOn
	}
	r, err := m.moderate(id, cipher.PubKey{}, op, "SetPeerBackfill", func(r *Record) bool {
		if r.PeerBackfillEnabled() == enabled {
			return false
		}
		r.PeerBackfillDisabled = !enabled
		return true
	})
	if err != nil {
		return Record{}, err
	}
	// moderate() pushed the new ModState onto the session, which is what
	// the subscription rule reads; ask it to re-apply that rule now.
	m.mu.RLock()
	sess, live := m.sessions[id]
	m.mu.RUnlock()
	if live {
		// Async because each new peer subscription dials and would hold the admin's RPC call open.
		admins := append([]cipher.PubKey(nil), r.Admins...)
		go func() {
			if _, sErr := sess.SetAdminRoster(admins); sErr != nil {
				m.log.WithError(sErr).WithField("id", id).
					Debug("group: SetPeerBackfill: peer-sub re-evaluation failed; takes effect on next roster change or restart")
			}
		}()
	}
	return r, nil
}

// moderate authorizes, mutates, persists, applies and gossips a moderation command. If
// mutate reports no change it stops before the store write, so the feed does not churn.
func (m *Manager) moderate(id string, pk cipher.PubKey, op ModOp, what string, mutate func(*Record) bool) (Record, error) {
	r, ok, err := m.store.Get(id)
	if err != nil {
		return Record{}, fmt.Errorf("group: %s: get: %w", what, err)
	}
	if !ok {
		return Record{}, fmt.Errorf("group: %s: no record for %s", what, id)
	}
	if !r.AdministeredBy(m.myPK) {
		return Record{}, fmt.Errorf("group: %s: only admins can moderate", what)
	}
	// Founder immunity, as in applyModLeaf. A promoted admin must not be able to silence the
	// founder and take over the group.
	if (op == ModOpBan || op == ModOpMute) && r.FoundedBy(pk) {
		return Record{}, fmt.Errorf("group: %s: %w", what, ErrGossipBanFounder)
	}
	if !op.isGroupScoped() && pk == (cipher.PubKey{}) {
		return Record{}, fmt.Errorf("group: %s: peer pk required", what)
	}
	var changed bool
	r, err = m.store.change(id, func(r *Record) { changed = mutate(r) })
	if err != nil {
		return Record{}, fmt.Errorf("group: %s: store: %w", what, err)
	}
	if !changed {
		return r, nil // idempotent no-op
	}

	m.mu.RLock()
	sess, live := m.sessions[id]
	m.mu.RUnlock()
	if !live {
		return r, nil
	}
	sess.SetModeration(modStateOf(r))
	// A ban shrank the roster, so the allowlist has to follow or the
	// banned PK keeps the CXO seat that the ban is meant to revoke.
	if op == ModOpBan {
		m.applyRosterToSession(id, r, pk)
	}
	if _, err := sess.PublishModMutation(op, pk, 0); err != nil {
		m.log.WithError(err).WithField("id", id).WithField("op", int(op)).
			Debug("group: moderation gossip emit failed; local state still consistent")
	}
	// A banned PK still holds the group key, so rotate to cut it off. This is last, so the new
	// key goes only to the remaining members.
	if op == ModOpBan {
		m.rotateAfterEviction(id, r, pk, "ban")
	}
	return r, nil
}

// RequestJoinAgain is RequestJoin for a declined requester, replacing the denial with a
// pending request. It pays the same PoW and rate gates, and older admins just deny again.
func (m *Manager) RequestJoinAgain(inv Invite, note string) (Record, error) {
	return m.requestJoin(inv, note, true)
}

// RequestJoin asks a group for admission. An admitted member gets an open session, a
// pending one only a record, because a subscribe would be refused.
func (m *Manager) RequestJoin(inv Invite, note string) (Record, error) {
	return m.requestJoin(inv, note, false)
}

func (m *Manager) requestJoin(inv Invite, note string, askAgain bool) (Record, error) {
	if inv.OwnerPK == m.myPK {
		return Record{}, errors.New("group: RequestJoin: refusing to join own group")
	}
	m.stopLeaving(inv.ID)
	var held *Record
	if existing, ok, err := m.store.Get(inv.ID); err == nil && ok && existing.Status == StatusActive {
		return existing, nil // already in — idempotent
	} else if err == nil && ok && existing.Status == StatusRevoked {
		// The store keeps revoked records revoked, so a rejoin drops the tombstone.
		if err := m.store.Delete(inv.ID); err != nil {
			return Record{}, fmt.Errorf("group: RequestJoin: clear revoked record: %w", err)
		}
	} else if err == nil && ok && !existing.Status.Terminal() {
		held = &existing
	}
	targets := inv.AdmissionTargets(m.myPK)
	if len(targets) == 0 {
		return Record{}, errors.New("group: RequestJoin: invite names nobody who can admit us")
	}

	ctx, cancel := context.WithTimeout(context.Background(), joinAttemptBudget(len(targets)))
	defer cancel()
	resp, err := SendJoinRequestAny(ctx, m.dmsgC, inv.ID, targets, inv.Port, m.myPK, note, inv.PoWBits, askAgain)
	if err != nil {
		if errors.Is(err, ErrJoinNoResponse) {
			m.log.WithField("id", inv.ID).
				Info("group: join: no admission response; falling back to legacy direct-subscribe join")
			return m.legacyJoin(inv, held)
		}
		if !joinUnreachable(err) {
			return Record{}, err
		}
		// No admin is online. Leave the request on their inboxes and
		// wait for the decision, as for a group that queues requests.
		req := NewJoinRequest(inv.ID, m.myPK, note, inv.PoWBits)
		req.AskAgain = askAgain
		if m.parkJoinRequest(targets, req) == 0 {
			return Record{}, err
		}
		r := m.recordFromInvite(inv, JoinResponseMsg{})
		r.keysKeep(held)
		r.Status = StatusAwaitingApproval
		if err := m.store.Put(r); err != nil {
			return Record{}, fmt.Errorf("group: RequestJoin: store: %w", err)
		}
		m.log.WithField("id", inv.ID).Info("group: join: no admin is online; request left on their inboxes")
		return r, nil
	}

	switch resp.Status {
	case JoinStatusDenied, JoinStatusBanned:
		return Record{}, errForStatus(resp.Status, resp.Reason)

	case JoinStatusUnavailable:
		// Only reached with a single candidate that has no authority over the group. It is
		// retryable, not a refusal.
		return Record{}, fmt.Errorf("%w: %s", ErrJoinNoAdmin, resp.Reason)

	case JoinStatusPending:
		r := m.recordFromInvite(inv, resp)
		r.keysKeep(held)
		r.Status = StatusAwaitingApproval
		if err := m.store.Put(r); err != nil {
			return Record{}, fmt.Errorf("group: RequestJoin: store: %w", err)
		}
		return r, nil

	case JoinStatusAdmitted:
		r := m.recordFromInvite(inv, resp)
		r.keysKeep(held)
		r.Status = StatusPending
		if r.Encrypted() && len(r.AESKey) != 32 {
			return Record{}, fmt.Errorf("group: RequestJoin: admitted to an encrypted group without a key")
		}
		if err := m.store.Put(r); err != nil {
			return Record{}, fmt.Errorf("group: RequestJoin: store: %w", err)
		}
		return m.openAdmitted(r, held != nil)
	}
	return Record{}, fmt.Errorf("group: RequestJoin: unexpected status %q", resp.Status)
}

// recordFromInvite builds the member-side Record, preferring the
// response's authoritative values over the invite's possibly-stale ones.
func (m *Manager) recordFromInvite(inv Invite, resp JoinResponseMsg) Record {
	name := inv.Name
	if resp.Name != "" {
		name = resp.Name
	}
	members := resp.Members
	if len(members) == 0 {
		members = []cipher.PubKey{inv.OwnerPK, m.myPK}
	} else if !containsPK(members, m.myPK) {
		members = append(append([]cipher.PubKey(nil), members...), m.myPK)
	}
	// The key comes from the response for groups using key-on-approval,
	// and from the link for legacy invites that still carry one.
	key := resp.AESKey
	if len(key) == 0 {
		key = inv.AESKey
	}
	r := Record{
		ID:      inv.ID,
		Name:    name,
		OwnerPK: inv.OwnerPK,
		Admins:  resp.Admins,
		// Keep every admin the link named so a queued request re-asks all of them.
		// They stay out of Admins, see Record.AdmissionPKs.
		AdmissionPKs:         append([]cipher.PubKey(nil), inv.Admins...),
		Port:                 inv.Port,
		Mode:                 inv.Mode,
		Kind:                 joinedKind(inv, resp),
		AESKey:               key,
		KeyEpoch:             resp.KeyEpoch,
		Members:              members,
		Muted:                resp.Muted,
		ReadOnly:             resp.ReadOnly,
		PeerBackfillDisabled: resp.PeerBackfillDisabled,
		Role:                 RoleMember,
		CreatedAt:            time.Now().UTC(),
		JoinedAt:             time.Now().UTC(),
	}
	r.EnsureFounderInAdmins()
	return r
}

// joinedKind takes Kind from the response, then the invite, then Mode. Either must agree
// with the Mode via modeForKind, because the invite is attacker-supplied text.
func joinedKind(inv Invite, resp JoinResponseMsg) Kind {
	for _, k := range []Kind{resp.GroupKind, inv.Kind} {
		if k.IsValid() && modeForKind(k) == inv.Mode {
			return k
		}
	}
	return kindForMode(inv.Mode)
}

// openAdmitted opens the session of an admitted member. A slow connect is not
// fatal, and held keeps the record of a group known before when the open fails.
func (m *Manager) openAdmitted(r Record, held bool) (Record, error) {
	sess, err := m.openLocked(r)
	if err != nil {
		if !held {
			_ = m.store.Delete(r.ID) //nolint:errcheck
		}
		return Record{}, err
	}
	joinCtx, cancel := context.WithTimeout(context.Background(), reconnectAttemptTimeout)
	defer cancel()
	if err := sess.Connect(joinCtx); err != nil {
		if isSubscribeRejected(err) {
			// The publisher's allowlist has not caught up with the roster. Keep the membership and let
			// the watchdog retry, or an accepted member would be stranded.
			m.log.WithError(err).WithField("id", r.ID).
				Info("group: join: admitted but subscribe not yet authorized; watchdog will retry")
		} else {
			m.log.WithError(err).WithField("id", r.ID).
				Info("group: join: initial connect not ready; joined optimistically")
		}
	}
	_ = m.store.SetStatus(r.ID, StatusActive) //nolint:errcheck
	r.Status = StatusActive
	return r, nil
}

// legacyJoin serves owners on builds without admission control. It persists the invite and
// subscribes, which works only if an admin already ran AddMember for this PK.
func (m *Manager) legacyJoin(inv Invite, held *Record) (Record, error) {
	if inv.Mode == ModePrivate && len(inv.AESKey) != 32 {
		return Record{}, errors.New("group: join: private group invite carries no key and the group did not answer the join request")
	}
	r := Record{
		ID:        inv.ID,
		Name:      inv.Name,
		OwnerPK:   inv.OwnerPK,
		Port:      inv.Port,
		Mode:      inv.Mode,
		Kind:      joinedKind(inv, JoinResponseMsg{}),
		AESKey:    inv.AESKey,
		Members:   []cipher.PubKey{inv.OwnerPK, m.myPK},
		Role:      RoleMember,
		Status:    StatusPending,
		CreatedAt: time.Now().UTC(),
		JoinedAt:  time.Now().UTC(),
	}
	r.keysKeep(held)
	if err := m.store.Put(r); err != nil {
		return Record{}, fmt.Errorf("group: Join: store: %w", err)
	}
	sess, err := m.openLocked(r)
	if err != nil {
		if held == nil {
			_ = m.store.Delete(r.ID) //nolint:errcheck
		}
		return Record{}, err
	}
	joinCtx, cancel := context.WithTimeout(context.Background(), reconnectAttemptTimeout)
	defer cancel()
	if err := sess.Connect(joinCtx); err != nil {
		if isSubscribeRejected(err) {
			_ = sess.Close()         //nolint:errcheck
			_ = m.store.Delete(r.ID) //nolint:errcheck
			return Record{}, fmt.Errorf("group: Join: connect: %w", err)
		}
		m.log.WithError(err).WithField("id", r.ID).
			Info("group: Join: initial connect not ready; joined optimistically — reconnect watchdog will attach the feed")
	}
	_ = m.store.SetStatus(r.ID, StatusActive) //nolint:errcheck
	r.Status = StatusActive
	return r, nil
}

// retryPendingJoins re-asks every group that queued us, driven by the reconnect loop.
// An admit opens the session, and a refusal is terminal and stops the retries.
func (m *Manager) retryPendingJoins(ctx context.Context) {
	records, err := m.store.List()
	if err != nil {
		return
	}
	for _, r := range records {
		if r.Status != StatusAwaitingApproval {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if !m.pendingJoinShouldAttempt(r.ID) {
			continue
		}
		targets := r.AdmissionTargets(m.myPK)
		if len(targets) == 0 {
			continue
		}
		resp, err := SendJoinRequestAny(ctx, m.dmsgC, r.ID, targets, r.Port, m.myPK, "", r.JoinPoWBits, false)
		if err != nil {
			if terminal := errIsTerminalJoin(err); terminal {
				_ = m.store.SetStatus(r.ID, StatusDenied) //nolint:errcheck
			}
			// Not terminal, since this can change. It is logged because otherwise the record waits
			// forever when no admin is left, and the operator should then Leave the group.
			if errors.Is(err, ErrJoinNoAdmin) {
				m.log.WithField("id", r.ID).WithField("asked", len(targets)).
					Info("group: join: no reachable admin can rule on our request; still waiting")
			}
			continue
		}
		m.applyJoinResponse(r, resp)
	}
}

// applyJoinResponse applies an admission answer to the stored record, for both the retry
// loop and the deliberate ask-again.
func (m *Manager) applyJoinResponse(r Record, resp JoinResponseMsg) {
	m.joinMu.Lock()
	defer m.joinMu.Unlock()
	// The same decision can arrive by poll and from the inbox. Only the
	// first one applies.
	if cur, ok, err := m.store.Get(r.ID); err != nil || !ok || cur.Status != r.Status {
		return
	}
	switch resp.Status {
	case JoinStatusAdmitted:
		admitted := r
		if len(resp.Members) > 0 {
			admitted.Members = resp.Members
		}
		if len(resp.Admins) > 0 {
			admitted.Admins = resp.Admins
		}
		if len(resp.AESKey) > 0 {
			admitted.AESKey = resp.AESKey
			admitted.KeyEpoch = resp.KeyEpoch
		}
		admitted.Muted = resp.Muted
		admitted.ReadOnly = resp.ReadOnly
		admitted.PeerBackfillDisabled = resp.PeerBackfillDisabled
		admitted.EnsureFounderInAdmins()
		admitted.Status = StatusPending
		if admitted.Encrypted() && len(admitted.AESKey) != 32 {
			m.log.WithField("id", r.ID).
				Warn("group: join: admitted to an encrypted group without a key; staying pending")
			return
		}
		if err := m.store.Put(admitted); err != nil {
			return
		}
		if _, err := m.openAdmitted(admitted, true); err != nil {
			m.log.WithError(err).WithField("id", r.ID).
				Warn("group: join: approved but session open failed")
		} else {
			m.log.WithField("id", r.ID).Info("group: join: approved by admin; group is now active")
		}
	case JoinStatusDenied:
		_ = m.store.SetStatus(r.ID, StatusDenied) //nolint:errcheck
		m.log.WithField("id", r.ID).Info("group: join: request declined by admin")
	case JoinStatusBanned:
		_ = m.store.SetStatus(r.ID, StatusBanned) //nolint:errcheck
		m.log.WithField("id", r.ID).Info("group: join: banned from group")
	case JoinStatusPending:
		// Still waiting. After a deliberate ask-again this turns the denied record back to awaiting.
		_ = m.store.SetStatus(r.ID, StatusAwaitingApproval) //nolint:errcheck
	}
}

// AskAgain re-submits a DENIED join request from the stored record, so only the id is
// needed. It passes the same gates as a first request, see JoinRequestMsg.AskAgain.
func (m *Manager) AskAgain(id, note string) (Record, error) {
	r, found, err := m.store.Get(id)
	if err != nil {
		return Record{}, err
	}
	if !found {
		return Record{}, errors.New("group: ask-again: unknown group id")
	}
	if r.Status != StatusDenied {
		return Record{}, fmt.Errorf("group: ask-again: request is %s, not denied", r.Status)
	}
	targets := r.AdmissionTargets(m.myPK)
	if len(targets) == 0 {
		return Record{}, ErrJoinNoAdmin
	}
	ctx, cancel := context.WithTimeout(context.Background(), joinAttemptBudget(len(targets)))
	defer cancel()
	resp, err := SendJoinRequestAny(ctx, m.dmsgC, r.ID, targets, r.Port, m.myPK, note, r.JoinPoWBits, true)
	if err != nil {
		return Record{}, err
	}
	m.applyJoinResponse(r, resp)
	if resp.Status == JoinStatusDenied || resp.Status == JoinStatusBanned {
		return Record{}, errForStatus(resp.Status, resp.Reason)
	}
	out, _, gerr := m.store.Get(id)
	if gerr != nil {
		return r, nil
	}
	return out, nil
}

// pendingJoinShouldAttempt limits re-asks to pendingJoinRetryInterval however fast the
// reconnect loop ticks, so admins' queues are not hammered.
func (m *Manager) pendingJoinShouldAttempt(id string) bool {
	m.reconnectMu.Lock()
	defer m.reconnectMu.Unlock()
	if m.pendingJoinLast == nil {
		m.pendingJoinLast = make(map[string]time.Time)
	}
	now := time.Now()
	if last, ok := m.pendingJoinLast[id]; ok && now.Sub(last) < pendingJoinRetryInterval {
		return false
	}
	m.pendingJoinLast[id] = now
	return true
}
