// Package visor pkg/visor/group.go c3-vis-core
// Visor wrapper around the skychat group package, holding a Manager and an inbox ring.
// RPC clients use the Group* methods and poll like PairPoll.
package visor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	skychataddr "github.com/skycoin/skywire/pkg/skychat/address"
	skychatgroup "github.com/skycoin/skywire/pkg/skychat/group"
	skychatprofile "github.com/skycoin/skywire/pkg/skychat/profile"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// ErrGroupingDisabled is returned when the manager is not initialized, because dmsg was
// unavailable or the bolt store failed to open.
var ErrGroupingDisabled = errors.New("grouping: manager not initialized")

// ErrGroupHistoryDisabled is returned by the group history methods when
// Skychat.GroupHistoryDB is "off".
var ErrGroupHistoryDisabled = errors.New("grouping: history persistence not enabled")

// ErrGroupNotFound is returned for an ID the local store does not know, so the CLI can
// tell it apart from a transport failure.
var ErrGroupNotFound = errors.New("grouping: group not found")

// GroupCreate creates an owner-side group and returns its info and invite link.
func (v *Visor) GroupCreate(args visorapi.GroupCreateArgs) (visorapi.GroupInfo, string, error) {
	mgr := v.groupManager()
	if mgr == nil {
		return visorapi.GroupInfo{}, "", ErrGroupingDisabled
	}
	r, err := mgr.Create(args.Name, args.ResolvedKind(), args.InitialMembers,
		skychatgroup.WithPeerBackfill(!args.DisablePeerBackfill),
		skychatgroup.WithListed(args.Listed))
	if err != nil {
		return visorapi.GroupInfo{}, "", err
	}
	link, err := mgr.BuildInvite(r.ID)
	if err != nil {
		return visorapi.GroupInfo{}, "", err
	}
	return v.toInfoFor(r, mgr), link, nil
}

// GroupJoin joins by invite link or skychat:// address and opens the subscriber. Both go
// through Manager.RequestJoin, so admission policy and limits are the same.
func (v *Visor) GroupJoin(args visorapi.GroupJoinArgs) (visorapi.GroupInfo, error) {
	mgr := v.groupManager()
	if mgr == nil {
		return visorapi.GroupInfo{}, ErrGroupingDisabled
	}
	// An invite link is preferred when both are given: it needs no
	// network to interpret and carries strictly more than an address.
	raw := strings.TrimSpace(args.Invite)
	if raw == "" {
		raw = strings.TrimSpace(args.Address)
	}
	if raw == "" {
		return visorapi.GroupInfo{}, errors.New("grouping: join: invite or address required")
	}
	if skychataddr.LooksLikeInvite(raw) {
		inv, err := skychatgroup.DecodeInvite(raw)
		if err != nil {
			return visorapi.GroupInfo{}, err
		}
		r, err := mgr.Join(inv)
		if err != nil {
			return visorapi.GroupInfo{}, err
		}
		return v.toInfoFor(r, mgr), nil
	}
	addr, err := skychataddr.Parse(raw)
	if err != nil {
		return visorapi.GroupInfo{}, err
	}
	if !addr.TargetsGroup() {
		return visorapi.GroupInfo{}, errors.New("grouping: join: that address names a person, not a group — open a direct message instead")
	}
	ctx, cancel := context.WithTimeout(context.Background(), groupJoinByAddressBudget)
	defer cancel()
	r, err := mgr.JoinByAddress(ctx, addr.PK, addr.GroupID)
	if err != nil {
		return visorapi.GroupInfo{}, err
	}
	return v.toInfoFor(r, mgr), nil
}

// groupJoinByAddressBudget caps a join by address. It is generous because a false timeout
// on a deliberate user action is worse than a slow success.
const groupJoinByAddressBudget = 45 * time.Second

// GroupResolve says whether a skychat address is a person or a group. A bare PK is
// answered locally, and an unknown group address is asked of its host.
func (v *Visor) GroupResolve(args visorapi.GroupResolveArgs) (visorapi.GroupResolveResult, error) {
	raw := strings.TrimSpace(args.Address)
	if raw == "" {
		return visorapi.GroupResolveResult{}, errors.New("grouping: resolve: address required")
	}

	// An invite link is answered from the link itself, so it works while the host is offline.
	if skychataddr.LooksLikeInvite(raw) {
		inv, err := skychatgroup.DecodeInvite(raw)
		if err != nil {
			return visorapi.GroupResolveResult{}, err
		}
		res := visorapi.GroupResolveResult{
			Target:  string(skychataddr.KindGroup),
			PK:      inv.OwnerPK,
			Address: skychataddr.Group(inv.OwnerPK, inv.ID).String(),
			Invite:  raw,
			Group: &visorapi.GroupDescriptor{
				ID: inv.ID, HostPK: inv.OwnerPK, Name: inv.Name,
				Kind: inv.InviteKind(), Mode: inv.Mode,
				Policy:  inv.InviteKind().Policy(),
				Port:    inv.Port,
				PoWBits: inv.PoWBits,
			},
		}
		v.fillGroupMembership(&res, inv.ID)
		return res, nil
	}

	addr, err := skychataddr.Parse(raw)
	if err != nil {
		return visorapi.GroupResolveResult{}, err
	}
	if !addr.TargetsGroup() {
		return visorapi.GroupResolveResult{
			Target:  string(skychataddr.KindDM),
			PK:      addr.PK,
			Address: addr.String(),
		}, nil
	}

	mgr := v.groupManager()
	if mgr == nil {
		return visorapi.GroupResolveResult{}, ErrGroupingDisabled
	}
	ctx, cancel := context.WithTimeout(context.Background(), groupResolveBudget)
	defer cancel()
	d, err := mgr.ProbeGroup(ctx, addr.PK, addr.GroupID)
	if err != nil {
		return visorapi.GroupResolveResult{}, err
	}
	res := visorapi.GroupResolveResult{
		Target:  string(skychataddr.KindGroup),
		PK:      addr.PK,
		Address: addr.String(),
		Group: &visorapi.GroupDescriptor{
			ID: d.ID, HostPK: d.HostPK, Name: d.Name,
			Kind: d.Kind, Mode: d.Mode, Policy: d.Policy,
			Port: d.Port, PoWBits: d.PoWBits, ReadOnly: d.ReadOnly,
			PriceHint: d.PriceHint, Banned: d.Banned,
		},
	}
	v.fillGroupMembership(&res, d.ID)
	return res, nil
}

