// Package router pkg/router/unidir_fanout_test.go c2-net-routing
package router

import (
	"reflect"
	"testing"
	"unsafe"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// setRemoteForTest sets ManagedTransport's unexported rPK by reflection, so a test can make
// direct and multihop legs without adding a setter to the transport API.
func setRemoteForTest(tp *transport.ManagedTransport, pk cipher.PubKey) {
	f := reflect.ValueOf(tp).Elem().FieldByName("rPK")
	//nolint:gosec // G103: test-only reflection to set the unexported rPK field
	reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(reflect.ValueOf(pk))
}

// TestSelectByDirectionBoundsFanoutToActive checks the exit downloads only on active reverse
// legs, and uses a standby reverse leg, never the direct one, when none is active.
func TestSelectByDirectionBoundsFanoutToActive(t *testing.T) {
	log := logging.NewMasterLogger().PackageLogger("unidir-fanout-test")
	dst := pkFromHex(t, "02f9aa588dffa20b205e1c10bd0236130f080af157044d0eaa35753d2f2fcd6c36") // an endpoint (the exit's peer)
	src := pkFromHex(t, "0323272a60895f56aad82cb767fb5c413807adcf7c9fb0578b1b1c5807c7f29d4c") // the other endpoint
	hopA := pkFromHex(t, "021b17d2d884d9d73eeca0572143ac97de97e30ca61a682c71b5b968f37c86d206")
	hopB := pkFromHex(t, "0224f0b6a1b017a1d3cb4a949a6047d13cac1c0580060888dcf1b9b3e09e123e6a")
	hopC := pkFromHex(t, "02304cb299849723102c4d3032e6b4d8a049c7ebdd4fd4fc7b0d250557c224652b")

	// Exit side = the ACCEPTOR: it sends the DOWNLOAD, which by default rides the
	// MULTIHOP legs (wantDirect == false).
	m := newRouteMux(log, true)
	m.setDirectional(false, dst, src)
	if _, wantDirect, _, _ := m.dirConfig(); wantDirect {
		t.Fatal("acceptor default should want MULTIHOP (wantDirect=false)")
	}

	// leg0 = DIRECT (remote is an endpoint); legs 1..3 = MULTIHOP (remote is a hop).
	tps := []*transport.ManagedTransport{
		{}, {}, {}, {},
	}
	setRemoteForTest(tps[0], dst)  // direct
	setRemoteForTest(tps[1], hopA) // multihop
	setRemoteForTest(tps[2], hopB) // multihop
	setRemoteForTest(tps[3], hopC) // multihop
	fwd := make([]routing.Rule, 4)

	m.growLegs(4)
	for i := range 4 {
		m.markLegReady(i)
	}
	// Initiator-mirrored active set: legs 1 and 2 active; leg 3 parked standby; the
	// direct leg 0 parked standby (the exit does not upload on it during a download).
	m.setLegStandby(0, true)
	m.setLegStandby(3, true)
	// legs 1,2 remain active (growLegs leaves them non-standby by default).

	seen := map[int]int{}
	for i := range 400 {
		_, _, idx, ok := m.selectByDirection(testLegs(tps, fwd, nil), false, dst, src)
		if !ok {
			t.Fatalf("iteration %d: selectByDirection returned ok=false with two active reverse legs", i)
		}
		seen[idx]++
	}
	// Tier 1: only the ACTIVE multihop legs (1,2) may ever be chosen — never the
	// standby multihop leg (3) and never the direct leg (0).
	if seen[0] != 0 {
		t.Errorf("download landed on the DIRECT leg %d time(s) — confinement broke", seen[0])
	}
	if seen[3] != 0 {
		t.Errorf("download landed on the STANDBY reverse leg 3 %d time(s) — fan-out not bounded to the active set", seen[3])
	}
	if seen[1] == 0 || seen[2] == 0 {
		t.Errorf("expected the download to spread across BOTH active reverse legs; got legs=%v", seen)
	}

	// Tier 2 (degenerate): park EVERY reverse leg standby. Selection must still find
	// a reverse leg (warm-reserve failover) and must never fall to the direct leg.
	m.setLegStandby(1, true)
	m.setLegStandby(2, true)
	seen2 := map[int]int{}
	for i := range 200 {
		_, _, idx, ok := m.selectByDirection(testLegs(tps, fwd, nil), false, dst, src)
		if !ok {
			t.Fatalf("tier-2 iteration %d: ok=false — should fall back to a standby reverse leg", i)
		}
		seen2[idx]++
	}
	if seen2[0] != 0 {
		t.Errorf("tier-2 fallback landed on the DIRECT leg %d time(s) — confinement must hold even when all reverse legs are standby", seen2[0])
	}
	if seen2[1]+seen2[2]+seen2[3] != 200 {
		t.Errorf("tier-2 fallback should pick only reverse legs; got %v", seen2)
	}
}

// endpointsForTest returns the two route-group endpoint keys plus three
// intermediary hop keys used to distinguish direct from multihop legs.
func endpointsForTest(t *testing.T) (dst, src, hopA, hopB, hopC cipher.PubKey) {
	t.Helper()
	dst = pkFromHex(t, "02f9aa588dffa20b205e1c10bd0236130f080af157044d0eaa35753d2f2fcd6c36")
	src = pkFromHex(t, "0323272a60895f56aad82cb767fb5c413807adcf7c9fb0578b1b1c5807c7f29d4c")
	hopA = pkFromHex(t, "021b17d2d884d9d73eeca0572143ac97de97e30ca61a682c71b5b968f37c86d206")
	hopB = pkFromHex(t, "0224f0b6a1b017a1d3cb4a949a6047d13cac1c0580060888dcf1b9b3e09e123e6a")
	hopC = pkFromHex(t, "02304cb299849723102c4d3032e6b4d8a049c7ebdd4fd4fc7b0d250557c224652b")
	return dst, src, hopA, hopB, hopC
}

// TestSelectByDirectionNeverDirectWhenNoReverseReady checks the exit never sends a download
// on the direct leg while a reverse leg exists, even if none is ready.
func TestSelectByDirectionNeverDirectWhenNoReverseReady(t *testing.T) {
	log := logging.NewMasterLogger().PackageLogger("unidir-never-direct-test")
	dst, src, hopA, hopB, hopC := endpointsForTest(t)

	m := newRouteMux(log, true)
	m.setDirectional(false, dst, src) // acceptor → download rides multihop legs

	tps := []*transport.ManagedTransport{{}, {}, {}, {}}
	setRemoteForTest(tps[0], dst)  // direct
	setRemoteForTest(tps[1], hopA) // multihop
	setRemoteForTest(tps[2], hopB) // multihop
	setRemoteForTest(tps[3], hopC) // multihop
	fwd := make([]routing.Rule, 4)

	m.growLegs(4)
	// Only the direct leg is ready. No reverse leg has received inbound, as when the initiator
	// uploads only on the direct leg.
	if m.legReadyAt(1) || m.legReadyAt(2) || m.legReadyAt(3) {
		t.Fatal("precondition: reverse legs must start not-ready")
	}

	seen := map[int]int{}
	for i := range 300 {
		_, _, idx, ok := m.selectByDirection(testLegs(tps, fwd, nil), false, dst, src)
		if !ok {
			t.Fatalf("iteration %d: ok=false — a not-ready reverse leg is still the right CLASS and must be selected over the direct leg", i)
		}
		seen[idx]++
	}
	if seen[0] != 0 {
		t.Errorf("download landed on the DIRECT leg %d time(s) despite no reverse leg being ready — confinement broke (failure 1)", seen[0])
	}
	if seen[1]+seen[2]+seen[3] != 300 {
		t.Errorf("all sends should ride reverse legs; got %v", seen)
	}
}

// TestSelectByDirectionPrefersActiveOverStandby checks that a not-ready active reverse leg
// wins over ready standby reverse legs.
func TestSelectByDirectionPrefersActiveOverStandby(t *testing.T) {
	log := logging.NewMasterLogger().PackageLogger("unidir-active-pref-test")
	dst, src, hopA, hopB, hopC := endpointsForTest(t)

	m := newRouteMux(log, true)
	m.setDirectional(false, dst, src)

	tps := []*transport.ManagedTransport{{}, {}, {}, {}}
	setRemoteForTest(tps[0], dst)  // direct
	setRemoteForTest(tps[1], hopA) // multihop — the mirrored ACTIVE leg
	setRemoteForTest(tps[2], hopB) // multihop — standby, ready
	setRemoteForTest(tps[3], hopC) // multihop — standby, ready
	fwd := make([]routing.Rule, 4)

	m.growLegs(4)
	// Leg 1 is active but not ready, and standby legs 2 and 3 are ready. Leg 1 must still win.
	m.setLegStandby(2, true)
	m.setLegStandby(3, true)
	m.markLegReady(2)
	m.markLegReady(3)
	if m.legReadyAt(1) {
		t.Fatal("precondition: active leg 1 must be not-ready")
	}

	seen := map[int]int{}
	for i := range 300 {
		_, _, idx, ok := m.selectByDirection(testLegs(tps, fwd, nil), false, dst, src)
		if !ok {
			t.Fatalf("iteration %d: ok=false with a live active reverse leg present", i)
		}
		seen[idx]++
	}
	if seen[1] != 300 {
		t.Errorf("download must confine to the mirrored-ACTIVE reverse leg 1; got %v (failure 2)", seen)
	}
	if seen[0] != 0 {
		t.Errorf("download must never ride the direct leg; got %d hits on leg 0", seen[0])
	}
}

// TestSelectByDirectionReverseSendableOnceEstablished checks that a reverse leg with no
// inbound yet is sendable, since its rules were installed when it joined.
func TestSelectByDirectionReverseSendableOnceEstablished(t *testing.T) {
	log := logging.NewMasterLogger().PackageLogger("unidir-ready-fix-test")
	dst, src, hopA, _, _ := endpointsForTest(t)

	m := newRouteMux(log, true)
	m.setDirectional(false, dst, src)

	tps := []*transport.ManagedTransport{{}, {}}
	setRemoteForTest(tps[0], dst)  // direct
	setRemoteForTest(tps[1], hopA) // the sole multihop (download) leg
	fwd := make([]routing.Rule, 2)

	m.growLegs(2)
	if m.legReadyAt(1) {
		t.Fatal("precondition: the reverse leg must start not-ready")
	}

	_, _, idx, ok := m.selectByDirection(testLegs(tps, fwd, nil), false, dst, src)
	if !ok {
		t.Fatal("a not-ready but established reverse leg must be sendable (ok=true)")
	}
	if idx != 1 {
		t.Errorf("expected the reverse leg (idx 1); got idx %d", idx)
	}
}
