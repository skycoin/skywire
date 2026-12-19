package group

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/logging"
)

// removeFixture is one group with a founder admin, a sender and the
// visor under test, which is a plain member that mirrors leaves.
type removeFixture struct {
	gid       string
	adminPK   cipher.PubKey
	adminSK   cipher.SecKey
	senderPK  cipher.PubKey
	senderSK  cipher.SecKey
	readerPK  cipher.PubKey
	readerSK  cipher.SecKey
	delivered []Message
	removed   []RemovedMessage
	modState  *ModState
}

func newRemoveFixture() *removeFixture {
	f := &removeFixture{gid: uuid.NewString()}
	f.adminPK, f.adminSK = cipher.GenerateKeyPair()
	f.senderPK, f.senderSK = cipher.GenerateKeyPair()
	f.readerPK, f.readerSK = cipher.GenerateKeyPair()
	return f
}

func (f *removeFixture) record() Record {
	return Record{
		ID:      f.gid,
		OwnerPK: f.adminPK,
		Admins:  []cipher.PubKey{f.adminPK},
		Members: []cipher.PubKey{f.adminPK, f.senderPK, f.readerPK},
		Kind:    KindPublic,
		Mode:    ModePublic,
	}
}

// session opens the visor under test as myPK, starting from rec.
func (f *removeFixture) session(t *testing.T, myPK cipher.PubKey, mySK cipher.SecKey, rec Record) *Session {
	t.Helper()
	s := &Session{
		cfg:     Config{MyPK: myPK, MySK: mySK, Record: rec},
		pub:     newInProcessPublisher(t, mySK),
		members: append([]cipher.PubKey(nil), rec.Members...),
		log:     logging.MustGetLogger("group.message-remove-test"),
		dedup:   newRecentSet(inboxDedupCap),
		handler: func(_ string, _ cipher.PubKey, m Message) { f.delivered = append(f.delivered, m) },
	}
	s.SetMessageRemovedHandler(func(rm RemovedMessage) { f.removed = append(f.removed, rm) })
	s.SetModChangeHandler(func(st ModState) { f.modState = &st })
	return s
}

func (f *removeFixture) removeLeaf(t *testing.T, issuerSK cipher.SecKey, tsNano int64, text string) (string, []byte) {
	t.Helper()
	m := ModerationMutation{
		GroupID:       uuid.MustParse(f.gid),
		Op:            ModOpMessageRemove,
		PeerPK:        f.senderPK,
		IssuedAt:      time.Now().UTC(),
		MessageTSNano: tsNano,
		MessageSHA256: MessageSHA256(text),
	}
	require.NoError(t, SignMod(&m, issuerSK))
	body, err := MarshalMod(m)
	require.NoError(t, err)
	return removalPath(f.senderPK, tsNano), body
}

func (f *removeFixture) messageLeaf(t *testing.T, text string, ts time.Time) (string, []byte) {
	t.Helper()
	_, body := makeSignedLeaf(t, f.senderPK, f.senderSK, text, ts, 1)
	return messagePath(f.senderPK, ts, 1), body
}

func replayed(s *Session) []Message {
	var out []Message
	s.ReplayHistoryThrough(func(_ string, _ cipher.PubKey, m Message) { out = append(out, m) }, 100)
	return out
}

func TestMessageRemove_RecordFromNonAdminIgnored(t *testing.T) {
	f := newRemoveFixture()
	s := f.session(t, f.readerPK, f.readerSK, f.record())
	ts := time.Now().UTC().Add(-time.Minute)
	path, body := f.messageLeaf(t, "spam", ts)
	s.onUpdate([]treestore.UpdateEvent{{Path: path, Value: body}}, f.senderPK)
	require.Len(t, f.delivered, 1)

	// The sender itself and the reader are members, not admins.
	for _, sk := range []cipher.SecKey{f.senderSK, f.readerSK} {
		rp, rb := f.removeLeaf(t, sk, ts.UnixNano(), "spam")
		s.onUpdate([]treestore.UpdateEvent{{Path: rp, Value: rb}}, f.adminPK)
	}
	require.Empty(t, f.removed)
	require.Empty(t, s.RemovedMessages())
	_, held := s.pub.Get(path)
	require.True(t, held, "a non-admin record must not prune the mirror")
	require.Len(t, replayed(s), 1)
}