// groupResolveBudget caps one describe. Sits directly under a user
// watching a dialog, so it is deliberately tighter than the join budget.
const groupResolveBudget = 15 * time.Second

// fillGroupMembership adds what this visor knows about the group, so the UI does not offer
// "Join" to a member or to someone whose request is queued.
func (v *Visor) fillGroupMembership(res *visorapi.GroupResolveResult, id string) {
	mgr := v.groupManager()
	if mgr == nil {
		return
	}
	r, ok, err := mgr.Get(id)
	if err != nil || !ok {
		return
	}
	res.Status = r.Status
	res.Joined = r.Status == skychatgroup.StatusActive || r.Status == skychatgroup.StatusPending
}

// GroupAskAgain resubmits a declined join request from the stored record. It pays the same
// PoW and rate limits as a first request.
func (v *Visor) GroupAskAgain(id string) (visorapi.GroupInfo, error) {
	mgr := v.groupManager()
	if mgr == nil {
		return visorapi.GroupInfo{}, ErrGroupingDisabled
	}
	r, err := mgr.AskAgain(id, "")
	if err != nil {
		return visorapi.GroupInfo{}, err
	}
	return v.toInfoFor(r, mgr), nil
}

// GroupList returns every persisted group, with SubscriberAlive filled from the live
// session map.
func (v *Visor) GroupList() ([]visorapi.GroupInfo, error) {
	mgr := v.groupManager()
	if mgr == nil {
		return nil, ErrGroupingDisabled
	}
	all, err := mgr.List()
	if err != nil {
		return nil, err
	}
	subDrop := v.groupSubDropCount()
	deliverCount := v.groupDeliverCount()
	streamSendCount := v.groupStreamSendCount()
	out := make([]visorapi.GroupInfo, 0, len(all))
	for _, r := range all {
		info := v.toInfoFor(r, mgr)
		info.SubscriberAlive = mgr.SubscriberAlive(r.ID)
		info.PeerLastInbound = peerLivenessHex(mgr.PeerLiveness(r.ID))
		info.SubDropCount = subDrop
		info.DeliverCount = deliverCount
		info.StreamSendCount = streamSendCount
		info.PeerUpdateCount = peerUpdateCountHex(mgr.PeerUpdateCount(r.ID))
		out = append(out, info)
	}
	return out, nil
}

// groupSubDropCount returns the inbox-wide drop total of StreamGroupMessages, or 0 without
// an inbox. It is the same in every GroupInfo.
func (v *Visor) groupSubDropCount() uint64 {
	v.initLock.RLock()
	inbox := v.grouping.inbox
	v.initLock.RUnlock()
	if inbox == nil {
		return 0
	}
	return inbox.SubDropCount()
}

// groupStreamSendCount returns the visor-wide count of successful stream.Send calls in
// StreamGroupMessages, not counting Subscribed sentinels.
func (v *Visor) groupStreamSendCount() uint64 {
	return v.groupStreamSendCounter.Load()
}

// groupDeliverCount returns the visor-wide count of messages that reached the inbox since
// start, used to find where messages are lost.
func (v *Visor) groupDeliverCount() uint64 {
	v.initLock.RLock()
	inbox := v.grouping.inbox
	v.initLock.RUnlock()
	if inbox == nil {
		return 0
	}
	return inbox.deliverCount.Load()
}

// GroupGet returns a group's info or ErrGroupNotFound. It must fill SubscriberAlive
// itself, because toInfo does not read the session map.
func (v *Visor) GroupGet(id string) (visorapi.GroupInfo, error) {
	mgr := v.groupManager()
	if mgr == nil {
		return visorapi.GroupInfo{}, ErrGroupingDisabled
	}
	r, ok, err := mgr.Get(id)
	if err != nil {
		return visorapi.GroupInfo{}, err
	}
	if !ok {
		return visorapi.GroupInfo{}, ErrGroupNotFound
	}
	info := v.toInfoFor(r, mgr)
	info.SubscriberAlive = mgr.SubscriberAlive(r.ID)
	info.PeerLastInbound = peerLivenessHex(mgr.PeerLiveness(r.ID))
	info.SubDropCount = v.groupSubDropCount()
	info.DeliverCount = v.groupDeliverCount()
	info.StreamSendCount = v.groupStreamSendCount()
	info.PeerUpdateCount = peerUpdateCountHex(mgr.PeerUpdateCount(r.ID))
	info.Pins = v.groupPins(mgr, r.ID)
	return info, nil
}

// peerLivenessHex converts PeerLiveness to a hex-keyed map, or nil when empty so that
// omitempty drops the field.
func peerLivenessHex(in map[cipher.PubKey]time.Time) map[string]time.Time {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]time.Time, len(in))
	for pk, ts := range in {
		out[pk.Hex()] = ts
	}
	return out
}

// peerUpdateCountHex is peerLivenessHex for Manager.PeerUpdateCount.
func peerUpdateCountHex(in map[cipher.PubKey]uint64) map[string]uint64 {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]uint64, len(in))
	for pk, c := range in {
		out[pk.Hex()] = c
	}
	return out
}

// GroupInvite returns a new invite link for an owned group. Members get an error.
func (v *Visor) GroupInvite(id string) (string, error) {
	mgr := v.groupManager()
	if mgr == nil {
		return "", ErrGroupingDisabled
	}
	return mgr.BuildInvite(id)
}

