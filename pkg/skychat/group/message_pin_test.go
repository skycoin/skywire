package group

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
)

func (f *removeFixture) pinLeaf(t *testing.T, issuerSK cipher.SecKey, sender cipher.PubKey, tsNano int64, text string, pin bool, at time.Time) (string, []byte) {
	t.Helper()
	op := ModOpMessagePin
	if !pin {
		op = ModOpMessageUnpin
	}
	m := ModerationMutation{
		GroupID:       uuid.MustParse(f.gid),
		Op:            op,
		PeerPK:        sender,
		IssuedAt:      at.UTC(),
		MessageTSNano: tsNano,
		MessageSHA256: MessageSHA256(text),
	}
	require.NoError(t, SignMod(&m, issuerSK))
	body, err := MarshalMod(m)
	require.NoError(t, err)
	return pinPath(sender, tsNano), body
}

func (f *removeFixture) permissionsLeaf(t *testing.T, issuerSK cipher.SecKey, perms MemberPermissions, slowSec uint32, at time.Time) (string, []byte) {
	t.Helper()
	m := ModerationMutation{
		GroupID:     uuid.MustParse(f.gid),
		Op:          ModOpPermissions,
		IssuedAt:    at.UTC(),
		Permissions: perms,
		SlowModeSec: slowSec,
	}
	require.NoError(t, SignMod(&m, issuerSK))
	body, err := MarshalMod(m)
	require.NoError(t, err)
	return permissionsPath, body
}

func TestMessagePin_FromNonAdminIgnored(t *testing.T) {
	f := newRemoveFixture()
	s := f.session(t, f.readerPK, f.readerSK, f.record())
	ts := time.Now().UTC().Add(-time.Minute)
	for _, sk := range []cipher.SecKey{f.senderSK, f.readerSK} {
		p, b := f.pinLeaf(t, sk, f.senderPK, ts.UnixNano(), "hello", true, time.Now())
		s.onUpdate([]treestore.UpdateEvent{{Path: p, Value: b}}, f.adminPK)
	}
	require.Empty(t, s.Pins())
	require.ErrorIs(t, s.PublishPin(f.senderPK, ts.UnixNano(), MessageSHA256("hello"), true), ErrPinNotPermitted)
}

func TestMessagePin_PinUnpinAndRestart(t *testing.T) {
	f := newRemoveFixture()
	s := f.session(t, f.readerPK, f.readerSK, f.record())
	base := time.Now().UTC().Add(-time.Hour)
	t1, t2 := base, base.Add(time.Minute)

	p1, b1 := f.pinLeaf(t, f.adminSK, f.senderPK, t1.UnixNano(), "first", true, base.Add(10*time.Minute))
	p2, b2 := f.pinLeaf(t, f.adminSK, f.senderPK, t2.UnixNano(), "second", true, base.Add(20*time.Minute))
	s.onUpdate([]treestore.UpdateEvent{{Path: p1, Value: b1}, {Path: p2, Value: b2}}, f.adminPK)
	pins := s.Pins()
	require.Len(t, pins, 2)
	require.Equal(t, t2.UnixNano(), pins[0].TSNano, "newest pin first")
	require.Equal(t, f.adminPK, pins[0].By)
	got, ok := s.pub.Get(p1)
	require.True(t, ok, "a pin record is mirrored so it spreads")
	require.Equal(t, b1, got)

	u1, ub1 := f.pinLeaf(t, f.adminSK, f.senderPK, t1.UnixNano(), "first", false, base.Add(30*time.Minute))
	s.onUpdate([]treestore.UpdateEvent{{Path: u1, Value: ub1}}, f.adminPK)
	require.Len(t, s.Pins(), 1)

	// The old pin arriving again must not undo the newer unpin.
	s.onUpdate([]treestore.UpdateEvent{{Path: p1, Value: b1}}, f.adminPK)
	require.Len(t, s.Pins(), 1)
	require.Equal(t, t2.UnixNano(), s.Pins()[0].TSNano)

	// The persisted snapshot carries the pins across a restart.
	require.NotNil(t, f.modState)
	rec := f.record()
	f.modState.applyTo(&rec)
	restarted := f.session(t, f.readerPK, f.readerSK, rec)
	require.Equal(t, s.Pins(), restarted.Pins())
}

