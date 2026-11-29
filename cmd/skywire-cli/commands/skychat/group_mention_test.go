// Package cliskychat cmd/skywire-cli/commands/skychat/group_mention_test.go c4-vis-cli
package cliskychat

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	skychatgroup "github.com/skycoin/skywire/pkg/skychat/group"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func TestGroupMentionBody(t *testing.T) {
	a, _ := cipher.GenerateKeyPair()
	b, _ := cipher.GenerateKeyPair()
	got, err := groupMentionBody("hi @"+a.Hex()+" there", []string{a.Hex(), "@" + b.Hex()})
	require.NoError(t, err)
	require.Equal(t, skychatgroup.MentionText(b)+" hi "+skychatgroup.MentionText(a)+" there", got)

	got, err = groupMentionBody("plain", nil)
	require.NoError(t, err)
	require.Equal(t, "plain", got)
}

func TestGroupNameBookOutput(t *testing.T) {
	self, _ := cipher.GenerateKeyPair()
	bob, _ := cipher.GenerateKeyPair()
	carol, _ := cipher.GenerateKeyPair()
	book := groupNameBookLoad(nil)
	book.contacts[bob] = "Bob"
	book.profiles[carol] = "Carol"
	body := "hey " + skychatgroup.MentionText(self) + ", " + skychatgroup.MentionText(bob) + " and " + skychatgroup.MentionText(carol) + "\nbye"
	m := groupMessageJSON{TS: time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC), GroupID: "g1", SenderPK: bob.Hex(), Body: body}

	line := book.groupMessageOut(self, m, false, false)
	require.Equal(t, "[2026-11-28T12:00:00Z] [g1] "+bob.Hex()+": hey "+skychatgroup.MentionText(self)+", @Bob and @Carol\\nbye", line)

	var got groupMessageJSON
	require.NoError(t, json.Unmarshal([]byte(book.groupMessageOut(self, m, true, false)), &got))
	require.Equal(t, body, got.Body, "--json keeps the body as sent")
	require.True(t, got.MentionsYou)
	require.Equal(t, []groupMentionJSON{{PK: self}, {PK: bob, Name: "Bob"}, {PK: carol, Name: "Carol"}}, got.Mentions)

	n, from := book.Name(carol)
	require.Equal(t, "Carol", n)
	require.Equal(t, "profile", from)
}

func TestGroupMemberRows(t *testing.T) {
	owner, _ := cipher.GenerateKeyPair()
	admin, _ := cipher.GenerateKeyPair()
	member, _ := cipher.GenerateKeyPair()
	info := visorapi.GroupInfo{OwnerPK: owner, Members: []cipher.PubKey{member, admin, owner}, Admins: []cipher.PubKey{admin}, Muted: []cipher.PubKey{member}}
	book := groupNameBookLoad(nil)
	book.contacts[member] = "Mel"
	rows := groupMemberRows(info, book)
	require.Equal(t, []groupMemberRow{
		{PK: owner, Role: "owner"},
		{PK: admin, Role: "admin"},
		{PK: member, Name: "Mel", NameSource: "contact", Muted: true},
	}, rows)
}
