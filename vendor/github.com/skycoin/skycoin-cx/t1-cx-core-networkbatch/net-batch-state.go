// VIOLATION HOST-042: T, reads the clock and waits on a timer and a channel. It moves to cx-host.

// Package netbatch is the runtime of the CX net library, see
// docs/Networking.md and skycoin-cx#508.
//
// Sockets are read by one goroutine each into a fixed receive ring, and every
// arrival is an event on one channel of fixed capacity. A program sees none
// of it until it calls NetUpdate, which drains the channel into the visible
// batch, sorts it by socket index and hands the sends of the last batch to
// the writers. Between two updates the batch does not change. A live run can
// write every batch to a replay record, and a replay run reads the batches
// from the record and opens no socket, so it prints what the live run printed.
package networkbatch

import (
	"net/netip"
	"slices"
	"time"

	"github.com/skycoin/skycoin-cx/t0-cx-library-driver/t0-cx-core-hostpath"
)

// Fixed capacities. Each is allocated once, by NetRunStart or when a socket
// opens, so an update and a read allocate nothing.
const (
	// NetSocketCountMax sizes the socket index table. Socket indexes are 1 to
	// NetSocketCountMax-1, and 0 is no socket.
	NetSocketCountMax = 1024
	// NetArrivalCountMax is the capacity of the arrival channel. A TCP reader
	// waits when it is full, a UDP datagram is dropped and counted.
	NetArrivalCountMax = 4096
	// NetBatchCountMax is the most entries one update shows: the channel,
	// one listening or connected entry, one timeout and one dropped entry per
	// socket.
	NetBatchCountMax = NetArrivalCountMax + 3*NetSocketCountMax
	// NetRingSizeBytes is the receive ring of a socket. A full ring stops the TCP
	// reader until the next update frees the bytes of the batch before it.
	NetRingSizeBytes = 16 << 10
	// NetSendSizeBytes is what a program may write to one socket between two
	// updates.
	NetSendSizeBytes = 16 << 10
	// NetDatagramSizeMax is the largest UDP datagram a socket receives whole.
	NetDatagramSizeMax = 64 << 10
	// NetPeerCountMax sizes the UDP peer table. Peers are 1 to
	// NetPeerCountMax-1, and 0 is no peer.
	NetPeerCountMax = 1024
	// netDialTimeoutSeconds bounds a TCP dial, which then posts an error entry.
	netDialTimeoutSeconds = 30
)

// NetRunStart starts a net run in mode and returns its state, whose fixed
// arrays it allocates. Every program that runs has its own, so programs of
// one process share no socket index, batch or clock. recordFile names the
// replay record to write or read, and is the zero value in NetModeLive.
func NetRunStart(mode NetMode, recordFile hostpath.NetReplayRecordFile) (*NetState, error) {
	s := &NetState{
		netMode:       mode,
		netArrivals:   make(chan netArrival, NetArrivalCountMax),
		netWaitTimer:  time.NewTimer(time.Hour),
		netStop:       make(chan struct{}),
		netClockStart: time.Now(),
	}
	s.netWaitTimer.Stop()
	s.netTimers.timerWheelClear()
	switch mode {
	case NetModeRecord:
		return s, s.netRecord.recordOpen(recordFile)
	case NetModeReplay:
		return s, s.netReplay.replayLoad(recordFile)
	}
	return s, nil
}

// NetRunStop closes every socket of the run and flushes the replay record.
func (s *NetState) NetRunStop() {
	for socketIndex := range s.netSockets {
		if s.netSockets[socketIndex] != nil {
			s.netSocketClose(int32(socketIndex), false)
		}
	}
	for len(s.netArrivals) > 0 {
		arrival := <-s.netArrivals
		if accepted := arrival.arrivalAccepted; accepted != nil {
			close(accepted.socketQuit)
			close(accepted.socketWriterWake)
			accepted.socketStream.Close()
		}
	}
	s.netRecord.recordClose()
}