// GroupAddMember extends the allowlist + persisted member list.
// Owner-side only.
func (v *Visor) GroupAddMember(id string, pk cipher.PubKey) (visorapi.GroupInfo, error) {
	mgr := v.groupManager()
	if mgr == nil {
		return visorapi.GroupInfo{}, ErrGroupingDisabled
	}
	r, err := mgr.AddMember(id, pk)
	if err != nil {
		return visorapi.GroupInfo{}, err
	}
	return v.toInfoFor(r, mgr), nil
}

func toJoinRequest(r skychatgroup.JoinRequest) visorapi.GroupJoinRequest {
	return visorapi.GroupJoinRequest{
		GroupID:   r.GroupID,
		PK:        r.PK,
		Note:      r.Note,
		AskedAt:   r.AskedAt,
		Status:    r.Status,
		DecidedAt: r.DecidedAt,
		DecidedBy: r.DecidedBy,
	}
}

// GroupJoinRequests returns the admission queue, newest first, including decided entries.
// Filter on Status == "pending" for the open ones.
func (v *Visor) GroupJoinRequests(id string) ([]visorapi.GroupJoinRequest, error) {
	mgr := v.groupManager()
	if mgr == nil {
		return nil, ErrGroupingDisabled
	}
	reqs, err := mgr.PendingJoins(id)
	if err != nil {
		return nil, err
	}
	out := make([]visorapi.GroupJoinRequest, 0, len(reqs))
	for _, r := range reqs {
		out = append(out, toJoinRequest(r))
	}
	return out, nil
}

// GroupApproveJoin admits a queued requester. Admin-only.
func (v *Visor) GroupApproveJoin(id string, pk cipher.PubKey) (visorapi.GroupInfo, error) {
	return v.groupRosterOp(id, pk, func(mgr *skychatgroup.Manager) (skychatgroup.Record, error) {
		return mgr.ApproveJoin(id, pk)
	})
}

// GroupDenyJoin declines a queued request. Admin-only.
func (v *Visor) GroupDenyJoin(id string, pk cipher.PubKey) error {
	mgr := v.groupManager()
	if mgr == nil {
		return ErrGroupingDisabled
	}
	return mgr.DenyJoin(id, pk)
}

// GroupRemoveMember evicts a peer from the roster. Admin-only. A kick,
// not a ban — the peer may ask to rejoin.
func (v *Visor) GroupRemoveMember(id string, pk cipher.PubKey) (visorapi.GroupInfo, error) {
	return v.groupRosterOp(id, pk, func(mgr *skychatgroup.Manager) (skychatgroup.Record, error) {
		return mgr.RemoveMember(id, pk)
	})
}

// GroupBanMember bars a peer from the group. Admin-only.
func (v *Visor) GroupBanMember(id string, pk cipher.PubKey) (visorapi.GroupInfo, error) {
	return v.groupRosterOp(id, pk, func(mgr *skychatgroup.Manager) (skychatgroup.Record, error) {
		return mgr.BanMember(id, pk)
	})
}

// GroupUnbanMember lifts a ban. The peer must ask to join again.
func (v *Visor) GroupUnbanMember(id string, pk cipher.PubKey) (visorapi.GroupInfo, error) {
	return v.groupRosterOp(id, pk, func(mgr *skychatgroup.Manager) (skychatgroup.Record, error) {
		return mgr.UnbanMember(id, pk)
	})
}

// GroupMuteMember restricts a peer from posting. Admin-only.
func (v *Visor) GroupMuteMember(id string, pk cipher.PubKey) (visorapi.GroupInfo, error) {
	return v.groupRosterOp(id, pk, func(mgr *skychatgroup.Manager) (skychatgroup.Record, error) {
		return mgr.MuteMember(id, pk)
	})
}

// GroupUnmuteMember lifts a posting restriction. Admin-only.
func (v *Visor) GroupUnmuteMember(id string, pk cipher.PubKey) (visorapi.GroupInfo, error) {
	return v.groupRosterOp(id, pk, func(mgr *skychatgroup.Manager) (skychatgroup.Record, error) {
		return mgr.UnmuteMember(id, pk)
	})
}

// GroupSetReadOnly suspends (or resumes) posting for every non-admin.
// Admin-only.
func (v *Visor) GroupSetReadOnly(id string, readOnly bool) (visorapi.GroupInfo, error) {
	return v.groupRosterOp(id, cipher.PubKey{}, func(mgr *skychatgroup.Manager) (skychatgroup.Record, error) {
		return mgr.SetReadOnly(id, readOnly)
	})
}

// GroupSetJoinPoW sets the join proof of work in leading zero bits, 0 for none. It is
// admin-only and local to this visor.
func (v *Visor) GroupSetJoinPoW(id string, bits uint8) (visorapi.GroupInfo, error) {
	return v.groupRosterOp(id, cipher.PubKey{}, func(mgr *skychatgroup.Manager) (skychatgroup.Record, error) {
		return mgr.SetJoinPoW(id, bits)
	})
}

// GroupSetPeerBackfill lets any online member, or only admins, serve history to joiners.
// If disabled, the group goes dark when no admin is up. Admin-only.
func (v *Visor) GroupSetPeerBackfill(id string, enabled bool) (visorapi.GroupInfo, error) {
	return v.groupRosterOp(id, cipher.PubKey{}, func(mgr *skychatgroup.Manager) (skychatgroup.Record, error) {
		return mgr.SetPeerBackfill(id, enabled)
	})
}

// GroupSetListed lists or unlists a group in this visor's discovery catalog.
// It is admin-only and not gossiped.
func (v *Visor) GroupSetListed(id string, listed bool) (visorapi.GroupInfo, error) {
	return v.groupRosterOp(id, cipher.PubKey{}, func(mgr *skychatgroup.Manager) (skychatgroup.Record, error) {
		return mgr.SetListed(id, listed)
	})
}

