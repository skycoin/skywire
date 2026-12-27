// Tests for the legacy owner-feed subscriber (s.sub) liveness accessors used by
// detectStaleAndReconnect (#2606).
package group

import (
	"context"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/cxo/treestore"
)

// nonNilSubSentinel returns a zero Subscriber just to make s.sub non-nil. Never call
// Connect on it, which would panic.
func nonNilSubSentinel() *treestore.Subscriber {
	return &treestore.Subscriber{}
}

func TestLegacySubLastInboundZeroOnOwnerSession(t *testing.T) {
	// Owner sessions have no s.sub, so the accessor must return zero and they never enter
	// the legacy stale loop.
	s := &Session{}
	if !s.LegacySubLastInbound().IsZero() {
		t.Errorf("owner session: LegacySubLastInbound should be zero, got %v", s.LegacySubLastInbound())
	}
	if s.LegacySubPresent() {
		t.Errorf("owner session: LegacySubPresent should be false, got true")
	}
}

func TestLegacySubLastInboundReturnsStoredTime(t *testing.T) {
	// With s.sub set, the accessor must return the stored timestamp. Neither accessor
	// dereferences the zero-value Subscriber.
	s := &Session{}
	s.sub = nonNilSubSentinel()
	now := time.Now().UTC().Truncate(time.Microsecond)
	s.subLastInboundNs.Store(now.UnixNano())
	got := s.LegacySubLastInbound()
	if got.IsZero() {
		t.Fatalf("LegacySubLastInbound returned zero with subLastInboundNs=%d", now.UnixNano())
	}
	if !got.Equal(now) {
		t.Errorf("LegacySubLastInbound got %v want %v", got, now)
	}
	if !s.LegacySubPresent() {
		t.Errorf("LegacySubPresent: expected true with s.sub set")
	}
}

func TestLegacySubLastInboundZeroWhenSubNilEvenIfNsSet(t *testing.T) {
	// With s.sub torn down the accessor must report zero, even if the timestamp was bumped.
	s := &Session{}
	s.subLastInboundNs.Store(time.Now().UnixNano())
	if !s.LegacySubLastInbound().IsZero() {
		t.Errorf("nil-sub session: LegacySubLastInbound should be zero, got %v", s.LegacySubLastInbound())
	}
}

func TestReconnectLegacySubNoopOnOwnerSession(t *testing.T) {
	// ReconnectLegacySub must be a no-op with nil error when s.sub is nil.
	s := &Session{}
	if err := s.ReconnectLegacySub(context.Background()); err != nil {
		t.Errorf("ReconnectLegacySub on owner session: want nil err, got %v", err)
	}
	if !s.LegacySubLastInbound().IsZero() {
		t.Errorf("ReconnectLegacySub on owner session: must not bump subLastInboundNs")
	}
}

func TestReconnectLegacySubNoopDoesNotBumpSessionLastInbound(t *testing.T) {
	// The no-op must not bump lastInboundNs, or it would mask real staleness.
	s := &Session{}
	if err := s.ReconnectLegacySub(context.Background()); err != nil {
		t.Errorf("ReconnectLegacySub on owner session: want nil err, got %v", err)
	}
	if !s.LastInbound().IsZero() {
		t.Errorf("ReconnectLegacySub on owner session: must not bump lastInboundNs")
	}
}

func TestReconnectLegacySubHonorsCanceledContext(t *testing.T) {
	// A canceled context must return ctx.Err() without dialing.
	s := &Session{}
	s.sub = nonNilSubSentinel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := s.ReconnectLegacySub(ctx)
	if err == nil {
		t.Fatalf("ReconnectLegacySub: want ctx.Err() on canceled context, got nil")
	}
	if err != context.Canceled {
		t.Errorf("ReconnectLegacySub: want context.Canceled, got %v", err)
	}
}
