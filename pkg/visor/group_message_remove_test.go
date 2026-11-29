//go:build !js

package visor

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	skychatgroup "github.com/skycoin/skywire/pkg/skychat/group"
	"github.com/skycoin/skywire/pkg/skychat/history"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func TestGroupInboxRemovedDrop(t *testing.T) {
	hs, err := history.NewBoltStore(filepath.Join(t.TempDir(), "group-history.db"), groupHistoryLimits(nil))
	require.NoError(t, err)
	t.Cleanup(func() { _ = hs.Close() }) //nolint:errcheck
	adapter := &groupHistoryAdapter{store: hs, log: logging.MustGetLogger("group-message-remove-test")}
	inbox := newGroupInbox(16)
	inbox.hist = adapter

	sender, _ := cipher.GenerateKeyPair()
	ts := time.Now().UTC().Truncate(time.Microsecond)
	inbox.deliver("g", sender, skychatgroup.Message{SenderPK: sender, Text: "spam", TS: ts})
	inbox.deliver("g", sender, skychatgroup.Message{SenderPK: sender, Text: "fine", TS: ts.Add(time.Second)})
	require.Len(t, inbox.snapshotArrivedAfter(time.Time{}), 2)

	inbox.removedDrop("g", skychatgroup.RemovedMessage{SenderPK: sender, TSNano: ts.UnixNano(), SHA256: skychatgroup.MessageSHA256("spam")})

	left := inbox.snapshotArrivedAfter(time.Time{})
	require.Len(t, left, 1)
	require.Equal(t, "fine", left[0].Text)
	stored, err := adapter.ListByGroup("g", 0)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.Equal(t, "fine", stored[0].Text)
}

func TestGroupHistoryAdapterHidesRemoved(t *testing.T) {
	hs, err := history.NewBoltStore(filepath.Join(t.TempDir(), "group-history.db"), groupHistoryLimits(nil))
	require.NoError(t, err)
	t.Cleanup(func() { _ = hs.Close() }) //nolint:errcheck
	sender, _ := cipher.GenerateKeyPair()
	ts := time.Now().UTC().Truncate(time.Microsecond)
	adapter := &groupHistoryAdapter{
		store: hs,
		log:   logging.MustGetLogger("group-message-remove-test"),
		removed: func(_ string, pk cipher.PubKey, at time.Time, text string) bool {
			return pk == sender && at.Equal(ts) && text == "spam"
		},
	}
	require.NoError(t, adapter.AppendGroup("g", sender.Hex(), "spam", ts, false))
	require.NoError(t, adapter.AppendGroup("g", sender.Hex(), "fine", ts.Add(time.Second), false))

	for name, list := range map[string]func() ([]visorapi.GroupMessage, error){
		"by group": func() ([]visorapi.GroupMessage, error) { return adapter.ListByGroup("g", 0) },
		"before":   func() ([]visorapi.GroupMessage, error) { return adapter.ListGroupBefore("g", time.Time{}, 10) },
		"since":    func() ([]visorapi.GroupMessage, error) { return adapter.ListGroupSince("g", time.Time{}) },
	} {
		msgs, err := list()
		require.NoError(t, err, name)
		require.Len(t, msgs, 1, name)
		require.Equal(t, "fine", msgs[0].Text, name)
	}
}