// GroupSetMeta updates a group's name or picture. It is founder-only, because members
// mirror the founder's record and would overwrite other edits.
func (v *Visor) GroupSetMeta(args visorapi.GroupSetMetaArgs) (visorapi.GroupInfo, error) {
	mgr := v.groupManager()
	if mgr == nil {
		return visorapi.GroupInfo{}, ErrGroupingDisabled
	}
	var (
		r       skychatgroup.Record
		err     error
		touched bool
	)
	if name := strings.TrimSpace(args.Name); name != "" {
		if r, err = mgr.Rename(args.ID, name); err != nil {
			return visorapi.GroupInfo{}, err
		}
		touched = true
	}
	if args.SetAvatar {
		var raw []byte
		if args.Avatar != "" {
			if raw, err = skychatprofile.DecodeAvatar(args.Avatar); err != nil {
				return visorapi.GroupInfo{}, err
			}
		}
		if r, err = mgr.SetAvatar(args.ID, raw); err != nil {
			return visorapi.GroupInfo{}, err
		}
		touched = true
	}
	if !touched {
		return visorapi.GroupInfo{}, errors.New("grouping: set meta: nothing to change")
	}
	return v.toInfoFor(r, mgr), nil
}

// GroupRefreshMeta re-reads display metadata from the founder. An unreachable founder
// returns the local record without an error.
func (v *Visor) GroupRefreshMeta(id string) (visorapi.GroupInfo, error) {
	mgr := v.groupManager()
	if mgr == nil {
		return visorapi.GroupInfo{}, ErrGroupingDisabled
	}
	ctx, cancel := context.WithTimeout(context.Background(), groupResolveBudget)
	defer cancel()
	r, _, err := mgr.RefreshMeta(ctx, id)
	if err != nil {
		return visorapi.GroupInfo{}, err
	}
	return v.toInfoFor(r, mgr), nil
}

// GroupCatalog asks host which groups and channels it publishes, answering locally when
// host is this visor.
func (v *Visor) GroupCatalog(host cipher.PubKey) ([]visorapi.GroupCatalogEntry, bool, error) {
	mgr := v.groupManager()
	if mgr == nil {
		return nil, false, ErrGroupingDisabled
	}
	var (
		entries   []skychatgroup.CatalogEntry
		truncated bool
		err       error
	)
	if host == (cipher.PubKey{}) || host == v.conf.PK {
		entries, truncated, err = mgr.Catalog()
		// Local records carry no Address, so fill it to match the remote path.
		for i := range entries {
			entries[i].Address = skychataddr.Group(entries[i].HostPK, entries[i].ID).String()
		}
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), groupCatalogBudget)
		defer cancel()
		entries, truncated, err = mgr.FetchCatalog(ctx, host)
	}
	if err != nil {
		return nil, false, err
	}
	out := make([]visorapi.GroupCatalogEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, visorapi.GroupCatalogEntry{
			ID: e.ID, HostPK: e.HostPK, Name: e.Name, Kind: e.Kind,
			Mode: e.Mode, Policy: e.Policy, PriceHint: e.PriceHint,
			Address: e.Address,
		})
	}
	return out, truncated, nil
}

// groupCatalogBudget caps one catalog fetch. Sits under a user watching a
// list appear, so it is tight for the same reason groupResolveBudget is.
const groupCatalogBudget = 15 * time.Second

// GroupRotateKey mints a new group key and seals a copy to each member. It is admin-only
// and fails for a plaintext group.
func (v *Visor) GroupRotateKey(id string) (visorapi.GroupInfo, error) {
	return v.groupRosterOp(id, cipher.PubKey{}, func(mgr *skychatgroup.Manager) (skychatgroup.Record, error) {
		return mgr.RotateKey(id)
	})
}

// groupRosterOp is the shared body of every admin command that mutates
// a group and returns its updated info.
func (v *Visor) groupRosterOp(_ string, _ cipher.PubKey, op func(*skychatgroup.Manager) (skychatgroup.Record, error)) (visorapi.GroupInfo, error) {
	mgr := v.groupManager()
	if mgr == nil {
		return visorapi.GroupInfo{}, ErrGroupingDisabled
	}
	r, err := op(mgr)
	if err != nil {
		return visorapi.GroupInfo{}, err
	}
	return v.toInfoFor(r, mgr), nil
}

// GroupPromoteAdmin adds pk to the group's admins. Any admin may call it.
func (v *Visor) GroupPromoteAdmin(id string, pk cipher.PubKey) (visorapi.GroupInfo, error) {
	mgr := v.groupManager()
	if mgr == nil {
		return visorapi.GroupInfo{}, ErrGroupingDisabled
	}
	r, err := mgr.PromoteAdmin(id, pk)
	if err != nil {
		return visorapi.GroupInfo{}, err
	}
	return v.toInfoFor(r, mgr), nil
}

// GroupDemoteAdmin removes pk from the group's admins. The founder cannot be demoted.
func (v *Visor) GroupDemoteAdmin(id string, pk cipher.PubKey) (visorapi.GroupInfo, error) {
	mgr := v.groupManager()
	if mgr == nil {
		return visorapi.GroupInfo{}, ErrGroupingDisabled
	}
	r, err := mgr.DemoteAdmin(id, pk)
	if err != nil {
		return visorapi.GroupInfo{}, err
	}
	return v.toInfoFor(r, mgr), nil
}