// NetStopRequest ends the wait of a NetUpdate, now and from then on, and
// drops what a slow peer has not taken, so a program its host stops does not
// wait on the network. It may be called from any goroutine.
func (s *NetState) NetStopRequest() {
	s.netStopOnce.Do(func() { close(s.netStop) })
}

// NetSocketIndexValid reports whether socketIndex names an open socket.
func (s *NetState) NetSocketIndexValid(socketIndex int32) bool {
	return socketIndex > 0 && socketIndex < NetSocketCountMax && s.netSockets[socketIndex] != nil
}

// netLocalPost adds an event the program side made itself.
func (s *NetState) netLocalPost(arrival netArrival) {
	s.netLocal[s.netLocalCount] = arrival
	s.netLocalCount++
}

// NetClock returns the clock reading of the last update in milliseconds
// since the run started. A replay returns the recorded reading.
func (s *NetState) NetClock() int64 {
	return s.netClockMilliseconds
}

// NetReadyCount returns how many entries of the batch NetReadyNext has not
// returned yet.
func (s *NetState) NetReadyCount() int32 {
	return int32(s.netBatchCount - s.netBatchNext)
}

// NetReadyNext returns the next entry of the batch and its message id, the
// index of the entry in the batch, or NetTriggerNone after the last one.
func (s *NetState) NetReadyNext() (socketIndex int32, trigger NetTrigger, entryIndex int32, detail int32) {
	if s.netBatchNext >= s.netBatchCount {
		return 0, NetTriggerNone, 0, 0
	}
	entryIndex = int32(s.netBatchNext)
	entry := &s.netBatch[entryIndex]
	s.netBatchNext++
	return entry.EntrySocketIndex, entry.EntryTrigger, entryIndex, entry.EntryDetail
}

// netPayloadEntry returns the data entry entryIndex of the batch when it belongs
// to the open socket index.
func (s *NetState) netPayloadEntry(socketIndex int32, entryIndex int32) *NetEntry {
	if entryIndex < 0 || int(entryIndex) >= s.netBatchCount {
		return nil
	}
	entry := &s.netBatch[entryIndex]
	if entry.EntryTrigger != NetTriggerReceived || entry.EntrySocketIndex != socketIndex || !s.NetSocketIndexValid(socketIndex) || s.netSockets[socketIndex] != entry.entrySocket {
		return nil
	}
	return entry
}

// NetRead copies the payload of data entry entryIndex of socket index, from byte
// offset on, into destination and returns the bytes copied. It returns 0 for
// an entry that is not a data entry of the open socket index, and for an
// offset at or past the end of the payload.
func (s *NetState) NetRead(socketIndex int32, entryIndex int32, destination []byte, offset int32) int32 {
	entry := s.netPayloadEntry(socketIndex, entryIndex)
	if entry == nil || offset < 0 || offset >= entry.entrySizeBytes {
		return 0
	}
	if entry.entryPayload != nil {
		return int32(copy(destination, entry.entryPayload[offset:]))
	}
	ring := entry.entrySocket.socketRing
	start := (int(entry.entryOffset) + int(offset)) % len(ring)
	remaining := int(entry.entrySizeBytes - offset)
	copied := copy(destination[:min(len(destination), remaining)], ring[start:min(len(ring), start+remaining)])
	if copied < remaining && copied < len(destination) {
		copied += copy(destination[copied:min(len(destination), remaining)], ring)
	}
	return int32(copied)
}

// NetUDPReadFrom is NetRead for a UDP socket, and also returns the peer the
// datagram came from.
func (s *NetState) NetUDPReadFrom(socketIndex int32, entryIndex int32, destination []byte, offset int32) (int32, int32) {
	entry := s.netPayloadEntry(socketIndex, entryIndex)
	if entry == nil {
		return 0, 0
	}
	return s.NetRead(socketIndex, entryIndex, destination, offset), entry.EntryPeer
}

