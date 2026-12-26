// Package router pkg/router/export_emu_test.go c2-net-routing
//
// Exports the emulated testbed harness to package router_test, since emu_stream_test.go
// drives pkg/skysocks, which imports pkg/router.
package router

import (
	"net"
	"testing"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/router/emu"
	"github.com/skycoin/skywire/pkg/transport"
)

// EmuLegSpec, EmuOpts, EmuRig and EmuLeg are the harness types under names the
// external test package can spell.
type (
	// EmuLegSpec is one emulated leg of a group.
	EmuLegSpec = emuLegSpec
	// EmuOpts configures a rig.
	EmuOpts = emuOpts
	// EmuRig is a running two-endpoint emulated group.
	EmuRig = emuRig
	// EmuLeg addresses one leg's two directions.
	EmuLeg = emuLeg
)

// NewEmuRig builds a rig. See newEmuRig.
func NewEmuRig(t *testing.T, opts EmuOpts) *EmuRig { return newEmuRig(t, opts) }

// ClientConn is the INITIATOR end of the group as a net.Conn — the tunnel a
// skysocks Client wraps in a yamux session.
func (r *emuRig) ClientConn() net.Conn { return r.A.rg }

// ExitConn is the ACCEPTOR end as a net.Conn — the tunnel a skysocks Server
// answers on.
func (r *emuRig) ExitConn() net.Conn { return r.B.rg }

// Legs is how many legs the rig was built with.
func (r *emuRig) Legs() int { return len(r.legs) }

// LegName is leg i's label in a report row.
func (r *emuRig) LegName(i int) string { return r.legs[i].Name }

// DownWireBytes is what the acceptor actually put on leg i's emulated wire, retransmits
// included.
func (r *emuRig) DownWireBytes(i int) uint64 { return r.B.conns[i].Egress().Stats().SentBytes }

// UpWireBytes is what the INITIATOR put on leg i — the upload direction.
func (r *emuRig) UpWireBytes(i int) uint64 { return r.A.conns[i].Egress().Stats().SentBytes }

// WireBytesDir sums one direction over every leg of the rig.
func (r *emuRig) WireBytesDir(down bool) uint64 {
	var t uint64
	for i := range r.legs {
		if down {
			t += r.DownWireBytes(i)
		} else {
			t += r.UpWireBytes(i)
		}
	}
	return t
}

// EmuLinkConfig is emu.LinkConfig, re-exported so a bench file does not need
// its own import of the emulator to describe a leg.
type EmuLinkConfig = emu.LinkConfig

// Role is the client-side (dialing) route group's tunnel role — "standby",
// "active", or "" when the app does not report roles.
func (r *emuRig) Role() string { return r.A.rg.TunnelRole() }

// SetRole stamps the client-side group's role the way saveRouteGroupRules
// does at dial time, before anything can widen it (#5096).
func (r *emuRig) SetRole(role string) { r.A.rg.SetTunnelRole(role) }

// AliveLegs is how many client-side legs are alive now, unlike Legs, which is how many were
// built.
func (r *emuRig) AliveLegs() int { return r.A.rg.aliveLegCount() }

// SimulateEstablishMuxRoutesWiden appends a leg if dialMuxTarget allows it, as
// establishMuxRoutes would (#5094/#5096). It reports whether one was added.
func (r *emuRig) SimulateEstablishMuxRoutesWiden(width int) bool {
	rg := r.A.rg
	if rg.dialMuxTarget(width) <= 1 {
		return false
	}
	probe, _ := emu.NewPair(emu.PairConfig{Name: "widen-probe", Type: "emu"})
	mt := transport.NewManagedTransportForTest(probe)
	mt.Entry = transport.Entry{ID: uuid.New(), Type: "emu-widen-probe"}
	rg.mu.Lock()
	rg.appendLegLocked(nil, nil, mt)
	rg.mu.Unlock()
	return true
}
