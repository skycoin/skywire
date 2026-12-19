package group

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
)

func fileBody(name string) string {
	b, _ := json.Marshal(map[string]any{"skychat_file": map[string]any{"id": "f1", "name": name, "size": 10}}) //nolint:errcheck
	return string(b)
}

func TestPermissionsNeeded_Kinds(t *testing.T) {
	reply, _ := json.Marshal(map[string]any{"skychat_reply": map[string]any{"text": "see https://example.com"}})       //nolint:errcheck
	forward, _ := json.Marshal(map[string]any{"skychat_forward": map[string]any{"text": fileBody("voice-1712.weba")}}) //nolint:errcheck
	del, _ := json.Marshal(map[string]any{"skychat_delete": map[string]any{"to_ts_nano": 5}})                          //nolint:errcheck
	for _, tc := range []struct {
		text string
		want MemberPermissions
	}{
		{"hello", PermSendMessages},
		{"go to www.example.com", PermSendMessages | PermEmbedLinks},
		{string(reply), PermSendMessages | PermEmbedLinks},
		{fileBody("cat.JPG"), PermSendPhotos},
		{fileBody("loop.gif"), PermSendPhotos},
		{fileBody("clip.mp4"), PermSendVideos},
		{fileBody("video-1712.webm"), PermSendVideoMessages},
		{fileBody("video-sq-1712.webm"), PermSendVideoMessages},
		{fileBody("song.mp3"), PermSendMusic},
		{fileBody("voice-1712.weba"), PermSendVoiceMessages},
		{fileBody("report.pdf"), PermSendFiles},
		{string(forward), PermSendVoiceMessages},
		{string(del), 0},
		{`{"not":"skychat"}`, PermSendMessages},
	} {
		require.Equal(t, tc.want, PermissionsNeeded(tc.text), tc.text)
	}
}

// Each send toggle, switched off alone, drops exactly the kind it names
// and lets the rest through.
func TestPermissions_EachSendToggle(t *testing.T) {
	bodies := map[MemberPermissions]string{
		PermSendMessages:      "plain text",
		PermSendPhotos:        fileBody("a.png"),
		PermSendVideos:        fileBody("a.mp4"),
		PermSendVideoMessages: fileBody("video-1.webm"),
		PermSendMusic:         fileBody("a.flac"),
		PermSendVoiceMessages: fileBody("voice-1.weba"),
		PermSendFiles:         fileBody("a.zip"),
		PermEmbedLinks:        "https://example.com",
	}
	for off := range bodies {
		f := newRemoveFixture()
		s := f.session(t, f.readerPK, f.readerSK, f.record())
		since := time.Now().UTC().Add(-time.Hour)
		pp, pb := f.permissionsLeaf(t, f.adminSK, PermissionsDefault&^off, 0, since)
		s.onUpdate([]treestore.UpdateEvent{{Path: pp, Value: pb}}, f.adminPK)

		ts := since.Add(time.Minute)
		for perm, body := range bodies {
			ts = ts.Add(time.Second)
			p, b := f.messageLeaf(t, body, ts)
			f.delivered = nil
			s.onUpdate([]treestore.UpdateEvent{{Path: p, Value: b}}, f.senderPK)
			blocked := perm == off || (off == PermSendMessages && perm == PermEmbedLinks)
			if blocked {
				require.Empty(t, f.delivered, "with %#x off, %q must be dropped", uint32(off), body)
				_, mirrored := s.pub.Get(p)
				require.False(t, mirrored, "a dropped leaf is never mirrored")
			} else {
				require.Len(t, f.delivered, 1, "with %#x off, %q must pass", uint32(off), body)
			}
		}
	}
}

func TestPermissions_AdminsExemptAndForwardOnly(t *testing.T) {
	f := newRemoveFixture()
	s := f.session(t, f.readerPK, f.readerSK, f.record())
	since := time.Now().UTC().Add(-time.Hour)
	pp, pb := f.permissionsLeaf(t, f.adminSK, PermissionsDefault&^PermSendPhotos, 0, since)
	s.onUpdate([]treestore.UpdateEvent{{Path: pp, Value: pb}}, f.adminPK)

	before, bb := f.messageLeaf(t, fileBody("old.png"), since.Add(-time.Minute))
	s.onUpdate([]treestore.UpdateEvent{{Path: before, Value: bb}}, f.senderPK)
	require.Len(t, f.delivered, 1, "a photo sent before the rule stays")

	ts := since.Add(time.Minute)
	_, adminBody := makeSignedLeaf(t, f.adminPK, f.adminSK, fileBody("admin.png"), ts, 1)
	s.onUpdate([]treestore.UpdateEvent{{Path: messagePath(f.adminPK, ts, 1), Value: adminBody}}, f.adminPK)
	require.Len(t, f.delivered, 2, "admins are exempt")

	p, b := f.messageLeaf(t, fileBody("new.png"), ts.Add(time.Second))
	s.onUpdate([]treestore.UpdateEvent{{Path: p, Value: b}}, f.senderPK)
	require.Len(t, f.delivered, 2)
	require.Len(t, replayed(s), 2, "replay drops it too")
}

