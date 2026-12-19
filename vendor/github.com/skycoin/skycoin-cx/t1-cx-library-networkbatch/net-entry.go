package networkbatch

import (
	"net/netip"
)

// NetEntry is one entry of the visible batch.
type NetEntry struct {
	EntrySocketIndex int32
	EntryTrigger     NetTrigger
	EntryDetail      int32
	// EntryPeer is the UDP peer of a data entry, 0 otherwise.
	EntryPeer int32

	entrySocket    *netSocket
	entryOffset    int32
	entrySizeBytes int32
	entryPayload   []byte
	entryAddress   netip.AddrPort
}
