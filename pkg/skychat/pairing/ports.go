// Package pairing pkg/skychat/pairing/ports.go c3-app-chat
//
// DMSG port allocation for chat pair feeds. Both sides compute one port from their public
// keys, clear of the system ports, so nothing is negotiated.
package pairing

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// Port range constants, exported so callers such as the visor's CXO user-feed registry can
// reject overlapping allocations.
const (
	PortBase uint16 = 10000
	PortSpan uint16 = 50000
)

// ReservedPorts returns the visor's DMSG ports. Sync by hand with reservedDmsgPorts
// in pkg/visor/cxo_user_feeds.go, which cannot be imported without a cycle.
func ReservedPorts() map[uint16]struct{} {
	return map[uint16]struct{}{
		skyenv.DmsgCtrlPort:                  {},
		skyenv.DmsgPingPort:                  {},
		skyenv.DmsgPtyPort:                   {},
		skyenv.DmsgSetupPort:                 {},
		skyenv.DmsgHypervisorPort:            {},
		skyenv.DmsgTransportSetupPort:        {},
		skyenv.DmsgTransportSetupServicePort: {},
		skyenv.DmsgGRPCPort:                  {},
		skyenv.DmsgCXOPort:                   {},
		80:                                   {}, // dmsg-http
		skyenv.DmsgDHTPort:                   {},
		skyenv.DmsgAwaitSetupPort:            {},
		skyenv.SkychatGroupProbePort:         {},
	}
}

// ComputePairPort returns the symmetric DMSG port for the pair (a, b). It errors only when
// every port in the span is reserved.
func ComputePairPort(a, b cipher.PubKey) (uint16, error) {
	return pairPort(a, b, ReservedPorts())
}

// pairPort hashes (min, max) of a and b and walks past reserved ports. Both ends walk the
// same way, so the result stays symmetric.
func pairPort(a, b cipher.PubKey, reserved map[uint16]struct{}) (uint16, error) {
	lo, hi := orderedPair(a, b)
	h := sha256.New()
	h.Write(lo[:]) //nolint:errcheck
	h.Write(hi[:]) //nolint:errcheck
	sum := h.Sum(nil)
	raw := binary.BigEndian.Uint32(sum[:4])
	candidate := PortBase + uint16(raw%uint32(PortSpan))

	for offset := range PortSpan {
		port := PortBase + ((candidate-PortBase)+offset)%PortSpan
		if _, ok := reserved[port]; !ok {
			return port, nil
		}
	}
	return 0, fmt.Errorf("pairing: no free port in [%d, %d)", PortBase, PortBase+PortSpan)
}

// orderedPair returns (a, b) sorted byte-lexicographically so the
// hash input is canonical regardless of which side computes it.
func orderedPair(a, b cipher.PubKey) (cipher.PubKey, cipher.PubKey) {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] < b[i] {
			return a, b
		}
		if a[i] > b[i] {
			return b, a
		}
	}
	return a, b
}