func TestPermissions_NonAdminRecordIgnoredAndNewestWins(t *testing.T) {
	f := newRemoveFixture()
	s := f.session(t, f.readerPK, f.readerSK, f.record())
	pp, pb := f.permissionsLeaf(t, f.senderSK, 0, 0, time.Now().Add(-time.Minute))
	s.onUpdate([]treestore.UpdateEvent{{Path: pp, Value: pb}}, f.adminPK)
	require.Equal(t, PermissionsDefault, s.cfg.Record.Permissions())

	newer, nb := f.permissionsLeaf(t, f.adminSK, PermSendMessages, 30, time.Now().Add(-time.Second))
	older, ob := f.permissionsLeaf(t, f.adminSK, 0, 0, time.Now().Add(-time.Minute))
	s.onUpdate([]treestore.UpdateEvent{{Path: newer, Value: nb}, {Path: older, Value: ob}}, f.adminPK)
	require.Equal(t, PermSendMessages, s.cfg.Record.Permissions())
	require.Equal(t, uint32(30), s.cfg.Record.SlowModeSec)
	require.ErrorIs(t, s.PublishPermissions(0, 0), ErrPermissionsNotAdmin)
}

func TestPermissions_ComposerRefuses(t *testing.T) {
	f := newRemoveFixture()
	s := f.session(t, f.senderPK, f.senderSK, f.record())
	pp, pb := f.permissionsLeaf(t, f.adminSK, PermSendMessages, 60, time.Now().Add(-time.Hour))
	s.onUpdate([]treestore.UpdateEvent{{Path: pp, Value: pb}}, f.adminPK)

	ok, why := s.CanPostText(fileBody("a.png"))
	require.False(t, ok)
	require.Contains(t, why, "photos")
	ok, _ = s.CanPostText("https://example.com")
	require.False(t, ok)

	require.NoError(t, s.Send("hello"))
	ok, why = s.CanPostText("again")
	require.False(t, ok)
	require.Contains(t, why, "slow mode")
	require.Positive(t, s.SlowModeWait())
	require.LessOrEqual(t, s.SlowModeWait(), time.Minute)
	limits := s.PostingLimits()
	require.False(t, limits.Permissions["photos"])
	require.Equal(t, uint32(60), limits.SlowModeSec)
	require.Positive(t, limits.SlowModeWaitMs)
}

// Slow mode keeps a member's first message in each window, and two readers
// that hold the same leaves agree whatever order they see them in.
func TestSlowMode_DeterministicAcrossReaders(t *testing.T) {
	f := newRemoveFixture()
	since := time.Now().UTC().Add(-time.Hour).Truncate(time.Minute)
	pp, pb := f.permissionsLeaf(t, f.adminSK, PermissionsDefault, 60, since)
	start := time.Unix(0, slowModeWindowStart(since.Add(2*time.Minute), 60)).UTC()
	p1, b1 := f.messageLeaf(t, "one", start.Add(time.Second))
	p2, b2 := f.messageLeaf(t, "two", start.Add(5*time.Second))
	p3, b3 := f.messageLeaf(t, "three", start.Add(61*time.Second))

	delivered := func(s *Session, events ...treestore.UpdateEvent) []string {
		f.delivered = nil
		for _, ev := range events {
			s.onUpdate([]treestore.UpdateEvent{ev}, f.senderPK)
		}
		var out []string
		for _, m := range f.delivered {
			out = append(out, m.Text)
		}
		return out
	}
	first := f.session(t, f.readerPK, f.readerSK, f.record())
	first.onUpdate([]treestore.UpdateEvent{{Path: pp, Value: pb}}, f.adminPK)
	got1 := delivered(first, treestore.UpdateEvent{Path: p1, Value: b1}, treestore.UpdateEvent{Path: p2, Value: b2}, treestore.UpdateEvent{Path: p3, Value: b3})

	// The second reader holds a feed with every leaf already (the sender's
	// own feed is written in order) and is told about them newest first.
	otherPK, otherSK := cipher.GenerateKeyPair()
	rec := f.record()
	rec.Members = append(rec.Members, otherPK)
	second := f.session(t, otherPK, otherSK, rec)
	second.onUpdate([]treestore.UpdateEvent{{Path: pp, Value: pb}}, f.adminPK)
	for _, l := range []struct {
		p string
		b []byte
	}{{p1, b1}, {p2, b2}, {p3, b3}} {
		require.NoError(t, second.pub.Put(l.p, l.b))
	}
	got2 := delivered(second, treestore.UpdateEvent{Path: p3, Value: b3}, treestore.UpdateEvent{Path: p2, Value: b2}, treestore.UpdateEvent{Path: p1, Value: b1})

	require.Equal(t, []string{"one", "three"}, got1)
	require.ElementsMatch(t, got1, got2)
}