// GroupSend publishes into a group. Members submit through the owner's relay, which
// republishes with the sender's name. It times out after 30s.
func (v *Visor) GroupSend(args visorapi.GroupSendArgs) error {
	mgr := v.groupManager()
	if mgr == nil {
		return ErrGroupingDisabled
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return mgr.SendToGroup(ctx, args.ID, args.Text)
}

// GroupFileKey returns the per-file keys for one group attachment, so the group key stays
// in the visor. See filekey.go in the group package.
func (v *Visor) GroupFileKey(args visorapi.GroupFileKeyArgs) (visorapi.GroupFileKeyResult, error) {
	mgr := v.groupManager()
	if mgr == nil {
		return visorapi.GroupFileKeyResult{}, ErrGroupingDisabled
	}
	seal, open, epoch, err := mgr.FileKeys(args.ID, args.FileID)
	if err != nil {
		return visorapi.GroupFileKeyResult{}, err
	}
	return visorapi.GroupFileKeyResult{
		Seal:      seal,
		Open:      open,
		Epoch:     epoch,
		Encrypted: len(seal) > 0,
	}, nil
}

// GroupUnsend deletes a message this visor published, by its UnixNano timestamp.
// Only the sender can do this.
func (v *Visor) GroupUnsend(args visorapi.GroupUnsendArgs) error {
	mgr := v.groupManager()
	if mgr == nil {
		return ErrGroupingDisabled
	}
	return mgr.Unsend(args.ID, args.TS)
}

// GroupRemoveMessage deletes another member's message for everyone. It is admin-only and
// reads the signed body from the feeds, or else the history store.
func (v *Visor) GroupRemoveMessage(args visorapi.GroupRemoveMessageArgs) error {
	mgr := v.groupManager()
	if mgr == nil {
		return ErrGroupingDisabled
	}
	text, ok := mgr.MessageText(args.ID, args.SenderPK, args.TS)
	if !ok {
		text, ok = v.groupHistoryText(args.ID, args.SenderPK, args.TS)
	}
	if !ok {
		return fmt.Errorf("group: no message from %s at %d in %s", args.SenderPK, args.TS, args.ID)
	}
	return mgr.RemoveMessage(args.ID, args.SenderPK, args.TS, text)
}

// GroupPin pins or unpins one message. Admins may, and members when the
// group grants pin_messages.
func (v *Visor) GroupPin(args visorapi.GroupPinArgs) (visorapi.GroupInfo, error) {
	mgr := v.groupManager()
	if mgr == nil {
		return visorapi.GroupInfo{}, ErrGroupingDisabled
	}
	if args.Pin {
		text, ok := mgr.MessageText(args.ID, args.SenderPK, args.TS)
		if !ok {
			text, ok = v.groupHistoryText(args.ID, args.SenderPK, args.TS)
		}
		if !ok {
			return visorapi.GroupInfo{}, fmt.Errorf("group: no message from %s at %d in %s", args.SenderPK, args.TS, args.ID)
		}
		if err := mgr.PinMessage(args.ID, args.SenderPK, args.TS, text); err != nil {
			return visorapi.GroupInfo{}, err
		}
	} else if err := mgr.UnpinMessage(args.ID, args.SenderPK, args.TS); err != nil {
		return visorapi.GroupInfo{}, err
	}
	return v.GroupGet(args.ID)
}

// GroupSetPermissions changes the member rights named in args.Set and,
// when given, the slow mode. Admin only.
func (v *Visor) GroupSetPermissions(args visorapi.GroupPermissionsArgs) (visorapi.GroupInfo, error) {
	mgr := v.groupManager()
	if mgr == nil {
		return visorapi.GroupInfo{}, ErrGroupingDisabled
	}
	r, ok, err := mgr.Get(args.ID)
	if err != nil {
		return visorapi.GroupInfo{}, err
	}
	if !ok {
		return visorapi.GroupInfo{}, ErrGroupNotFound
	}
	perms := r.Permissions()
	for name, on := range args.Set {
		p, known := skychatgroup.PermissionByName(name)
		if !known {
			return visorapi.GroupInfo{}, fmt.Errorf("unknown permission %q", name)
		}
		if on {
			perms |= p
		} else {
			perms &^= p
		}
	}
	slow := r.SlowModeSec
	if args.SlowMode != "" {
		if slow, err = skychatgroup.ParseSlowMode(args.SlowMode); err != nil {
			return visorapi.GroupInfo{}, err
		}
	}
	if _, err := mgr.SetPermissions(args.ID, perms, slow); err != nil {
		return visorapi.GroupInfo{}, err
	}
	return v.GroupGet(args.ID)
}

// groupPins is the pins of group id with the text this visor holds.
func (v *Visor) groupPins(mgr *skychatgroup.Manager, id string) []visorapi.GroupPin {
	pins, err := mgr.Pins(id)
	if err != nil {
		return nil
	}
	out := make([]visorapi.GroupPin, 0, len(pins))
	for _, p := range pins {
		text := p.Text
		if text == "" {
			if t, ok := v.groupHistoryText(id, p.SenderPK, p.TSNano); ok && skychatgroup.MessageSHA256(t) == p.SHA256 {
				text = t
			}
		}
		out = append(out, visorapi.GroupPin{SenderPK: p.SenderPK, TS: p.TSNano, Text: text, At: p.At, By: p.By})
	}
	return out
}

// groupHistoryText finds the stored text of one group message.
func (v *Visor) groupHistoryText(id string, sender cipher.PubKey, tsNano int64) (string, bool) {
	v.initLock.RLock()
	hist := v.grouping.history
	v.initLock.RUnlock()
	if hist == nil {
		return "", false
	}
	ts := time.Unix(0, tsNano)
	msgs, err := hist.ListGroupSince(id, ts.Add(-time.Nanosecond))
	if err != nil {
		return "", false
	}
	for _, m := range msgs {
		if m.TS.After(ts) {
			break
		}
		if m.SenderPK == sender && m.TS.UnixNano() == tsNano {
			return m.Text, true
		}
	}
	return "", false
}

// GroupPoll returns messages that arrived after since. Callers must advance since by
// Arrived, not TS, or they miss history sent after newer messages.
func (v *Visor) GroupPoll(since time.Time) ([]visorapi.GroupMessage, error) {
	v.initLock.RLock()
	inbox := v.grouping.inbox
	v.initLock.RUnlock()
	if inbox == nil {
		return nil, ErrGroupingDisabled
	}
	return inbox.snapshotArrivedAfter(since), nil
}

// groupWaitMax bounds GroupWait, below the 30 s call timeout of the RPC
// clients.
const groupWaitMax = 20 * time.Second

// GroupWait is GroupPoll that waits up to wait for a message when none has arrived.
func (v *Visor) GroupWait(since time.Time, wait time.Duration) ([]visorapi.GroupMessage, error) {
	v.initLock.RLock()
	inbox := v.grouping.inbox
	v.initLock.RUnlock()
	if inbox == nil {
		return nil, ErrGroupingDisabled
	}
	return inbox.waitArrivedAfter(since, min(wait, groupWaitMax)), nil
}

// GroupHistoryFetcher reads the group history store. It is nil when persistence is off, so
// callers must check and return ErrGroupHistoryDisabled.
type GroupHistoryFetcher interface {
	// ListByGroup returns up to limit most recent messages for the
	// named group, newest last. Limit <= 0 returns all stored.
	ListByGroup(groupID string, limit int) ([]visorapi.GroupMessage, error)
	// ListGroupBefore returns up to limit messages strictly older than before, newest last.
	// A zero before means the newest page.
	ListGroupBefore(groupID string, before time.Time, limit int) ([]visorapi.GroupMessage, error)
	// Groups returns the IDs of groups that have stored messages.
	Groups() ([]string, error)
	// ListGroupSince returns stored messages strictly after since, oldest first, to backfill a
	// subscriber whose gap exceeds the inbox ring.
	ListGroupSince(groupID string, since time.Time) ([]visorapi.GroupMessage, error)
	// DeleteGroup erases the stored messages of a group this visor deleted or
	// left, and reports how many there were.
	DeleteGroup(groupID string) (int, error)
}

// GroupHistory returns up to limit recent persisted messages, which survive restarts.
// It returns ErrGroupHistoryDisabled when persistence is off.
func (v *Visor) GroupHistory(groupID string, limit int) ([]visorapi.GroupMessage, error) {
	return v.GroupHistoryPage(visorapi.GroupHistoryPageArgs{GroupID: groupID, Limit: limit})
}

// GroupHistoryPage returns up to Limit messages strictly older than Before, newest last.
// A zero Before asks for the newest page.
func (v *Visor) GroupHistoryPage(args visorapi.GroupHistoryPageArgs) ([]visorapi.GroupMessage, error) {
	v.initLock.RLock()
	hist := v.grouping.history
	v.initLock.RUnlock()
	if hist == nil {
		return nil, ErrGroupHistoryDisabled
	}
	msgs, err := hist.ListGroupBefore(args.GroupID, args.Before, args.Limit)
	if err != nil {
		return nil, err
	}
	// Older stores hold heartbeats as rows, so a page may come back short of Limit.
	kept := msgs[:0]
	for _, m := range msgs {
		if m.Text != skychatgroup.HeartbeatMarker {
			kept = append(kept, m)
		}
	}
	return kept, nil
}

// GroupHistoryGroups lists every group ID that has stored messages.
// Returns ErrGroupHistoryDisabled when persistence is off.
func (v *Visor) GroupHistoryGroups() ([]string, error) {
	v.initLock.RLock()
	hist := v.grouping.history
	v.initLock.RUnlock()
	if hist == nil {
		return nil, ErrGroupHistoryDisabled
	}
	return hist.Groups()
}

// GroupDelete tears down an owner-side group, marks it revoked and drops its
// stored history. The revoked record stays so group list still shows it.
func (v *Visor) GroupDelete(id string) error {
	mgr := v.groupManager()
	if mgr == nil {
		return ErrGroupingDisabled
	}
	if err := mgr.Delete(id); err != nil {
		return err
	}
	v.groupHistoryPurge(id)
	return nil
}

// GroupLeave is the member-side counterpart of Delete. The UI hides a left
// group, and a rejoin backfills from the group, so its history goes too.
func (v *Visor) GroupLeave(id string) error {
	mgr := v.groupManager()
	if mgr == nil {
		return ErrGroupingDisabled
	}
	if err := mgr.Leave(id); err != nil {
		return err
	}
	v.groupHistoryPurge(id)
	return nil
}

// GroupForget drops a group this visor left or deleted: its record, CXO data
// and stored history, so it no longer lists and does not come back at startup.
func (v *Visor) GroupForget(id string) error {
	mgr := v.groupManager()
	if mgr == nil {
		return ErrGroupingDisabled
	}
	if err := mgr.Forget(id); err != nil {
		return err
	}
	v.initLock.RLock()
	hist := v.grouping.history
	v.initLock.RUnlock()
	if hist != nil {
		if _, err := hist.DeleteGroup(id); err != nil {
			v.log.WithError(err).WithField("group", id).Warn("grouping: dropping history of a forgotten group failed")
		}
	}
	return nil
}

// groupHistoryPurge drops the stored history of a group that has ended.
func (v *Visor) groupHistoryPurge(id string) {
	v.initLock.RLock()
	hist := v.grouping.history
	mgr := v.grouping.manager
	v.initLock.RUnlock()
	if hist == nil || mgr == nil {
		return
	}
	r, ok, err := mgr.Get(id)
	if err != nil || !ok || !groupHistoryEnded(r.Status) {
		return
	}
	if _, err := hist.DeleteGroup(id); err != nil {
		v.log.WithError(err).WithField("group", id).Warn("grouping: dropping history of an ended group failed")
	}
}

// groupHistoryEnded reports whether a group's stored history should go: the
// operator deleted or left it.
func groupHistoryEnded(s skychatgroup.Status) bool {
	return s == skychatgroup.StatusRevoked || s == skychatgroup.StatusLeft
}

func (v *Visor) groupManager() *skychatgroup.Manager {
	v.initLock.RLock()
	defer v.initLock.RUnlock()
	return v.grouping.manager
}

func toInfo(r skychatgroup.Record) visorapi.GroupInfo {
	info := visorapi.GroupInfo{
		ID:   r.ID,
		Name: r.Name,
		Avatar: skychatprofile.Profile{
			Avatar: r.Avatar, AvatarMime: r.AvatarMime,
		}.AvatarDataURI(),
		OwnerPK:       r.OwnerPK,
		Port:          r.Port,
		Mode:          r.Mode,
		Kind:          r.Kind,
		JoinPolicy:    r.JoinPolicy(),
		PostPolicy:    r.PostPolicy(),
		Admins:        append([]cipher.PubKey(nil), r.Admins...),
		Members:       append([]cipher.PubKey(nil), r.Members...),
		Banned:        append([]cipher.PubKey(nil), r.Banned...),
		Muted:         append([]cipher.PubKey(nil), r.Muted...),
		ReadOnly:      r.ReadOnly,
		PeerBackfill:  r.PeerBackfillEnabled(),
		Listed:        r.Listed,
		JoinPoWBits:   r.JoinPoWRequired(),
		KeyEpoch:      r.KeyEpoch,
		Role:          r.Role,
		Status:        r.Status,
		CreatedAt:     r.CreatedAt,
		JoinedAt:      r.JoinedAt,
		LastMessageAt: r.LastMessageAt,
		// A public group has no key, so its governance is published in the clear.
		GovernanceSealed: r.Encrypted(),
	}
	// A record without KeyIssuedAt leaves key age and rotation time at zero.
	if r.Encrypted() && !r.KeyIssuedAt.IsZero() {
		age := time.Since(r.KeyIssuedAt.UTC())
		info.KeyAgeSeconds = int64(age / time.Second)
		info.KeyRotatesInSeconds = int64((skychatgroup.DefaultKeyMaxAge - age) / time.Second)
	}
	return info
}

// toInfoFor is toInfo plus the caller-specific fields. Every client answer must use it,
// because a bare toInfo has a zero CanPost that reads as "may not post".
func (v *Visor) toInfoFor(r skychatgroup.Record, mgr *skychatgroup.Manager) visorapi.GroupInfo {
	info := toInfo(r)
	canPost, reason := r.CanPost(v.conf.PK)
	info.CanPost, info.CannotPostReason = canPost, reason
	info.CannotPostCode = r.PostBlock(v.conf.PK)
	info.Permissions = r.Permissions().Map()
	info.SlowModeSec = r.SlowModeSec
	member := !r.Bans(v.conf.PK) && !r.Status.Terminal()
	info.CanPin = member && r.MemberMay(v.conf.PK, skychatgroup.PermPinMessages) && !r.Mutes(v.conf.PK)
	info.CanInvite = member && r.MemberMay(v.conf.PK, skychatgroup.PermAddMembers)
	info.CanChangeInfo = member && (r.FoundedBy(v.conf.PK) || r.MemberMay(v.conf.PK, skychatgroup.PermChangeInfo))
	if mgr != nil {
		if limits, err := mgr.PostingLimits(r.ID); err == nil {
			info.SlowModeWaitMs = limits.SlowModeWaitMs
		}
	}
	if mgr != nil && r.AdministeredBy(v.conf.PK) {
		if reqs, err := mgr.PendingJoins(r.ID); err == nil {
			for _, q := range reqs {
				if q.Pending() {
					info.PendingJoins++
				}
			}
		}
	}
	return info
}

// groupInbox is a bounded ring of inbound group messages for GroupPoll, with live
// subscribers that drop rather than block when slow. A nil mgr is tolerated.
type groupInbox struct {
	mu  sync.Mutex
	cap int
	buf []visorapi.GroupMessage
	// lastArrived is the newest Arrived stamped, so the next is later. Under mu.
	lastArrived time.Time
	// arrived is closed and replaced when a message arrives. Under mu.
	arrived chan struct{}
	mgr     *skychatgroup.Manager

	subsMu sync.RWMutex
	subs   map[*groupSub]struct{}

	// subDropTotal accumulates drop counts of removed subscribers, so SubDropCount stays
	// monotonic.
	subDropTotal atomic.Uint64

	// deliverCount counts every deliver() call, used to tell whether drops happen at the
	// inbox fan-out or further upstream.
	deliverCount atomic.Uint64

	// hist, when non-nil, persists every delivered message. Write errors never block delivery.
	hist groupHistorySink
}

// groupHistorySink persists group messages. It is defined here so that pkg/visor does not
// depend on cmd/apps/skychat types.
type groupHistorySink interface {
	// AppendGroup stores one message. Returns nil on success, or an
	// error that the caller should log but not propagate.
	AppendGroup(groupID, senderPK, text string, ts time.Time, outgoing bool) error
	// DeleteGroupMessage erases the stored copies of a message a group
	// admin removed.
	DeleteGroupMessage(groupID string, rm skychatgroup.RemovedMessage) (int, error)
}

// groupSub is one live subscription. The inbox closes ch on unsubscribe.
type groupSub struct {
	ch        chan visorapi.GroupMessage
	dropCount atomic.Uint64
}

func newGroupInbox(capacity int) *groupInbox {
	if capacity <= 0 {
		capacity = groupInboxCap
	}
	return &groupInbox{cap: capacity, buf: make([]visorapi.GroupMessage, 0, capacity)}
}

// setManager wires the group Manager so deliver() can refresh last_message_at.
func (g *groupInbox) setManager(mgr *skychatgroup.Manager) {
	g.mu.Lock()
	g.mgr = mgr
	g.mu.Unlock()
}

func (g *groupInbox) deliver(groupID string, senderPK cipher.PubKey, msg skychatgroup.Message) {
	// A heartbeat must not reach subscribers, the ring, history or last_message_at.
	if skychatgroup.Heartbeat(msg) {
		return
	}
	gm := visorapi.GroupMessage{
		GroupID:  groupID,
		SenderPK: senderPK,
		Text:     msg.Text,
		TS:       msg.TS,
	}
	g.deliverCount.Add(1)
	g.mu.Lock()
	// A feed that reconnects replays what it holds. A message the ring has
	// keeps its first arrival, or every replay would reach the pollers again.
	held := g.holdsLocked(gm)
	if !held {
		gm.Arrived = time.Now().UTC()
		if !gm.Arrived.After(g.lastArrived) {
			gm.Arrived = g.lastArrived.Add(time.Nanosecond)
		}
		g.lastArrived = gm.Arrived
		g.buf = append(g.buf, gm)
		if len(g.buf) > g.cap {
			drop := len(g.buf) - g.cap
			g.buf = append(g.buf[:0], g.buf[drop:]...)
		}
		if g.arrived != nil {
			close(g.arrived)
			g.arrived = nil
		}
	}
	mgr := g.mgr
	g.mu.Unlock()
	if held {
		return // a replay, delivered when it first arrived
	}

	// select with default, so a backed-up subscriber only drops its own copy.
	g.subsMu.RLock()
	for sub := range g.subs {
		select {
		case sub.ch <- gm:
		default:
			sub.dropCount.Add(1)
		}
	}
	g.subsMu.RUnlock()

	// Persisting is best-effort and never blocks delivery.
	if g.hist != nil {
		// This is the inbound path, so outgoing is false.
		_ = g.hist.AppendGroup(groupID, senderPK.Hex(), msg.Text, msg.TS, false) //nolint:errcheck
	}
	// Also update last_message_at here, because some delivery paths appear to bypass the
	// handler installed by openLocked.
	if mgr != nil {
		mgr.MarkMessageDelivered(groupID, msg.TS)
	}
}

// removedDrop removes an admin-removed message from the ring and the history store.
func (g *groupInbox) removedDrop(groupID string, rm skychatgroup.RemovedMessage) {
	g.mu.Lock()
	kept := g.buf[:0]
	for _, m := range g.buf {
		if m.GroupID == groupID && m.SenderPK == rm.SenderPK && m.TS.UnixNano() == rm.TSNano &&
			skychatgroup.MessageSHA256(m.Text) == rm.SHA256 {
			continue
		}
		kept = append(kept, m)
	}
	g.buf = kept
	g.mu.Unlock()
	if g.hist != nil {
		_, _ = g.hist.DeleteGroupMessage(groupID, rm) //nolint:errcheck // the read path still hides it
	}
}

func (g *groupInbox) holdsLocked(gm visorapi.GroupMessage) bool {
	for i := len(g.buf) - 1; i >= 0; i-- {
		m := g.buf[i]
		if m.GroupID == gm.GroupID && m.SenderPK == gm.SenderPK && m.TS.Equal(gm.TS) && m.Text == gm.Text {
			return true
		}
	}
	return false
}

// waitArrivedAfter is snapshotArrivedAfter that waits up to wait for a
// message when none arrived after since.
func (g *groupInbox) waitArrivedAfter(since time.Time, wait time.Duration) []visorapi.GroupMessage {
	out, ch := g.arrivedOrWait(since)
	if len(out) > 0 || wait <= 0 {
		return out
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	for {
		select {
		case <-ch:
		case <-t.C:
			return nil
		}
		if out, ch = g.arrivedOrWait(since); len(out) > 0 {
			return out
		}
	}
}

// arrivedOrWait returns the messages that arrived after since, or when there
// are none a channel closed on the next arrival.
func (g *groupInbox) arrivedOrWait(since time.Time) ([]visorapi.GroupMessage, chan struct{}) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if out := g.arrivedAfterLocked(since); len(out) > 0 {
		return out, nil
	}
	if g.arrived == nil {
		g.arrived = make(chan struct{})
	}
	return nil, g.arrived
}

// snapshotArrivedAfter is the inbox's messages that arrived after since,
// whatever their TS, in arrival order.
func (g *groupInbox) snapshotArrivedAfter(since time.Time) []visorapi.GroupMessage {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.arrivedAfterLocked(since)
}

func (g *groupInbox) arrivedAfterLocked(since time.Time) []visorapi.GroupMessage {
	out := make([]visorapi.GroupMessage, 0, len(g.buf))
	for _, m := range g.buf {
		if m.Arrived.After(since) {
			out = append(out, m)
		}
	}
	return out
}

func (g *groupInbox) snapshotAfter(since time.Time) []visorapi.GroupMessage {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]visorapi.GroupMessage, 0, len(g.buf))
	for _, m := range g.buf {
		if m.TS.After(since) {
			out = append(out, m)
		}
	}
	return out
}

