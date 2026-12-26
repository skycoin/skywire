// Package commands cmd/apps/skychat/commands/page_visorless.go c4-app-chat
package commands

import (
	"errors"
	"sort"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/contacts"
	"github.com/skycoin/skywire/pkg/skychat/group"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// visorless is the page's Visor for a skychat with no visor to reach. Rooms
// are the --cxo-group, contacts are the skychat nickname store, and the rest
// needs a visor.
type visorless struct{}

var errVisorless = errors.New("this needs a visor: skychat runs without one")

// cxoGroupInfo is the --cxo-group as a room, false while it starts or when
// there is none.
func cxoGroupInfo() (visorapi.GroupInfo, bool) {
	if cxoGroup == "" || cxoGroupSession() == nil {
		return visorapi.GroupInfo{}, false
	}
	cxoMu.Lock()
	owner := cxoGroupOwnerPK
	members := append([]cipher.PubKey(nil), cxoGroupMembers...)
	role := cxoGroupRole
	cxoMu.Unlock()
	name := cxoGroupName
	if name == "" {
		name = cxoGroup
	}
	return visorapi.GroupInfo{
		ID: cxoGroup, Name: name, OwnerPK: owner, Mode: group.ModePublic, Kind: group.KindPrivate,
		Members: members, Role: role, Status: group.StatusActive, CanPost: true,
	}, true
}

func (visorless) GroupList() ([]visorapi.GroupInfo, error) {
	if g, ok := cxoGroupInfo(); ok {
		return []visorapi.GroupInfo{g}, nil
	}
	return []visorapi.GroupInfo{}, nil
}

func (visorless) GroupGet(id string) (visorapi.GroupInfo, error) {
	if g, ok := cxoGroupInfo(); ok && g.ID == id {
		return g, nil
	}
	return visorapi.GroupInfo{}, errVisorless
}

// GroupPoll has nothing: GroupHistory replays the group's feeds.
func (visorless) GroupPoll(time.Time) ([]visorapi.GroupMessage, error) { return nil, nil }

func (visorless) GroupHistory(id string, limit int) ([]visorapi.GroupMessage, error) {
	sess := cxoGroupSession()
	if sess == nil || id != cxoGroup {
		return nil, errVisorless
	}
	var out []visorapi.GroupMessage
	sess.ReplayHistoryThrough(func(_ string, _ cipher.PubKey, m group.Message) {
		out = append(out, visorapi.GroupMessage{GroupID: id, SenderPK: m.SenderPK, Text: m.Text, TS: m.TS})
	}, cxoGroupHistoryCap)
	sort.Slice(out, func(i, j int) bool { return out[i].TS.Before(out[j].TS) })
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

func (visorless) GroupSend(args visorapi.GroupSendArgs) error {
	sess := cxoGroupSession()
	if sess == nil || args.ID != cxoGroup {
		return errVisorless
	}
	return sess.Send(args.Text)
}

func (visorless) GroupUnsend(visorapi.GroupUnsendArgs) error { return errVisorless }
func (visorless) GroupRemoveMessage(visorapi.GroupRemoveMessageArgs) error {
	return errVisorless
}
func (visorless) GroupPin(visorapi.GroupPinArgs) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, errVisorless
}
func (visorless) GroupCreate(visorapi.GroupCreateArgs) (visorapi.GroupInfo, string, error) {
	return visorapi.GroupInfo{}, "", errVisorless
}
func (visorless) GroupJoin(visorapi.GroupJoinArgs) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, errVisorless
}
func (visorless) GroupAskAgain(string) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, errVisorless
}
func (visorless) GroupLeave(string) error                   { return errVisorless }
func (visorless) GroupDelete(string) error                  { return errVisorless }
func (visorless) GroupForget(string) error                  { return errVisorless }
func (visorless) GroupInvite(string) (string, error)        { return "", errVisorless }
func (visorless) GroupDenyJoin(string, cipher.PubKey) error { return errVisorless }
func (visorless) GroupAddMember(string, cipher.PubKey) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, errVisorless
}
func (visorless) GroupRemoveMember(string, cipher.PubKey) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, errVisorless
}
func (visorless) GroupBanMember(string, cipher.PubKey) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, errVisorless
}
func (visorless) GroupUnbanMember(string, cipher.PubKey) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, errVisorless
}
func (visorless) GroupMuteMember(string, cipher.PubKey) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, errVisorless
}
func (visorless) GroupUnmuteMember(string, cipher.PubKey) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, errVisorless
}
func (visorless) GroupPromoteAdmin(string, cipher.PubKey) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, errVisorless
}
func (visorless) GroupDemoteAdmin(string, cipher.PubKey) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, errVisorless
}
func (visorless) GroupApproveJoin(string, cipher.PubKey) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, errVisorless
}
func (visorless) GroupJoinRequests(string) ([]visorapi.GroupJoinRequest, error) {
	return nil, errVisorless
}
func (visorless) GroupSetPermissions(visorapi.GroupPermissionsArgs) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, errVisorless
}
func (visorless) GroupSetMeta(visorapi.GroupSetMetaArgs) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, errVisorless
}
func (visorless) GroupSetReadOnly(string, bool) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, errVisorless
}
func (visorless) GroupSetListed(string, bool) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, errVisorless
}
func (visorless) GroupRotateKey(string) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, errVisorless
}