func TestMessageRemove_AdminRecordRemovesDeliveredMessage(t *testing.T) {
	f := newRemoveFixture()
	s := f.session(t, f.readerPK, f.readerSK, f.record())
	ts := time.Now().UTC().Add(-time.Minute)
	path, body := f.messageLeaf(t, "spam", ts)
	keepPath, keepBody := f.messageLeaf(t, "fine", ts.Add(time.Second))
	s.onUpdate([]treestore.UpdateEvent{{Path: path, Value: body}, {Path: keepPath, Value: keepBody}}, f.senderPK)
	require.Len(t, f.delivered, 2, "the message is delivered before the record arrives")
	_, mirrored := s.pub.Get(path)
	require.True(t, mirrored, "a backfill peer mirrors the leaf")

	rp, rb := f.removeLeaf(t, f.adminSK, ts.UnixNano(), "spam")
	s.onUpdate([]treestore.UpdateEvent{{Path: rp, Value: rb}}, f.adminPK)

	require.Len(t, f.removed, 1, "the visor is told to drop its delivered copy")
	require.Equal(t, f.senderPK, f.removed[0].SenderPK)
	require.Equal(t, ts.UnixNano(), f.removed[0].TSNano)
	_, served := s.pub.Get(path)
	require.False(t, served, "backfill must stop serving the leaf")
	_, kept := s.pub.Get(keepPath)
	require.True(t, kept, "other messages stay")
	got, ok := s.pub.Get(rp)
	require.True(t, ok, "the record is mirrored so it spreads with the message")
	require.Equal(t, rb, got)

	msgs := replayed(s)
	require.Len(t, msgs, 1)
	require.Equal(t, "fine", msgs[0].Text)

	// The same leaf from another feed, e.g. the sender's own, is dropped
	// and not mirrored again.
	s.dedup = newRecentSet(inboxDedupCap)
	f.delivered = nil
	s.onUpdate([]treestore.UpdateEvent{{Path: path, Value: body}}, f.senderPK)
	require.Empty(t, f.delivered)
	_, served = s.pub.Get(path)
	require.False(t, served)

	// After a restart the persisted record still drops the leaf.
	require.NotNil(t, f.modState)
	rec := f.record()
	f.modState.applyTo(&rec)
	f.delivered = nil
	restarted := f.session(t, f.readerPK, f.readerSK, rec)
	restarted.onUpdate([]treestore.UpdateEvent{{Path: path, Value: body}, {Path: keepPath, Value: keepBody}}, f.senderPK)
	require.Len(t, f.delivered, 1)
	require.Equal(t, "fine", f.delivered[0].Text)
}

func TestMessageRemove_PrivateGroupMatchesPlaintext(t *testing.T) {
	f := newRemoveFixture()
	rec := f.record()
	rec.Kind, rec.Mode = KindPrivate, ModePrivate
	rec.AESKey = make([]byte, 32)
	s := f.session(t, f.readerPK, f.readerSK, rec)
	ts := time.Now().UTC().Add(-time.Minute)
	ct, nonce, err := Encrypt(rec.AESKey, []byte("secret spam"))
	require.NoError(t, err)
	msg := Message{SenderPK: f.senderPK, Ciphertext: ct, Nonce: nonce, TS: ts}
	require.NoError(t, SignMessage(&msg, f.senderSK))
	body, err := json.Marshal(msg)
	require.NoError(t, err)
	path := messagePath(f.senderPK, ts, 1)
	s.onUpdate([]treestore.UpdateEvent{{Path: path, Value: body}}, f.senderPK)
	require.Len(t, f.delivered, 1)

	text, ok := s.MessageText(f.senderPK, ts.UnixNano())
	require.True(t, ok)
	require.Equal(t, "secret spam", text)

	rp, rb := f.removeLeaf(t, f.adminSK, ts.UnixNano(), "secret spam")
	sealed, err := s.sealGossipBody(rb)
	require.NoError(t, err)
	s.onUpdate([]treestore.UpdateEvent{{Path: rp, Value: sealed}}, f.adminPK)
	require.Len(t, f.removed, 1)
	_, served := s.pub.Get(path)
	require.False(t, served)
	require.Empty(t, replayed(s))
}

func TestMessageRemove_DifferentBodyHashDoesNothing(t *testing.T) {
	f := newRemoveFixture()
	s := f.session(t, f.readerPK, f.readerSK, f.record())
	ts := time.Now().UTC().Add(-time.Minute)
	path, body := f.messageLeaf(t, "the real text", ts)
	s.onUpdate([]treestore.UpdateEvent{{Path: path, Value: body}}, f.senderPK)

	rp, rb := f.removeLeaf(t, f.adminSK, ts.UnixNano(), "some other text")
	s.onUpdate([]treestore.UpdateEvent{{Path: rp, Value: rb}}, f.adminPK)
	require.Len(t, s.RemovedMessages(), 1, "the record is valid and kept")

	_, held := s.pub.Get(path)
	require.True(t, held, "a record for another body must not prune the leaf")
	require.Len(t, replayed(s), 1)
	s.dedup = newRecentSet(inboxDedupCap)
	f.delivered = nil
	s.onUpdate([]treestore.UpdateEvent{{Path: path, Value: body}}, f.senderPK)
	require.Len(t, f.delivered, 1)
}

