// Package call pkg/skychat/call/busy_test.go c3-app-chat
package call

import (
	"context"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// TestSecondCallerHearsBusy: while one call rings, a call from someone else is
// answered busy and never rings. The first caller calling again still rings.
func TestSecondCallerHearsBusy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pkA, _ := cipher.GenerateKeyPair()
	pkC, _ := cipher.GenerateKeyPair()
	pkB, _ := cipher.GenerateKeyPair()
	lis := newMemListener()
	defer lis.Close() //nolint:errcheck
	rang := make(chan Sig, 4)
	mgrB := NewManager(Config{LocalPK: pkB, Dial: neverDial, ManualAnswer: true, Ring: func(inv Sig) { rang <- inv }})
	go mgrB.Serve(ctx, lis)

	first, err := lis.dial()
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close() //nolint:errcheck
	if err := writeSig(first, Sig{Type: SigInvite, CallID: "first", FromPK: pkA, Codec: "pcm"}); err != nil {
		t.Fatal(err)
	}
	awaitRing(t, rang)

	second, err := lis.dial()
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close() //nolint:errcheck
	if err := writeSig(second, Sig{Type: SigInvite, CallID: "second", FromPK: pkC, Codec: "pcm"}); err != nil {
		t.Fatal(err)
	}
	_ = second.SetReadDeadline(time.Now().Add(2 * time.Second)) //nolint:errcheck
	reply, err := readSig(second)
	if err != nil {
		t.Fatalf("read the answer to the second call: %v", err)
	}
	if reply.Type != SigBusy {
		t.Fatalf("the second caller got %s, want busy", sigTypeName(reply.Type))
	}
	if state, _ := replyOutcome(reply); state != DialBusy {
		t.Fatalf("the second caller's dial ends %q, want %q", state, DialBusy)
	}
	select {
	case inv := <-rang:
		t.Fatalf("rang for the second caller: %+v", inv)
	case <-time.After(200 * time.Millisecond):
	}

	again, err := lis.dial()
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close() //nolint:errcheck
	if err := writeSig(again, Sig{Type: SigInvite, CallID: "again", FromPK: pkA, Codec: "pcm"}); err != nil {
		t.Fatal(err)
	}
	if inv := awaitRing(t, rang); inv.CallID != "again" {
		t.Fatalf("rang for %q, want the first caller's new call", inv.CallID)
	}
}
