package networkbatch

import (
	"net/netip"
)

// netArrival is one event a goroutine posts.
type netArrival struct {
	arrivalSocket    *netSocket
	arrivalTrigger   NetTrigger
	arrivalDetail    int32
	arrivalOffset    int32
	arrivalSizeBytes int32
	arrivalPeer      netip.AddrPort
	arrivalAccepted  *netSocket
}

// netArrivalSend posts arrival and reports false when the program closed the
// socket first. The closed check and the post happen under netMutex, which
// netSocketClose takes to mark the socket, so a closed socket posts nothing.
// Only a full channel makes the post wait, and then the quit channel decides.
func netArrivalSend(socket *netSocket, arrival netArrival) bool {
	s := &netState
	s.netMutex.Lock()
	if socket.socketClosedByProgram {
		s.netMutex.Unlock()
		return false
	}
	select {
	case s.netArrivals <- arrival:
		s.netMutex.Unlock()
		return true
	default:
	}
	s.netMutex.Unlock()
	select {
	case s.netArrivals <- arrival:
		return true
	case <-socket.socketQuit:
		return false
	}
}

// netArrivalAdd makes arrival an entry, unless the program closed its socket.
// The ring bytes of a data entry are freed at the next update.
func netArrivalAdd(arrival netArrival) {
	socket := arrival.arrivalSocket
	if socket.socketClosedByProgram {
		return
	}
	entry := NetEntry{
		EntrySocketIndex: socket.socketIndex,
		EntryTrigger:     arrival.arrivalTrigger,
		EntryDetail:      arrival.arrivalDetail,
		entrySocket:      socket,
		entryOffset:      arrival.arrivalOffset,
		entrySizeBytes:   arrival.arrivalSizeBytes,
		entryAddress:     arrival.arrivalPeer,
	}
	switch arrival.arrivalTrigger {
	case NetTriggerReceived:
		entry.EntryDetail = arrival.arrivalSizeBytes
		socket.socketVisibleBytes += int(arrival.arrivalSizeBytes)
		if !socket.socketTouched {
			socket.socketTouched = true
			netState.netTouched[netState.netTouchedCount] = socket
			netState.netTouchedCount++
		}
	case NetTriggerAccepted:
		entry.entrySocket = arrival.arrivalAccepted
	}
	netEntryAdd(entry)
}