func TestMessageRemove_AdminStopsRepublishing(t *testing.T) {
	f := newRemoveFixture()
	s := f.session(t, f.adminPK, f.adminSK, f.record())
	ts := time.Now().UTC().Add(-time.Minute)
	path, body := f.messageLeaf(t, "spam", ts)
	s.onUpdate([]treestore.UpdateEvent{{Path: path, Value: body}}, f.senderPK)
	_, republished := s.pub.Get(path)
	require.True(t, republished)

	require.NoError(t, s.PublishMessageRemove(f.senderPK, ts.UnixNano(), MessageSHA256("spam")))
	_, republished = s.pub.Get(path)
	require.False(t, republished, "the aggregator deletes the leaf from its feed")
	_, ok := s.pub.Get(removalPath(f.senderPK, ts.UnixNano()))
	require.True(t, ok, "the record is on the admin's feed")
	require.Len(t, f.removed, 1)

	s.dedup = newRecentSet(inboxDedupCap)
	s.onUpdate([]treestore.UpdateEvent{{Path: path, Value: body}}, f.senderPK)
	_, republished = s.pub.Get(path)
	require.False(t, republished, "the aggregator never republishes it")
}

func TestMessageRemove_FounderMessageNeedsFounder(t *testing.T) {
	f := newRemoveFixture()
	promotedPK, promotedSK := cipher.GenerateKeyPair()
	rec := f.record()
	rec.Admins = append(rec.Admins, promotedPK)
	rec.Members = append(rec.Members, promotedPK)
	s := f.session(t, promotedPK, promotedSK, rec)
	err := s.PublishMessageRemove(f.adminPK, time.Now().UnixNano(), MessageSHA256("x"))
	require.ErrorIs(t, err, ErrMessageRemoveFounder)

	reader := f.session(t, f.readerPK, f.readerSK, rec)
	f.senderPK = f.adminPK
	rp, rb := f.removeLeaf(t, promotedSK, time.Now().UnixNano(), "x")
	reader.onUpdate([]treestore.UpdateEvent{{Path: rp, Value: rb}}, f.adminPK)
	require.Empty(t, reader.RemovedMessages())
}

func TestMessageRemove_NonAdminCannotPublish(t *testing.T) {
	f := newRemoveFixture()
	s := f.session(t, f.readerPK, f.readerSK, f.record())
	err := s.PublishMessageRemove(f.senderPK, time.Now().UnixNano(), MessageSHA256("x"))
	require.ErrorIs(t, err, ErrMessageRemoveNotAdmin)
}

func TestMessageRemove_SignatureBindsTarget(t *testing.T) {
	f := newRemoveFixture()
	_, body := f.removeLeaf(t, f.adminSK, 42, "spam")
	m, err := UnmarshalMod(body)
	require.NoError(t, err)

	retarget := m
	retarget.MessageTSNano = 43
	require.Error(t, VerifyMod(retarget))
	retarget = m
	retarget.MessageSHA256 = MessageSHA256("other")
	require.Error(t, VerifyMod(retarget))

	// The target fields are only legal on the remove op.
	ban := ModerationMutation{GroupID: m.GroupID, Op: ModOpBan, PeerPK: f.senderPK, IssuedAt: time.Now(), MessageTSNano: 42}
	require.ErrorIs(t, SignMod(&ban, f.adminSK), ErrGossipMissingFields)
}

func TestMessageRemove_PersistsInStore(t *testing.T) {
	_, sk := cipher.GenerateKeyPair()
	dbPath := filepath.Join(t.TempDir(), "groups.db")
	st, err := OpenStore(dbPath, sk)
	require.NoError(t, err)
	f := newRemoveFixture()
	rec := f.record()
	require.NoError(t, st.Put(rec))
	rm := RemovedMessage{SenderPK: f.senderPK, TSNano: 7, SHA256: MessageSHA256("spam"), RemovedBy: f.adminPK}
	require.NoError(t, st.SetModeration(rec.ID, ModState{RemovedMessages: []RemovedMessage{rm}}))
	require.NoError(t, st.Close())

	st, err = OpenStore(dbPath, sk)
	require.NoError(t, err)
	defer st.Close() //nolint:errcheck
	got, ok, err := st.Get(rec.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, got.MessageRemoved(f.senderPK, time.Unix(0, 7), "spam"))
	require.False(t, got.MessageRemoved(f.senderPK, time.Unix(0, 7), "not spam"))
}
