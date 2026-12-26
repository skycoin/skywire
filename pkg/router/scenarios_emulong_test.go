//go:build emulong

// Package router pkg/router/scenarios_emulong_test.go c2-net-routing
//
// Live-scale scenarios behind the emulong tag (go test -tags emulong -run EmuLong).
package router

import (
	"testing"
	"time"
)

// TestEmuLongDeadLegDoesNotDragTheGroup is KNOWN FAILING. A deeply queued leg never acks,
// so is never probe-only.
func TestEmuLongDeadLegDoesNotDragTheGroup(t *testing.T) {
	const bytes = 8 * emuMB
	const timeout = 90 * time.Second
	good := symmetric("good-7MBs-45ms", 7*emuMB, 45*time.Millisecond, 2*emuMB)
	// Slow because it QUEUES: 540 KB of buffer at 60 KB/s is the ~9 s delay
	// basis the live detector read.
	slow := symmetric("slow-60KBs-9s", 60*1024, 45*time.Millisecond, 540*1024)

	baseRig := newEmuRig(t, emuOpts{Legs: []emuLegSpec{good}})
	bx := baseRig.Transfer(emuDown, bytes, timeout)
	base := baseRig.Summary("good-alone", emuDown, bx)
	baseRig.Close()
	t.Log(base.Table())

	rig := newEmuRig(t, emuOpts{Legs: []emuLegSpec{good, slow}})
	x := rig.Transfer(emuDown, bytes, timeout)
	s := rig.Summary("dead-leg-live-scale", emuDown, x)
	s.Notes = append(s.Notes, rig.legBases(rig.B))
	t.Log(s.Table())

	if !s.HashOK {
		t.Errorf("transfer did not complete intact: got %d/%d bytes", s.Got, s.Bytes)
	}
	if want := 0.9 * base.GoodputBps(); s.GoodputBps() < want {
		t.Errorf("two legs ran at %.0f B/s, under 0.9x the good leg alone (%.0f B/s): the dead leg is dragging the group",
			s.GoodputBps(), want)
	}
	limit := uint64(LegProbeBytes()) + 128*1024 //nolint:gosec // the default is positive
	if got := s.Legs[1].PayloadBytes; got > limit {
		t.Errorf("the outclassed leg carried %d bytes of payload, past its probe budget %d", got, limit)
	}
}