func (visorless) GroupSetJoinPoW(string, uint8) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, errVisorless
}

func (visorless) GroupCatalog(cipher.PubKey) ([]visorapi.GroupCatalogEntry, bool, error) {
	return nil, false, errVisorless
}

func (visorless) GroupResolve(visorapi.GroupResolveArgs) (visorapi.GroupResolveResult, error) {
	return visorapi.GroupResolveResult{}, errVisorless
}

func (visorless) ProfileGet() (visorapi.Profile, error) { return visorapi.Profile{}, errVisorless }
func (visorless) ProfileSet(visorapi.ProfileSetArgs) (visorapi.Profile, error) {
	return visorapi.Profile{}, errVisorless
}
func (visorless) ProfileFetch(cipher.PubKey) (visorapi.Profile, error) {
	return visorapi.Profile{}, errVisorless
}

// ContactsList is the skychat nickname store as contacts.
func (visorless) ContactsList() ([]contacts.Contact, error) {
	var out []contacts.Contact
	for hex, name := range contactNames() {
		var pk cipher.PubKey
		if pk.Set(hex) == nil && name != "" {
			out = append(out, contacts.Contact{UID: hex, Name: name, Keys: []cipher.PubKey{pk}})
		}
	}
	return out, nil
}

// ContactsPut names the contact's first key in the nickname store.
func (visorless) ContactsPut(c contacts.Contact) (*contacts.Contact, error) {
	if contactStore == nil || len(c.Keys) == 0 {
		return nil, errVisorless
	}
	name, err := contactStore.Set(c.Keys[0].Hex(), c.Name)
	if err != nil {
		return nil, err
	}
	c.Name = name
	return &c, nil
}

// ContactsDelete drops the nickname of the key uid.
func (visorless) ContactsDelete(uid string) error {
	if contactStore == nil {
		return errVisorless
	}
	_, err := contactStore.Set(uid, "")
	return err
}

func (visorless) SkychatPasswordIsSet() (bool, error)     { return false, errVisorless }
func (visorless) SetSkychatPassword(string, string) error { return errVisorless }
func (visorless) ClearSkychatPassword(string) error       { return errVisorless }

func (visorless) VoiceActive() ([]string, error)   { return nil, errVisorless }
func (visorless) VoiceIncoming() ([]string, error) { return nil, errVisorless }
func (visorless) VoiceDialing() ([]visorapi.VoiceDialingInfo, error) {
	return nil, errVisorless
}
func (visorless) VoiceDial(cipher.PubKey) (string, error) { return "", errVisorless }
func (visorless) VoiceAnswer(string) error                { return errVisorless }
func (visorless) VoiceDecline(string) error               { return errVisorless }
func (visorless) VoiceHangup(string) error                { return errVisorless }
func (visorless) VoiceMute(string, bool, bool) error      { return errVisorless }
