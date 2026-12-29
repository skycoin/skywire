package networkbatch

// NetWriteWaitSet says whether an update waits for the peer of socketIndex to
// take what was written. Without the wait a peer that stops reading holds up
// no other socket: NetWrite takes one send buffer while the one before it is
// sent, then 0 bytes, until a NetTriggerSent entry. It reports false for a
// socket that is not a TCP connection or was written to before.
func (s *NetState) NetWriteWaitSet(socketIndex int32, wait bool) bool {
	if !s.NetSocketIndexValid(socketIndex) {
		return false
	}
	socket := s.netSockets[socketIndex]
	if socket.socketKind != netSocketKindTCPStream || socket.socketWritten {
		return false
	}
	socket.socketWriteNoWait = !wait
	return true
}

// NetReadPauseSet stops or resumes the reads of a TCP connection. A paused
// socket still shows what arrived before, at most one receive ring, and TCP
// then slows the peer. It reports false for any other socket.
func (s *NetState) NetReadPauseSet(socketIndex int32, paused bool) bool {
	if !s.NetSocketIndexValid(socketIndex) || s.netSockets[socketIndex].socketKind != netSocketKindTCPStream {
		return false
	}
	s.netMutex.Lock()
	s.netSockets[socketIndex].socketReadPaused = paused
	s.netMutex.Unlock()
	return true
}

// netSendNoWait hands the writer what is queued, unless it still sends the
// buffer before. The writer is idle then, so the handoff does not wait.
func (s *NetState) netSendNoWait(socket *netSocket) {
	if socket.socketSending || socket.socketSendSizeBytes == 0 {
		return
	}
	socket.socketSending = true
	if s.netMode != NetModeReplay {
		s.netWriterHandoff(socket, false)
	}
	socket.socketSendSizeBytes = 0
}