// NetWrite queues source on socket index for the next update and returns the
// bytes queued, fewer than len(source) when the send buffer of the update is
// full. It queues nothing before the program has seen the socket connected
// or accepted.
func (s *NetState) NetWrite(socketIndex int32, source []byte) int32 {
	if !s.NetSocketIndexValid(socketIndex) {
		return 0
	}
	socket := s.netSockets[socketIndex]
	if socket.socketKind != netSocketKindTCPStream && socket.socketKind != netSocketKindUDP || !socket.socketConnectedVisible {
		return 0
	}
	if socket.socketKind == netSocketKindUDP {
		return s.netDatagramQueue(socket, netip.AddrPort{}, source)
	}
	queued := min(len(source), NetSendSizeBytes-socket.socketSendSizeBytes)
	if socket.socketSend != nil {
		socket.socketSend = append(socket.socketSend, source[:queued]...)
	}
	socket.socketSendSizeBytes += queued
	socket.socketWritten = true
	s.netSendMark(socketIndex, socket)
	return int32(queued)
}

// NetUDPWriteTo queues source as one datagram to peer and returns its length,
// or 0 when it does not fit in the send buffer of the update or peer is not
// in the peer table.
func (s *NetState) NetUDPWriteTo(socketIndex int32, peer int32, source []byte) int32 {
	if !s.NetSocketIndexValid(socketIndex) {
		return 0
	}
	socket := s.netSockets[socketIndex]
	address, found := s.netPeers.PeerAddress(peer)
	if socket.socketKind != netSocketKindUDP || !socket.socketConnectedVisible || !found {
		return 0
	}
	return s.netDatagramQueue(socket, address, source)
}

// netDatagramHeaderSizeBytes frames a queued datagram: the 16 byte address, the
// port and the length.
const netDatagramHeaderSizeBytes = 16 + 2 + 2

// netDatagramQueue frames source to address, the zero address for the peer
// of a dialed socket.
func (s *NetState) netDatagramQueue(socket *netSocket, address netip.AddrPort, source []byte) int32 {
	if len(source) > NetDatagramSizeMax-1 || socket.socketSendSizeBytes+netDatagramHeaderSizeBytes+len(source) > NetSendSizeBytes {
		return 0
	}
	if socket.socketSend != nil {
		var header [netDatagramHeaderSizeBytes]byte
		addressBytes := address.Addr().As16()
		copy(header[:16], addressBytes[:])
		header[16], header[17] = byte(address.Port()>>8), byte(address.Port())
		header[18], header[19] = byte(len(source)>>8), byte(len(source))
		socket.socketSend = append(append(socket.socketSend, header[:]...), source...)
	}
	socket.socketSendSizeBytes += netDatagramHeaderSizeBytes + len(source)
	s.netSendMark(socket.socketIndex, socket)
	return int32(len(source))
}

// netSendMark lists socket index for the next update to flush.
func (s *NetState) netSendMark(socketIndex int32, socket *netSocket) {
	if socket.socketSendPending {
		return
	}
	socket.socketSendPending = true
	s.netSendList[s.netSendCount] = socketIndex
	s.netSendCount++
}

// NetClose closes socket index and frees it. What the program wrote since the last
// update is still sent before the socket closes. It reports false for a
// socket index that is not open.
func (s *NetState) NetClose(socketIndex int32) bool {
	return s.netSocketClose(socketIndex, true)
}

// NetTimeoutSet starts a timeout on socket index that expires milliseconds after
// the clock reading of the last update, as a timeout entry of the first
// update at or after it. A running timeout of the socket index is replaced, and 0
// stops it. It reports false for a socket index that is not open.
func (s *NetState) NetTimeoutSet(socketIndex int32, milliseconds int32) bool {
	if !s.NetSocketIndexValid(socketIndex) || milliseconds < 0 {
		return false
	}
	s.netTimers.TimerStop(socketIndex)
	if milliseconds > 0 {
		s.netTimers.TimerStart(socketIndex, s.netClockMilliseconds+int64(milliseconds))
	}
	return true
}