// subscribe registers a live subscriber with a queue of bufSize that drops on overflow.
// The caller must call unsubscribe when done.
func (g *groupInbox) subscribe(bufSize int) *groupSub {
	if bufSize <= 0 {
		bufSize = 64
	}
	sub := &groupSub{ch: make(chan visorapi.GroupMessage, bufSize)}
	g.subsMu.Lock()
	if g.subs == nil {
		g.subs = make(map[*groupSub]struct{})
	}
	g.subs[sub] = struct{}{}
	g.subsMu.Unlock()
	return sub
}

// unsubscribe removes sub and closes its channel. A second call is a no-op.
func (g *groupInbox) unsubscribe(sub *groupSub) {
	if sub == nil {
		return
	}
	g.subsMu.Lock()
	if _, ok := g.subs[sub]; ok {
		delete(g.subs, sub)
		// Keep SubDropCount monotonic. subsMu stops this from racing with the live sum.
		g.subDropTotal.Add(sub.dropCount.Load())
		close(sub.ch)
	}
	g.subsMu.Unlock()
}

// SubDropCount returns the inbox-wide total of messages dropped on full subscriber
// channels, including removed subscribers.
func (g *groupInbox) SubDropCount() uint64 {
	total := g.subDropTotal.Load()
	g.subsMu.RLock()
	for sub := range g.subs {
		total += sub.dropCount.Load()
	}
	g.subsMu.RUnlock()
	return total
}
