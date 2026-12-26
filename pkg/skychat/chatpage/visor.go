// Package chatpage pkg/skychat/chatpage/visor.go c4-app-chat
package chatpage

import (
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/contacts"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// Visor is what the page reads and writes on the visor behind the chat: its
// rooms, profile, contact book, skychat password and voice calls. A
// visorapi.API is one. Skychat without a visor answers with its own CXO
// group and contact store and refuses the rest.
type Visor interface {
	GroupList() ([]visorapi.GroupInfo, error)
	GroupGet(id string) (visorapi.GroupInfo, error)
	GroupPoll(since time.Time) ([]visorapi.GroupMessage, error)
	GroupHistory(groupID string, limit int) ([]visorapi.GroupMessage, error)
	GroupSend(args visorapi.GroupSendArgs) error
	GroupUnsend(args visorapi.GroupUnsendArgs) error
	GroupRemoveMessage(args visorapi.GroupRemoveMessageArgs) error
	GroupPin(args visorapi.GroupPinArgs) (visorapi.GroupInfo, error)
	GroupCreate(args visorapi.GroupCreateArgs) (visorapi.GroupInfo, string, error)
	GroupJoin(args visorapi.GroupJoinArgs) (visorapi.GroupInfo, error)
	GroupAskAgain(id string) (visorapi.GroupInfo, error)
	GroupLeave(id string) error
	GroupDelete(id string) error
	GroupForget(id string) error
	GroupInvite(id string) (string, error)
	GroupAddMember(id string, pk cipher.PubKey) (visorapi.GroupInfo, error)
	GroupRemoveMember(id string, pk cipher.PubKey) (visorapi.GroupInfo, error)
	GroupBanMember(id string, pk cipher.PubKey) (visorapi.GroupInfo, error)
	GroupUnbanMember(id string, pk cipher.PubKey) (visorapi.GroupInfo, error)
	GroupMuteMember(id string, pk cipher.PubKey) (visorapi.GroupInfo, error)
	GroupUnmuteMember(id string, pk cipher.PubKey) (visorapi.GroupInfo, error)
	GroupPromoteAdmin(id string, pk cipher.PubKey) (visorapi.GroupInfo, error)
	GroupDemoteAdmin(id string, pk cipher.PubKey) (visorapi.GroupInfo, error)
	GroupApproveJoin(id string, pk cipher.PubKey) (visorapi.GroupInfo, error)
	GroupDenyJoin(id string, pk cipher.PubKey) error
	GroupJoinRequests(id string) ([]visorapi.GroupJoinRequest, error)
	GroupSetPermissions(args visorapi.GroupPermissionsArgs) (visorapi.GroupInfo, error)
	GroupSetMeta(args visorapi.GroupSetMetaArgs) (visorapi.GroupInfo, error)
	GroupSetReadOnly(id string, readOnly bool) (visorapi.GroupInfo, error)
	GroupSetListed(id string, listed bool) (visorapi.GroupInfo, error)
	GroupRotateKey(id string) (visorapi.GroupInfo, error)
	GroupSetJoinPoW(id string, bits uint8) (visorapi.GroupInfo, error)
	GroupCatalog(host cipher.PubKey) ([]visorapi.GroupCatalogEntry, bool, error)
	GroupResolve(args visorapi.GroupResolveArgs) (visorapi.GroupResolveResult, error)

	ProfileGet() (visorapi.Profile, error)
	ProfileSet(args visorapi.ProfileSetArgs) (visorapi.Profile, error)
	ProfileFetch(pk cipher.PubKey) (visorapi.Profile, error)

	ContactsList() ([]contacts.Contact, error)
	ContactsPut(c contacts.Contact) (*contacts.Contact, error)
	ContactsDelete(uid string) error

	SkychatPasswordIsSet() (bool, error)
	SetSkychatPassword(oldPassword, newPassword string) error
	ClearSkychatPassword(oldPassword string) error

	VoiceActive() ([]string, error)
	VoiceIncoming() ([]string, error)
	VoiceDialing() ([]visorapi.VoiceDialingInfo, error)
	VoiceDial(peer cipher.PubKey) (string, error)
	VoiceAnswer(callID string) error
	VoiceDecline(callID string) error
	VoiceHangup(callID string) error
	VoiceMute(callID string, mic, speaker bool) error
}

var _ Visor = visorapi.API(nil)
