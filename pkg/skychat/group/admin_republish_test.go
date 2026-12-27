// Tests that onUpdate republishes verified leaves verbatim onto the admin's feed, and only
// when it should (admin, not own message, not heartbeat, good signature).
package group

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/logging"
)

// adminSessionFixture builds an admin-owned Session with a real in-memory publisher, a
// dedup set and a no-op handler so onUpdate does not crash on a nil one.
func adminSessionFixture(t *testing.T) *Session {
	t.Helper()
	pk, sk := cipher.GenerateKeyPair()
	pub := newInProcessPublisher(t, sk)
	return &Session{
		cfg: Config{
			MyPK: pk,
			MySK: sk,
			Record: Record{
				ID:      uuid.NewString(),
				OwnerPK: pk, // founder is automatically admin
			},
		},
		pub:     pub,
		log:     logging.MustGetLogger("group.admin-republish-test"),
		dedup:   newRecentSet(inboxDedupCap),
		handler: func(_ string, _ cipher.PubKey, _ Message) {}, // no-op
	}
}

// nonAdminSessionFixture builds a Session whose MyPK is not an admin, to check that the
// republish branch is gated.
func nonAdminSessionFixture(t *testing.T) *Session {
	t.Helper()
	pk, sk := cipher.GenerateKeyPair()
	ownerPK, _ := cipher.GenerateKeyPair()
	pub := newInProcessPublisher(t, sk)
	return &Session{
		cfg: Config{
			MyPK: pk,
			MySK: sk,
			Record: Record{
				ID:      uuid.NewString(),
				OwnerPK: ownerPK, // someone else owns the group
				// Admins defaulted empty; pk is just a member.
			},
		},
		pub:     pub,
		log:     logging.MustGetLogger("group.admin-republish-test-nonadmin"),
		dedup:   newRecentSet(inboxDedupCap),
		handler: func(_ string, _ cipher.PubKey, _ Message) {}, // no-op
	}
}

// makeSignedLeaf builds a message signed by senderSk and returns the path and body of an
// UpdateEvent as an admin would see it from the sender's feed.
func makeSignedLeaf(t *testing.T, senderPK cipher.PubKey, senderSK cipher.SecKey, text string, ts time.Time, seq uint64) (string, []byte) {
	t.Helper()
	msg := Message{SenderPK: senderPK, Text: text, TS: ts}
	if err := SignMessage(&msg, senderSK); err != nil {
		t.Fatalf("SignMessage: %v", err)
	}
	body, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	path := fmt.Sprintf("%s/%s/%d/%d", MessagePathPrefix, senderPK.Hex(), ts.UnixNano(), seq)
	return path, body
}

func TestAdminRepublishesVerifiedLeafVerbatim(t *testing.T) {
	s := adminSessionFixture(t)
	senderPK, senderSK := cipher.GenerateKeyPair()
	ts := time.Unix(1700000000, 0).UTC()
	path, body := makeSignedLeaf(t, senderPK, senderSK, "hello from peer", ts, 7)

	s.onUpdate([]treestore.UpdateEvent{{Path: path, Value: body}}, senderPK)

	got := pubReadable(t, s.pub, path)
	if string(got) != string(body) {
		t.Errorf("admin republish wrote different bytes:\n  want %q\n  got  %q", body, got)
	}
}

// TestAdminRepublishPreservesCiphertext checks that the admin republishes ev.Value
// verbatim, since re-marshaling a decrypted message would leak the plaintext.
func TestAdminRepublishPreservesCiphertext(t *testing.T) {
	s := adminSessionFixture(t)
	// Switch the fixture's mode to private with a key so the decrypt
	// branch actually runs.
	s.cfg.Record.Mode = ModePrivate
	s.cfg.Record.AESKey = make([]byte, 32)
	for i := range s.cfg.Record.AESKey {
		s.cfg.Record.AESKey[i] = byte(i)
	}

	senderPK, senderSK := cipher.GenerateKeyPair()
	plaintext := "secret message"
	ct, nonce, err := Encrypt(s.cfg.Record.AESKey, []byte(plaintext))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	ts := time.Unix(1700000000, 0).UTC()
	msg := Message{SenderPK: senderPK, Ciphertext: ct, Nonce: nonce, TS: ts}
	if err := SignMessage(&msg, senderSK); err != nil {
		t.Fatalf("SignMessage: %v", err)
	}
	body, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	path := fmt.Sprintf("%s/%s/%d/%d", MessagePathPrefix, senderPK.Hex(), ts.UnixNano(), 1)

	s.onUpdate([]treestore.UpdateEvent{{Path: path, Value: body}}, senderPK)

	got := pubReadable(t, s.pub, path)
	if string(got) != string(body) {
		t.Fatalf("admin republish did not write verbatim bytes")
	}
	// Decode what we wrote and confirm it still carries the original
	// ciphertext, not the post-decrypt plaintext.
	var roundtrip Message
	if err := json.Unmarshal(got, &roundtrip); err != nil {
		t.Fatalf("roundtrip Unmarshal: %v", err)
	}
	if string(roundtrip.Ciphertext) == "" || roundtrip.Text == plaintext {
		t.Errorf("admin republish leaked plaintext: text=%q ct_len=%d", roundtrip.Text, len(roundtrip.Ciphertext))
	}
}