func TestSlowMode_WindowStart(t *testing.T) {
	ts := time.Unix(125, 500).UTC()
	require.Equal(t, int64(120)*int64(time.Second), slowModeWindowStart(ts, 60))
	require.Equal(t, int64(120)*int64(time.Second), slowModeWindowStart(ts, 10))
	require.Equal(t, int64(0), slowModeWindowStart(ts, 3600))
	for _, v := range SlowModeIntervals[1:] {
		require.Zero(t, 86400%v, "every interval divides a day")
	}
	sec, err := ParseSlowMode("5m")
	require.NoError(t, err)
	require.Equal(t, uint32(300), sec)
	_, err = ParseSlowMode("7s")
	require.Error(t, err)
}

func TestPermissions_AddMembersAndChangeInfoToggles(t *testing.T) {
	f := newRemoveFixture()
	rec := f.record()
	require.False(t, rec.MemberMay(f.senderPK, PermAddMembers))
	require.False(t, rec.MemberMay(f.senderPK, PermChangeInfo))
	require.True(t, rec.MemberMay(f.adminPK, PermChangeInfo))

	s := f.session(t, f.readerPK, f.readerSK, rec)
	rename := func(sk cipher.SecKey, name string, at time.Time) {
		m := ModerationMutation{Op: ModOpGroupInfo, IssuedAt: at, GroupName: name}
		m.GroupID = uuid.MustParse(f.gid)
		require.NoError(t, SignMod(&m, sk))
		body, err := MarshalMod(m)
		require.NoError(t, err)
		s.onUpdate([]treestore.UpdateEvent{{Path: groupInfoPath, Value: body}}, f.adminPK)
	}
	rename(f.senderSK, "member name", time.Now().Add(-time.Minute))
	require.Empty(t, s.cfg.Record.Name, "a member may not rename by default")

	pp, pb := f.permissionsLeaf(t, f.adminSK, PermissionsDefault|PermChangeInfo|PermAddMembers, 0, time.Now().Add(-time.Hour))
	s.onUpdate([]treestore.UpdateEvent{{Path: pp, Value: pb}}, f.adminPK)
	rename(f.senderSK, "member name", time.Now().Add(-time.Minute))
	require.Equal(t, "member name", s.cfg.Record.Name)
	rename(f.adminSK, "stale", time.Now().Add(-2*time.Minute))
	require.Equal(t, "member name", s.cfg.Record.Name, "an older rename does not win")
	require.True(t, s.cfg.Record.MemberMay(f.senderPK, PermAddMembers))
}

func TestPermissions_SignatureBindsState(t *testing.T) {
	f := newRemoveFixture()
	_, body := f.permissionsLeaf(t, f.adminSK, PermSendMessages, 30, time.Now())
	m, err := UnmarshalMod(body)
	require.NoError(t, err)
	m.Permissions = PermissionsAll
	require.Error(t, VerifyMod(m))
	m.Permissions = PermSendMessages
	m.SlowModeSec = 0
	require.Error(t, VerifyMod(m))

	bad := ModerationMutation{GroupID: m.GroupID, Op: ModOpPermissions, IssuedAt: time.Now(), SlowModeSec: 7}
	require.ErrorIs(t, SignMod(&bad, f.adminSK), ErrGossipMissingFields)
	ban := ModerationMutation{GroupID: m.GroupID, Op: ModOpBan, PeerPK: f.senderPK, IssuedAt: time.Now(), SlowModeSec: 10}
	require.ErrorIs(t, SignMod(&ban, f.adminSK), ErrGossipMissingFields)
}
