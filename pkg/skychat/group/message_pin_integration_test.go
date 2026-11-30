package group

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
)

func liveSession(m *Manager, id string) *Session {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.sessions[id]
}

// Over dmsg: admin A pins B's message, B learns the pin from A's feed and
// still has it after a restart, and B, a member, cannot pin.
func TestMessagePinIntegration_AdminPinsMemberMessage(t *testing.T) {
	a, b := newGroupEnv(t)
	id := createAndJoin(t, a, b)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	require.NoError(t, b.mgr.SendToGroup(ctx, id, "pin me"))
	waitInbox(t, a.inbox, "B's message at the admin", hasText("pin me"))
	var msg Message
	for _, m := range a.inbox.snapshot() {
		if m.Text == "pin me" {
			msg = m
		}
	}
	require.ErrorIs(t, b.mgr.PinMessage(id, b.pk, msg.TS.UnixNano(), "pin me"), ErrPinNotPermitted)
	require.NoError(t, a.mgr.PinMessage(id, b.pk, msg.TS.UnixNano(), "pin me"))

	deadline := time.Now().Add(60 * time.Second)
	for len(liveSession(b.mgr, id).Pins()) == 0 {
		require.True(t, time.Now().Before(deadline), "B never applied the admin's pin")
		time.Sleep(200 * time.Millisecond)
	}
	pins, err := b.mgr.Pins(id)
	require.NoError(t, err)
	require.Len(t, pins, 1)
	require.Equal(t, "pin me", pins[0].Text)

	require.NoError(t, b.mgr.Close())
	mgr2, err := NewManager(ManagerConfig{
		Store: b.store, DmsgC: b.dmsgC, MyPK: b.pk, MySK: b.sk,
		DataDir: filepath.Join(b.dir, "cxo"),
		Logger:  logging.MustGetLogger("group-mgr-B2"),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr2.Close() }) //nolint:errcheck
	require.NoError(t, mgr2.Resume())
	pins, err = mgr2.Pins(id)
	require.NoError(t, err)
	require.Len(t, pins, 1, "the pin survives a restart")

	require.NoError(t, a.mgr.UnpinMessage(id, b.pk, msg.TS.UnixNano()))
	deadline = time.Now().Add(60 * time.Second)
	for len(liveSession(mgr2, id).Pins()) != 0 {
		require.True(t, time.Now().Before(deadline), "B never applied the unpin")
		time.Sleep(200 * time.Millisecond)
	}
}

// Over dmsg: admin A turns photos off and slow mode on. B's composer
// refuses both, and when B publishes anyway, as a patched client would, A
// drops what the rules forbid and does not republish it.
func TestPermissionsIntegration_ReadersDropDisallowed(t *testing.T) {
	a, b := newGroupEnv(t)
	id := createAndJoin(t, a, b)

	_, err := a.mgr.SetPermissions(id, PermissionsDefault&^PermSendPhotos, 3600)
	require.NoError(t, err)
	_, err = b.mgr.SetPermissions(id, PermissionsAll, 0)
	require.ErrorIs(t, err, ErrPermissionsNotAdmin)

	bs := liveSession(b.mgr, id)
	deadline := time.Now().Add(60 * time.Second)
	for bs.PostingLimits().SlowModeSec != 3600 {
		require.True(t, time.Now().Before(deadline), "B never applied the permissions")
		time.Sleep(200 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	require.ErrorIs(t, b.mgr.SendToGroup(ctx, id, fileBody("cat.png")), ErrPostNotPermitted)
	require.NoError(t, b.mgr.SendToGroup(ctx, id, "first"))
	require.ErrorIs(t, b.mgr.SendToGroup(ctx, id, "second"), ErrPostNotPermitted)

	// What a patched client could still publish on its own feed.
	now := time.Now().UTC()
	require.NoError(t, bs.publishAs(b.pk, "second", now.Add(time.Millisecond)))
	require.NoError(t, bs.publishAs(b.pk, fileBody("cat.png"), now.Add(2*time.Millisecond)))

	require.NoError(t, a.mgr.SendToGroup(ctx, id, fileBody("admin.png")))
	waitInbox(t, a.inbox, "B's first message", hasText("first"))
	time.Sleep(3 * time.Second)
	for _, m := range a.inbox.snapshot() {
		require.NotEqual(t, "second", m.Text, "slow mode drops the second message")
		require.NotEqual(t, fileBody("cat.png"), m.Text, "photos are off for members")
	}
	as := liveSession(a.mgr, id)
	held := 0
	as.messageLeafFind(as.pub.Walk, b.pk, now.Add(time.Millisecond).UnixNano(), func(string, string) { held++ })
	require.Zero(t, held, "the admin does not republish a dropped leaf")
	ok, _ := as.CanPostText(fileBody("x.png"))
	require.True(t, ok, "admins are exempt")
}