func TestMessagePin_PersistsInStore(t *testing.T) {
	_, sk := cipher.GenerateKeyPair()
	dbPath := filepath.Join(t.TempDir(), "groups.db")
	st, err := OpenStore(dbPath, sk)
	require.NoError(t, err)
	f := newRemoveFixture()
	rec := f.record()
	require.NoError(t, st.Put(rec))
	pin := PinnedMessage{SenderPK: f.senderPK, TSNano: 7, SHA256: MessageSHA256("x"), At: time.Now().UTC(), By: f.adminPK}
	require.NoError(t, st.SetModeration(rec.ID, ModState{PinnedMessages: []PinnedMessage{pin}}))
	require.NoError(t, st.Close())

	st, err = OpenStore(dbPath, sk)
	require.NoError(t, err)
	defer st.Close() //nolint:errcheck
	got, ok, err := st.Get(rec.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, got.Pins(), 1)
	require.Equal(t, int64(7), got.Pins()[0].TSNano)
}

func TestMessagePin_MemberMayPinWhenGranted(t *testing.T) {
	f := newRemoveFixture()
	s := f.session(t, f.readerPK, f.readerSK, f.record())
	pp, pb := f.permissionsLeaf(t, f.adminSK, PermissionsDefault|PermPinMessages, 0, time.Now().Add(-time.Minute))
	s.onUpdate([]treestore.UpdateEvent{{Path: pp, Value: pb}}, f.adminPK)

	ts := time.Now().UTC().Add(-time.Minute)
	p, b := f.pinLeaf(t, f.senderSK, f.senderPK, ts.UnixNano(), "hello", true, time.Now())
	s.onUpdate([]treestore.UpdateEvent{{Path: p, Value: b}}, f.adminPK)
	require.Len(t, s.Pins(), 1)
	require.NoError(t, s.PublishPin(f.senderPK, ts.UnixNano(), MessageSHA256("hello"), false))
	require.Empty(t, s.Pins())
}

func TestMessagePin_FounderPinNeedsFounderToUnpin(t *testing.T) {
	f := newRemoveFixture()
	promotedPK, promotedSK := cipher.GenerateKeyPair()
	rec := f.record()
	rec.Admins = append(rec.Admins, promotedPK)
	rec.Members = append(rec.Members, promotedPK)
	s := f.session(t, f.readerPK, f.readerSK, rec)
	ts := time.Now().UTC().Add(-time.Minute)

	p, b := f.pinLeaf(t, f.adminSK, f.senderPK, ts.UnixNano(), "hello", true, time.Now().Add(-time.Second))
	s.onUpdate([]treestore.UpdateEvent{{Path: p, Value: b}}, f.adminPK)
	u, ub := f.pinLeaf(t, promotedSK, f.senderPK, ts.UnixNano(), "hello", false, time.Now())
	s.onUpdate([]treestore.UpdateEvent{{Path: u, Value: ub}}, f.adminPK)
	require.Len(t, s.Pins(), 1, "a promoted admin cannot unpin the founder's pin")

	promoted := f.session(t, promotedPK, promotedSK, s.cfg.Record)
	require.ErrorIs(t, promoted.PublishPin(f.senderPK, ts.UnixNano(), MessageSHA256("hello"), false), ErrPinFounder)
}

func TestMessagePin_CapShowsNewest(t *testing.T) {
	var list []PinnedMessage
	owner, _ := cipher.GenerateKeyPair()
	sender, _ := cipher.GenerateKeyPair()
	base := time.Now().UTC()
	for i := range PinnedMessagesCap + 5 {
		list, _ = pinsMerge(list, PinnedMessage{SenderPK: sender, TSNano: int64(i + 1), SHA256: MessageSHA256("x"), At: base.Add(time.Duration(i) * time.Second)}, owner)
	}
	r := Record{PinnedMessages: list}
	pins := r.Pins()
	require.Len(t, pins, PinnedMessagesCap)
	require.Equal(t, int64(PinnedMessagesCap+5), pins[0].TSNano)
}

func TestMessagePin_SignatureBindsTarget(t *testing.T) {
	f := newRemoveFixture()
	_, body := f.pinLeaf(t, f.adminSK, f.senderPK, 42, "hello", true, time.Now())
	m, err := UnmarshalMod(body)
	require.NoError(t, err)
	m.MessageTSNano = 43
	require.Error(t, VerifyMod(m))
	m.MessageTSNano = 42
	m.Op = ModOpMessageUnpin
	require.Error(t, VerifyMod(m), "a pin cannot be replayed as an unpin")
}
