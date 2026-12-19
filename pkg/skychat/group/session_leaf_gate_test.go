// Package group pkg/skychat/group/session_leaf_gate_test.go c3-app-chat
//
// Coverage for the inbound leaf-signature gate in applyUpdates: an
// unsigned leaf is accepted only when the feed it arrived on belongs
// to the sender it names — the feed owner's key signs that feed's
// roots, so a self-named unsigned leaf is the owner's own pre-signing
// history. An unsigned leaf naming anyone else, from any other feed,
// lets a group member post as another member or as an admin past mute
// and posting permissions (security review of mobile 0.0.16, finding
// 1) and must be rejected.
package group

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/logging"
)

// leafGateSession builds a public-group session for a reader with a
// capturing handler and no publisher, so applyUpdates can be driven
// directly with leaves attributed to any source feed.
func leafGateSession(t *testing.T, members ...cipher.PubKey) (*Session, *sendCapture) {
	t.Helper()
	pk, sk := cipher.GenerateKeyPair()
	cap := &sendCapture{}
	s := &Session{
		cfg: Config{
			MyPK: pk, MySK: sk,
			Record: Record{
				ID: uuid.NewString(), OwnerPK: pk, Mode: ModePublic,
				Role: RoleOwner, Members: members,
			},
		},
		dedup:   newRecentSet(inboxDedupCap),
		log:     logging.MustGetLogger("group.leaf-gate-test"),
		members: members,
	}
	s.SetMessageHandler(cap.deliver)
	return s, cap
}

// unsignedLeaf marshals a Message with the Signature left zero, the
// shape a pre-signing publisher (or a forger) puts on its feed.
func unsignedLeaf(t *testing.T, sender cipher.PubKey, ts time.Time, text string) treestore.UpdateEvent {
	t.Helper()
	m := Message{SenderPK: sender, TS: ts, Text: text}
	body, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal leaf: %v", err)
	}
	return treestore.UpdateEvent{Path: messagePath(sender, ts, 1), Value: body}
}

// signedLeaf marshals a Message signed by sec. tamper flips a byte of
// the text after signing so the signature no longer binds.
func signedLeaf(t *testing.T, senderPK cipher.PubKey, sec cipher.SecKey, ts time.Time, text string, tamper bool) treestore.UpdateEvent {
	t.Helper()
	m := Message{SenderPK: senderPK, TS: ts, Text: text}
	if err := SignMessage(&m, sec); err != nil {
		t.Fatalf("sign leaf: %v", err)
	}
	if tamper {
		m.Text = text + " tampered"
	}
	body, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal leaf: %v", err)
	}
	return treestore.UpdateEvent{Path: messagePath(senderPK, ts, 1), Value: body}
}

func TestLeafGate_UnsignedFromPeerFeedRejected(t *testing.T) {
	owner, _ := cipher.GenerateKeyPair()
	attackerPK, _ := cipher.GenerateKeyPair()
	s, cap := leafGateSession(t, owner, attackerPK)

	// The attacker publishes an unsigned leaf on its own feed naming
	// the group's owner (an admin) as the sender.
	ts := time.Unix(1700000000, 0).UTC()
	ev := unsignedLeaf(t, owner, ts, "posted as the admin, signed by nobody")
	s.applyUpdates([]treestore.UpdateEvent{ev}, false, attackerPK)

	if msgs := cap.all(); len(msgs) != 0 {
		t.Fatalf("unsigned leaf naming the owner must be rejected from a peer feed, got %+v", msgs)
	}
}

func TestLeafGate_UnsignedOwnerLeafOnOwnerFeedAccepted(t *testing.T) {
	owner, _ := cipher.GenerateKeyPair()
	member, _ := cipher.GenerateKeyPair()
	s, cap := leafGateSession(t, owner, member)

	ts := time.Unix(1700000001, 0).UTC()
	ev := unsignedLeaf(t, owner, ts, "owner's pre-signing history")
	s.applyUpdates([]treestore.UpdateEvent{ev}, false, owner)

	msgs := cap.all()
	if len(msgs) != 1 || msgs[0].Text != "owner's pre-signing history" || msgs[0].SenderPK != owner {
		t.Fatalf("unsigned owner leaf on the owner feed must be delivered, got %+v", msgs)
	}
}

func TestLeafGate_UnsignedMemberLeafOnOwnFeedAccepted(t *testing.T) {
	owner, _ := cipher.GenerateKeyPair()
	member, _ := cipher.GenerateKeyPair()
	s, cap := leafGateSession(t, owner, member)

	ts := time.Unix(1700000002, 0).UTC()
	ev := unsignedLeaf(t, member, ts, "member's pre-signing history")
	s.applyUpdates([]treestore.UpdateEvent{ev}, false, member)

	msgs := cap.all()
	if len(msgs) != 1 || msgs[0].SenderPK != member {
		t.Fatalf("unsigned leaf naming the feed's own owner must be delivered, got %+v", msgs)
	}
}

func TestLeafGate_UnsignedLeafNamingMemberFromOtherFeedRejected(t *testing.T) {
	owner, _ := cipher.GenerateKeyPair()
	member, _ := cipher.GenerateKeyPair()
	s, cap := leafGateSession(t, owner, member)

	// A copy of the member's unsigned leaf read back from the owner's
	// feed (e.g. a pre-fix mirror): the named sender is not the owner
	// of the feed it arrived on, so the reader cannot attribute it.
	ts := time.Unix(1700000003, 0).UTC()
	ev := unsignedLeaf(t, member, ts, "member history via another feed")
	s.applyUpdates([]treestore.UpdateEvent{ev}, false, owner)

	if msgs := cap.all(); len(msgs) != 0 {
		t.Fatalf("unsigned leaf naming a member must be rejected from another member's feed, got %+v", msgs)
	}
}

func TestLeafGate_SignedLeafStillVerifies(t *testing.T) {
	owner, _ := cipher.GenerateKeyPair()
	memberPK, memberSK := cipher.GenerateKeyPair()
	s, cap := leafGateSession(t, owner, memberPK)

	// A properly signed leaf republished verbatim on another member's
	// feed verifies against the original author and is delivered.
	ts := time.Unix(1700000004, 0).UTC()
	good := signedLeaf(t, memberPK, memberSK, ts, "signed by the member", false)
	s.applyUpdates([]treestore.UpdateEvent{good}, false, owner)
	msgs := cap.all()
	if len(msgs) != 1 || msgs[0].SenderPK != memberPK || msgs[0].Text != "signed by the member" {
		t.Fatalf("signed leaf must be delivered from any feed, got %+v", msgs)
	}

	// The same leaf with a body that no longer matches the signature
	// is rejected.
	cap.mu.Lock()
	cap.msgs = nil
	cap.mu.Unlock()
	bad := signedLeaf(t, memberPK, memberSK, ts.Add(time.Second), "signed by the member", true)
	s.applyUpdates([]treestore.UpdateEvent{bad}, false, owner)
	if msgs := cap.all(); len(msgs) != 0 {
		t.Fatalf("tampered signed leaf must be rejected, got %+v", msgs)
	}
}
