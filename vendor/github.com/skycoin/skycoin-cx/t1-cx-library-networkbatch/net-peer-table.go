package networkbatch

import "net/netip"

// NetPeerTable numbers the UDP addresses a program sends to or receives
// from, in the order it first meets them, so the numbers replay. It is an
// open addressing hash table of fixed size.
type NetPeerTable struct {
	peerAddress [NetPeerCountMax]netip.AddrPort
	peerCount   int32
	peerIndex   [2 * NetPeerCountMax]int32
}

// peerTableClear empties the table.
func (table *NetPeerTable) peerTableClear() {
	*table = NetPeerTable{}
}

// PeerFind returns the peer of address, adding it when add is set. It
// returns 0 for an address not found or a full table.
func (table *NetPeerTable) PeerFind(address netip.AddrPort, add bool) int32 {
	mask := uint32(len(table.peerIndex) - 1)
	for slot := peerHash(address) & mask; ; slot = (slot + 1) & mask {
		peer := table.peerIndex[slot]
		if peer == 0 {
			if !add || table.peerCount+1 >= NetPeerCountMax {
				return 0
			}
			table.peerCount++
			table.peerAddress[table.peerCount] = address
			table.peerIndex[slot] = table.peerCount
			return table.peerCount
		}
		if table.peerAddress[peer] == address {
			return peer
		}
	}
}

// PeerAddress returns the address of peer.
func (table *NetPeerTable) PeerAddress(peer int32) (netip.AddrPort, bool) {
	if peer <= 0 || peer > table.peerCount {
		return netip.AddrPort{}, false
	}
	return table.peerAddress[peer], true
}
