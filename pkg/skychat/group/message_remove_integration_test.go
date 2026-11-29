package group

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
)

// feedHolds reports whether the visor's own feed still serves msg.
func feedHolds(m *Manager, id string, msg Message) bool {
	m.mu.RLock()
	sess := m.sessions[id]
	m.mu.RUnlock()
	held := false
	sess.messageLeafFind(sess.pub.Walk, msg.SenderPK, msg.TS.UnixNano(), func(string, string) { held = true })
	return held
}

// Over dmsg: B posts, admin A deletes it for everyone, and B's visor, the
// sender, applies the record from A's feed, drops its own leaf, and still
// knows about it after a restart.
func TestMessageRemoveIntegration_AdminRemovesMemberMessage(t *testing.T) {
	a, b := newGroupEnv(t)
	id := createAndJoin(t, a, b)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	require.NoError(t, b.mgr.SendToGroup(ctx, id, "spam"))
	require.NoError(t, b.mgr.SendToGroup(ctx, id, "fine"))
	waitInbox(t, a.inbox, "B's messages at the admin", func(msgs []Message) bool {
		return hasText("spam")(msgs) && hasText("fine")(msgs)
	})
	var spam, fine Message
	for _, m := range a.inbox.snapshot() {
		switch m.Text {
		case "spam":
			spam = m
		case "fine":
			fine = m
		}
	}

	require.ErrorIs(t, b.mgr.RemoveMessage(id, a.pk, spam.TS.UnixNano(), "x"), ErrMessageRemoveNotAdmin)

	removed := make(chan RemovedMessage, 4)
	b.mgr.SetMessageRemovedHandler(func(_ string, rm RemovedMessage) { removed <- rm })
	text, ok := a.mgr.MessageText(id, b.pk, spam.TS.UnixNano())
	require.True(t, ok, "the admin holds the leaf it aggregated")
	require.NoError(t, a.mgr.RemoveMessage(id, b.pk, spam.TS.UnixNano(), text))

	select {
	case rm := <-removed:
		require.Equal(t, spam.TS.UnixNano(), rm.TSNano)
	case <-time.After(60 * time.Second):
		t.Fatal("B never applied the admin's remove record")
	}
	require.False(t, feedHolds(b.mgr, id, spam), "the sender's own feed drops the leaf")
	require.False(t, feedHolds(a.mgr, id, spam), "the admin's feed drops the leaf")
	require.True(t, feedHolds(b.mgr, id, fine), "other messages stay")

	replay := &msgInbox{}
	a.mgr.SetMessageHandler(replay.deliver)
	a.mgr.ReplayHistory(id)
	waitInbox(t, replay, "the admin's replay", hasText("fine"))
	require.False(t, hasText("spam")(replay.snapshot()))

	// Restart B against the same store.
	require.NoError(t, b.mgr.Close())
	mgr2, err := NewManager(ManagerConfig{
		Store: b.store, DmsgC: b.dmsgC, MyPK: b.pk, MySK: b.sk,
		DataDir: filepath.Join(b.dir, "cxo"),
		Logger:  logging.MustGetLogger("group-mgr-B2"),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr2.Close() }) //nolint:errcheck
	require.NoError(t, mgr2.Resume())
	require.True(t, mgr2.MessageRemoved(id, b.pk, spam.TS, "spam"), "the record survives a restart")
	require.False(t, mgr2.MessageRemoved(id, b.pk, spam.TS, "fine"))
}