// A plain member mirrors by default so the room is served with no admin online. It stops
// when admins turn peer backfill off or this visor opts out of the fanout.
func TestNonAdminMirrorsUnlessBackfillIsOff(t *testing.T) {
	senderPK, senderSK := cipher.GenerateKeyPair()
	ts := time.Unix(1700000000, 0).UTC()

	t.Run("default_mirrors", func(t *testing.T) {
		s := nonAdminSessionFixture(t)
		path, body := makeSignedLeaf(t, senderPK, senderSK, "hi", ts, 1)
		s.onUpdate([]treestore.UpdateEvent{{Path: path, Value: body}}, senderPK)
		got, ok := s.pub.Get(path)
		if !ok {
			t.Fatal("a plain member did not mirror the leaf onto its own feed")
		}
		if string(got) != string(body) {
			t.Error("the mirror is not byte-identical to the original leaf")
		}
	})

	t.Run("group_disabled", func(t *testing.T) {
		s := nonAdminSessionFixture(t)
		s.cfg.Record.PeerBackfillDisabled = true
		path, body := makeSignedLeaf(t, senderPK, senderSK, "hi", ts, 2)
		s.onUpdate([]treestore.UpdateEvent{{Path: path, Value: body}}, senderPK)
		if _, ok := s.pub.Get(path); ok {
			t.Error("a member mirrored despite the group disabling peer backfill")
		}
	})

	t.Run("visor_opted_out", func(t *testing.T) {
		s := nonAdminSessionFixture(t)
		s.cfg.PeerFanout = -1
		path, body := makeSignedLeaf(t, senderPK, senderSK, "hi", ts, 3)
		s.onUpdate([]treestore.UpdateEvent{{Path: path, Value: body}}, senderPK)
		if _, ok := s.pub.Get(path); ok {
			t.Error("a member that follows nobody still mirrored")
		}
	})
}

func TestAdminSkipsOwnMessage(t *testing.T) {
	s := adminSessionFixture(t)
	// An own message (SenderPK == MyPK) must not be republished onto s.pub.
	ts := time.Unix(1700000000, 0).UTC()
	path, body := makeSignedLeaf(t, s.cfg.MyPK, s.cfg.MySK, "from me", ts, 99)

	s.onUpdate([]treestore.UpdateEvent{{Path: path, Value: body}}, s.cfg.MyPK)

	if _, ok := s.pub.Get(path); ok {
		t.Errorf("admin republished its own message (the SenderPK==MyPK gate failed)")
	}
}

func TestAdminSkipsHeartbeat(t *testing.T) {
	s := adminSessionFixture(t)
	senderPK, senderSK := cipher.GenerateKeyPair()
	ts := time.Unix(1700000000, 0).UTC()
	path, body := makeSignedLeaf(t, senderPK, senderSK, HeartbeatMarker, ts, 1)

	s.onUpdate([]treestore.UpdateEvent{{Path: path, Value: body}}, senderPK)

	if _, ok := s.pub.Get(path); ok {
		t.Errorf("admin republished a heartbeat (the Heartbeat gate failed)")
	}
}

func TestAdminSkipsBadSignature(t *testing.T) {
	s := adminSessionFixture(t)
	senderPK, senderSK := cipher.GenerateKeyPair()
	ts := time.Unix(1700000000, 0).UTC()
	msg := Message{SenderPK: senderPK, Text: "honest", TS: ts}
	if err := SignMessage(&msg, senderSK); err != nil {
		t.Fatalf("SignMessage: %v", err)
	}
	// Tamper: flip a byte in the text after signing. VerifyMessage
	// must now reject; admin republish must NOT fire.
	msg.Text = "tampered"
	body, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	path := fmt.Sprintf("%s/%s/%d/%d", MessagePathPrefix, senderPK.Hex(), ts.UnixNano(), 1)

	s.onUpdate([]treestore.UpdateEvent{{Path: path, Value: body}}, senderPK)

	if _, ok := s.pub.Get(path); ok {
		t.Errorf("admin republished a leaf whose signature failed verification")
	}
}

// TestAdminDedupSuppressesSecondRepublish checks that the same leaf seen twice is put once,
// so N peers do not cause N writes or cross-admin ping-pong.
func TestAdminDedupSuppressesSecondRepublish(t *testing.T) {
	s := adminSessionFixture(t)
	senderPK, senderSK := cipher.GenerateKeyPair()
	ts := time.Unix(1700000000, 0).UTC()
	path, body := makeSignedLeaf(t, senderPK, senderSK, "once", ts, 1)

	s.onUpdate([]treestore.UpdateEvent{{Path: path, Value: body}}, senderPK)
	got := pubReadable(t, s.pub, path)
	if string(got) != string(body) {
		t.Fatalf("first observation should have republished verbatim")
	}

	// Identical content hides a second Put from pub.Get, so check that dedup.Add of the same
	// key returns false, which the loop relies on.
	if s.dedup.Add(dedupKey(path)) {
		t.Errorf("dedup set should suppress second add of the same canonical key")
	}
}
