package router

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
)

// TestIntroduceRules_AcceptSendDoesNotHoldMutex checks r.mx stays free while IntroduceRules
// blocks on a full accept buffer, or the router deadlocks.
func TestIntroduceRules_AcceptSendDoesNotHoldMutex(t *testing.T) {
	l := logging.NewMasterLogger()
	r := &router{
		logger: l.PackageLogger("router-deadlock-test"),
		conf:   &Config{},
		rt:     routing.NewTable(l.PackageLogger("rt")),
		rgsNs:  make(map[routing.RouteDescriptor]*NoiseRouteGroup),
		rgsRaw: make(map[routing.RouteDescriptor]*RouteGroup),
		accept: make(chan acceptEntry, 1),
		done:   make(chan struct{}),
	}
	// Fill the single accept slot so the next send blocks.
	r.accept <- acceptEntry{}

	initPK, _ := cipher.GenerateKeyPair()
	respPK, _ := cipher.GenerateKeyPair()
	desc := routing.NewRouteDescriptor(initPK, respPK, 1, 2)
	consume := routing.ConsumeRule(time.Hour, routing.RouteID(1), respPK, initPK, 1, 2)
	rules := routing.EdgeRules{Desc: desc, Forward: consume, Reverse: consume}

	introDone := make(chan struct{})
	var introErr error
	go func() {
		introErr = r.IntroduceRules(rules)
		close(introDone)
	}()

	// Let IntroduceRules reach the blocking send. 50ms is a wide margin.
	time.Sleep(50 * time.Millisecond)

	// IntroduceRules must still be blocked on the send (buffer is full) — this is
	// the scenario under test, not a no-op.
	select {
	case <-introDone:
		t.Fatal("IntroduceRules returned before the accept buffer was drained; test scenario invalid")
	default:
	}

	// The core assertion: r.mx is acquirable while IntroduceRules is parked on
	// the full send. Before the fix this blocked forever (the deadlock).
	mxFree := make(chan struct{})
	go func() {
		r.mx.Lock()
		r.mx.Unlock() //nolint:staticcheck // just proving the lock is obtainable
		close(mxFree)
	}()
	select {
	case <-mxFree:
	case <-time.After(2 * time.Second):
		t.Fatal("r.mx held while IntroduceRules blocked on a full accept send — router deadlock regression")
	}

	// Drain the filler so IntroduceRules' send completes and the goroutine exits.
	<-r.accept
	select {
	case <-introDone:
		require.NoError(t, introErr)
	case <-time.After(2 * time.Second):
		t.Fatal("IntroduceRules did not complete after the accept buffer drained")
	}
}