// NetUpdate frees the ring bytes of the batch before, hands the writes since
// then to the writers, waits up to waitMilliseconds when nothing has arrived,
// and makes everything that arrived the new batch, sorted by socket index
// and in arrival order within a socket. It returns the entry count.
func (s *NetState) NetUpdate(waitMilliseconds int32) int32 {
	s.netUpdateCount++
	if s.netMode == NetModeReplay {
		return s.netReplay.replayUpdate(s)
	}
	s.netBatchCount, s.netBatchNext = 0, 0
	s.netTouchedFree()
	s.netSendFlush()

	s.netMutex.Lock()
	dropped := s.netDroppedCount
	s.netMutex.Unlock()
	if waitMilliseconds > 0 && s.netLocalCount == 0 && len(s.netArrivals) == 0 && dropped == 0 {
		s.netWaitTimer.Reset(time.Duration(waitMilliseconds) * time.Millisecond)
		select {
		case arrival := <-s.netArrivals:
			s.netArrivalAdd(arrival)
		case <-s.netWaitTimer.C:
		case <-s.netStop:
		}
		s.netWaitTimer.Stop()
	}
	s.netClockMilliseconds = time.Since(s.netClockStart).Milliseconds()

	for i := 0; i < s.netLocalCount; i++ {
		s.netArrivalAdd(s.netLocal[i])
	}
	s.netLocalCount = 0
	for count := len(s.netArrivals); count > 0; count-- {
		s.netArrivalAdd(<-s.netArrivals)
	}
	s.netAcceptedBind()

	s.netMutex.Lock()
	for i := 0; i < s.netDroppedCount; i++ {
		socket := s.netDroppedList[i]
		if !socket.socketClosedByProgram {
			s.netEntryAdd(NetEntry{EntrySocketIndex: socket.socketIndex, EntryTrigger: NetTriggerDropped, EntryDetail: socket.socketDropped, entrySocket: socket})
		}
		socket.socketDropped = 0
		s.netDroppedList[i] = nil
	}
	s.netDroppedCount = 0
	s.netMutex.Unlock()

	s.netTimers.TimerAdvance(s.netClockMilliseconds, s.netTimeoutFire)
	s.netBatchFinish()
	if s.netMode == NetModeRecord {
		s.netRecord.recordUpdate(s.netUpdateCount, s.netClockMilliseconds, s.netBatch[:s.netBatchCount])
	}
	return int32(s.netBatchCount)
}

// netBatchFinish sorts the batch by socket index, stable so a socket keeps its
// arrival order, and lets the program see the sockets the batch connects.
func (s *NetState) netBatchFinish() {
	batch := s.netBatch[:s.netBatchCount]
	slices.SortStableFunc(batch, netEntryCompare)
	for i := range batch {
		entry := &batch[i]
		switch entry.EntryTrigger {
		case NetTriggerConnected, NetTriggerListening:
			entry.entrySocket.socketConnectedVisible = true
		case NetTriggerAccepted:
			if s.NetSocketIndexValid(entry.EntryDetail) {
				s.netSockets[entry.EntryDetail].socketConnectedVisible = true
			}
		case NetTriggerSent:
			entry.entrySocket.socketSending = false
			s.netSendNoWait(entry.entrySocket)
		case NetTriggerReceived:
			if entry.entrySocket.socketKind == netSocketKindUDP {
				entry.EntryPeer = s.netPeers.PeerFind(entry.entryAddress, true)
			}
		}
	}
	s.NetUpdateWork += int64(len(batch))
}

// netEntryCompare orders entries by socket index.
func netEntryCompare(a, b NetEntry) int {
	return int(a.EntrySocketIndex) - int(b.EntrySocketIndex)
}

// netEntryAdd appends entry to the batch.
func (s *NetState) netEntryAdd(entry NetEntry) {
	s.netBatch[s.netBatchCount] = entry
	s.netBatchCount++
}

