package chatpage

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func TestUnreadOnce(t *testing.T) {
	var s pageState
	ms := []ui2.ChatMsg{
		{ID: "1", TS: time.Now()},
		{ID: "2", TS: time.Now(), Outgoing: true},
		{ID: "3", TS: time.Now().Add(-30 * 24 * time.Hour)},
		{TS: time.Now()},
	}
	require.Equal(t, []string{"1"}, s.unread(ms))
	require.Empty(t, s.unread(ms), "a receipt goes out once")
}

func TestDataURI(t *testing.T) {
	mime, b, ok := DataURI("data:image/png;base64,aGk=")
	require.True(t, ok)
	require.Equal(t, "image/png", mime)
	require.Equal(t, "hi", string(b))
	_, _, ok = DataURI("data:text/html;base64,aGk=")
	require.False(t, ok)
	_, _, ok = DataURI("")
	require.False(t, ok)
}

func TestJoinArgs(t *testing.T) {
	require.Equal(t, "skychat:invite:abc", JoinArgs(" skychat:invite:abc ").Invite)
	a := JoinArgs("skychat://0123/room")
	require.Empty(t, a.Invite)
	require.Equal(t, "skychat://0123/room", a.Address)
}

type groupHistoryStub struct {
	stored []visorapi.GroupMessage
}

func (s groupHistoryStub) GroupHistory(string, int) ([]visorapi.GroupMessage, error) {
	return s.stored, nil
}

func TestGroupMsgsWithHistory(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	at := func(h int, text string) visorapi.GroupMessage {
		return visorapi.GroupMessage{GroupID: "g", SenderPK: pk, Text: text, TS: time.Date(2026, 12, h, 12, 0, 0, 0, time.UTC)}
	}
	stored := []visorapi.GroupMessage{at(1, "old"), at(10, "stored and live")}
	// The inbox lists by arrival: a backfilled old message came in last.
	inbox := []visorapi.GroupMessage{at(10, "stored and live"), at(13, "today"), at(2, "backfilled")}

	got := GroupMsgsWithHistory(groupHistoryStub{stored: stored}, "g", inbox)
	var texts []string
	for _, m := range got {
		texts = append(texts, m.Text)
	}
	require.Equal(t, []string{"old", "backfilled", "stored and live", "today"}, texts)
}

func TestGroupKind(t *testing.T) {
	require.Equal(t, "channel", string(groupKind("channel")))
	require.Equal(t, "public", string(groupKind("bogus")))
}