// netAcceptedBind gives each accepted connection of the batch the lowest
// free socket index, in the order of the listener socket indexes and then of acceptance,
// so the socket indexes depend only on what each listener accepted. A connection
// that finds no socket index is closed and its entry is an error of the listener.
func (s *NetState) netAcceptedBind() {
	batch := s.netBatch[:s.netBatchCount]
	slices.SortStableFunc(batch, netEntryCompare)
	for i := range batch {
		entry := &batch[i]
		if entry.EntryTrigger != NetTriggerAccepted {
			continue
		}
		accepted := entry.entrySocket
		entry.entrySocket = s.netSockets[entry.EntrySocketIndex]
		socketIndex := s.netSocketIndexTake()
		if socketIndex == 0 {
			s.netMutex.Lock()
			accepted.socketClosedByProgram = true
			s.netMutex.Unlock()
			close(accepted.socketQuit)
			close(accepted.socketWriterWake)
			accepted.socketStream.Close()
			entry.EntryTrigger, entry.EntryDetail = NetTriggerError, int32(NetErrorSocketTableFull)
			continue
		}
		accepted.socketIndex = socketIndex
		s.netSockets[socketIndex] = accepted
		entry.EntryDetail = socketIndex
	}
	// The data and close entries of a connection accepted in this batch
	// were added before it had a socket index. Those of a connection that found
	// none are dropped.
	kept := 0
	for i := range batch {
		entry := batch[i]
		if entry.EntrySocketIndex == 0 {
			entry.EntrySocketIndex = entry.entrySocket.socketIndex
		}
		if entry.EntrySocketIndex != 0 {
			batch[kept] = entry
			kept++
		}
	}
	s.netBatchCount = kept
	s.NetUpdateWork += int64(len(batch))
}

// netTouchedFree frees the ring bytes of the batch before and wakes the
// readers that wait for them.
func (s *NetState) netTouchedFree() {
	if s.netTouchedCount == 0 {
		return
	}
	s.netMutex.Lock()
	kept := 0
	for i := 0; i < s.netTouchedCount; i++ {
		socket := s.netTouched[i]
		s.netTouched[i] = nil
		if socket.socketReadPaused && !socket.socketClosedByProgram {
			s.netTouched[kept] = socket
			kept++
			continue
		}
		socket.socketRingUsed -= socket.socketVisibleBytes
		socket.socketVisibleBytes = 0
		socket.socketTouched = false
		select {
		case socket.socketSpaceReady <- struct{}{}:
		default:
		}
	}
	s.NetUpdateWork += int64(s.netTouchedCount)
	s.netTouchedCount = kept
	s.netMutex.Unlock()
}

// netSendFlush hands what each socket queued since the last update to its
// writer. It waits for a writer still sending the update before, unless
// NetWriteWaitSet turned that off for the socket. Only
// a peer that stopped reading makes a writer slow.
func (s *NetState) netSendFlush() {
	for i := 0; i < s.netSendCount; i++ {
		socketIndex := s.netSendList[i]
		socket := s.netSockets[socketIndex]
		if socket == nil {
			continue
		}
		socket.socketSendPending = false
		if socket.socketWriteNoWait {
			s.netSendNoWait(socket)
			continue
		}
		if s.netMode != NetModeReplay {
			s.netWriterHandoff(socket, false)
		}
		socket.socketSendSizeBytes = 0
	}
	s.NetUpdateWork += int64(s.netSendCount)
	s.netSendCount = 0
}

// netTimeoutFire adds the timeout entry of socket index.
func (s *NetState) netTimeoutFire(socketIndex int32) {
	socket := s.netSockets[socketIndex]
	if socket != nil {
		s.netEntryAdd(NetEntry{EntrySocketIndex: socketIndex, EntryTrigger: NetTriggerTimeout, entrySocket: socket})
	}
}

// NetArrivalsPending returns how many events wait on the arrival channel for
// the next update.
func (s *NetState) NetArrivalsPending() int {
	return len(s.netArrivals)
}
