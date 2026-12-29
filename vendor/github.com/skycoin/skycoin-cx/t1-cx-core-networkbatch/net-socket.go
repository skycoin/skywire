// VIOLATION HOST-051: N, reads and writes sockets of the host in goroutines.
// cx-host-abi.tcp-socket_bytes-send replaces it.

package networkbatch

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"time"
	"unsafe"
)

// netSocket is one open socket. It is made when the socket opens, so the
// goroutines that read and write it may outlive its socket index, and a socket index
// reused after a close never meets an event of the old socket.
type netSocket struct {
	socketKind  netSocketKind
	socketIndex int32
	// socketAddress holds the address a TCP socket dials, the first
	// socketAddressSizeBytes of it, for the dial goroutine.
	socketAddress          [NetAddressLengthMaximum]byte
	socketAddressSizeBytes int

	socketStream   net.Conn
	socketListener net.Listener
	socketPacket   *net.UDPConn
	// socketQuit is closed when the program closes the socket index. A goroutine
	// of the socket then posts nothing more.
	socketQuit chan struct{}

	// socketRing receives the payloads. socketRingWrite belongs to the
	// reader, socketRingUsed to netMutex. The bytes are freed in arrival
	// order, so the oldest are always the next to free.
	socketRing      []byte
	socketRingWrite int
	socketRingUsed  int
	// socketSpaceReady wakes a reader waiting for ring space.
	socketSpaceReady chan struct{}
	// socketDatagram receives one UDP datagram before it is copied into the
	// ring.
	socketDatagram []byte

	// socketVisibleBytes are the ring bytes of the visible batch, freed at
	// the next update. socketTouched lists the socket in netTouched once.
	socketVisibleBytes int
	socketTouched      bool

	// socketDropped counts UDP datagrams dropped since the last dropped
	// entry, under netMutex.
	socketDropped int32

	// The program writes socketSend and the writer goroutine socketFlush.
	// An update swaps them when the writer holds the idle token.
	socketSend          []byte
	socketSendSizeBytes int
	socketFlush         []byte
	socketWriterWake    chan struct{}
	socketWriterIdle    chan struct{}
	socketWriterStart   bool
	socketClosing       bool
	socketSendPending   bool

	// socketWriteNoWait makes an update leave a busy writer alone, set before
	// the first write. socketSending is true from a handoff until the program
	// sees its NetTriggerSent, so it depends only on the batches.
	socketWriteNoWait bool
	socketWritten     bool
	socketSending     bool
	// socketReadPaused keeps the ring bytes of the socket until it is false.
	socketReadPaused bool

	// socketConnectedVisible is set when the program has seen the socket
	// connected, accepted or bound. Writes before it are refused.
	socketConnectedVisible bool
	socketClosedByProgram  bool
}

// netSocketIndexTake returns the lowest free socket index, or 0 when the table is full.
// Only the program takes and frees socket indexes, so the numbers are a function of
// the program and its batches.
func (s *NetState) netSocketIndexTake() int32 {
	for socketIndex := int32(1); socketIndex < NetSocketCountMax; socketIndex++ {
		if s.netSockets[socketIndex] == nil {
			return socketIndex
		}
	}
	return 0
}

// netSocketNew makes a socket of kind. A replay socket has no buffers.
func (s *NetState) netSocketNew(kind netSocketKind) *netSocket {
	socket := &netSocket{socketKind: kind, socketQuit: make(chan struct{})}
	if s.netMode == NetModeReplay || kind == netSocketKindTCPListener {
		return socket
	}
	socket.socketRing = make([]byte, NetRingSizeBytes)
	socket.socketSpaceReady = make(chan struct{}, 1)
	socket.socketSend = make([]byte, 0, NetSendSizeBytes)
	socket.socketFlush = make([]byte, 0, NetSendSizeBytes)
	socket.socketWriterWake = make(chan struct{}, 1)
	socket.socketWriterIdle = make(chan struct{}, 1)
	if kind == netSocketKindUDP {
		socket.socketDatagram = make([]byte, NetDatagramSizeMax)
	}
	return socket
}

// netSocketClose is NetClose. A close that is not graceful drops what the
// program queued and does not wait for the writer, as a run stops.
func (s *NetState) netSocketClose(socketIndex int32, graceful bool) bool {
	if !s.NetSocketIndexValid(socketIndex) {
		return false
	}
	socket := s.netSockets[socketIndex]
	s.netSockets[socketIndex] = nil
	s.netTimers.TimerStop(socketIndex)
	s.netMutex.Lock()
	socket.socketClosedByProgram = true
	writerStarted := socket.socketWriterStart
	s.netMutex.Unlock()
	close(socket.socketQuit)
	if s.netMode == NetModeReplay {
		return true
	}
	if socket.socketListener != nil {
		socket.socketListener.Close()
	}
	if writerStarted && graceful && socket.socketWriteNoWait {
		go s.netCloseNoWait(socket)
		return true
	}
	if writerStarted && graceful && s.netWriterHandoff(socket, true) {
		return true
	}
	if writerStarted {
		close(socket.socketWriterWake)
	}
	s.netMutex.Lock()
	stream, packet := socket.socketStream, socket.socketPacket
	s.netMutex.Unlock()
	if stream != nil {
		stream.Close()
	}
	if packet != nil {
		packet.Close()
	}
	return true
}

// netCloseSendSeconds is how long a closed socket that does not wait may
// still send what the program wrote.
const netCloseSendSeconds = 30

// netCloseNoWait closes socket when its peer took the rest, or after
// netCloseSendSeconds, without holding up the program.
func (s *NetState) netCloseNoWait(socket *netSocket) {
	deadlineErr := socket.socketStream.SetWriteDeadline(time.Now().Add(netCloseSendSeconds * time.Second))
	if deadlineErr != nil || !s.netWriterHandoff(socket, true) {
		close(socket.socketWriterWake)
		socket.socketStream.Close()
	}
}

// NetTCPListen opens a TCP listener on address and returns its socket index, or
// 0 when the socket index table is full. The bind result is the listening entry,
// with the port, or an error entry of the next update.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
// VIOLATION STRHOT-339: B, net.Listen takes the address as a string, a view of the program bytes, #508.
func (s *NetState) NetTCPListen(address []byte) int32 {
	socketIndex := s.netSocketIndexTake()
	if socketIndex == 0 {
		return 0
	}
	socket := s.netSocketNew(netSocketKindTCPListener)
	socket.socketIndex = socketIndex
	s.netSockets[socketIndex] = socket
	if s.netMode == NetModeReplay {
		return socketIndex
	}
	listener, err := netTCPListenerOpen(unsafe.String(unsafe.SliceData(address), len(address)))
	if err != nil {
		s.netLocalPost(netArrival{arrivalSocket: socket, arrivalTrigger: NetTriggerError, arrivalDetail: int32(netErrorOf(err))})
		return socketIndex
	}
	socket.socketListener = listener
	s.netLocalPost(netArrival{arrivalSocket: socket, arrivalTrigger: NetTriggerListening, arrivalDetail: int32(netPortOf(listener.Addr()))})
	go s.netTCPAcceptLoop(socket)
	return socketIndex
}

// NetTCPDial starts a TCP connection to address and returns its socket index, or 0
// when the socket index table is full. The result is the connected entry or an
// error entry of a later update.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func (s *NetState) NetTCPDial(address []byte) int32 {
	socketIndex := s.netSocketIndexTake()
	if socketIndex == 0 {
		return 0
	}
	socket := s.netSocketNew(netSocketKindTCPStream)
	socket.socketIndex = socketIndex
	s.netSockets[socketIndex] = socket
	if s.netMode == NetModeReplay {
		return socketIndex
	}
	if len(address) > len(socket.socketAddress) {
		s.netLocalPost(netArrival{arrivalSocket: socket, arrivalTrigger: NetTriggerError, arrivalDetail: int32(NetErrorAddress)})
		return socketIndex
	}
	socket.socketAddressSizeBytes = copy(socket.socketAddress[:], address)
	go s.netTCPDialRun(socket)
	return socketIndex
}

// NetUDPListen opens a UDP socket bound to address and returns its socket index, or
// 0 when the socket index table is full. The bind result is the listening entry or
// an error entry of the next update.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func (s *NetState) NetUDPListen(address []byte) int32 {
	return s.netUDPOpen(address, false)
}

// NetUDPDial opens a UDP socket whose writes go to address, through NetWrite,
// and returns its socket index, or 0 when the socket index table is full. The result is
// the connected entry or an error entry of the next update.
// VIOLATION VMALLOC-018: a system library call allocates in Go and the OS, #407.
func (s *NetState) NetUDPDial(address []byte) int32 {
	return s.netUDPOpen(address, true)
}

// netUDPOpen is NetUDPListen and NetUDPDial.
// VIOLATION STRHOT-343: B, net.ResolveUDPAddr takes the address as a string, a view of the program bytes, #508.
func (s *NetState) netUDPOpen(address []byte, dial bool) int32 {
	socketIndex := s.netSocketIndexTake()
	if socketIndex == 0 {
		return 0
	}
	socket := s.netSocketNew(netSocketKindUDP)
	socket.socketIndex = socketIndex
	s.netSockets[socketIndex] = socket
	if s.netMode == NetModeReplay {
		return socketIndex
	}
	var packet *net.UDPConn
	var err error
	view := unsafe.String(unsafe.SliceData(address), len(address))
	if dial {
		var remote *net.UDPAddr
		if remote, err = net.ResolveUDPAddr("udp", view); err == nil {
			packet, err = net.DialUDP("udp", nil, remote)
		}
	} else {
		var local *net.UDPAddr
		if local, err = net.ResolveUDPAddr("udp", view); err == nil {
			packet, err = net.ListenUDP("udp", local)
		}
	}
	if err != nil {
		s.netLocalPost(netArrival{arrivalSocket: socket, arrivalTrigger: NetTriggerError, arrivalDetail: int32(netErrorOf(err))})
		return socketIndex
	}
	socket.socketPacket = packet
	s.netWriterStart(socket)
	trigger, detail := NetTriggerConnected, int32(0)
	if !dial {
		trigger, detail = NetTriggerListening, int32(netPortOf(packet.LocalAddr()))
	}
	s.netLocalPost(netArrival{arrivalSocket: socket, arrivalTrigger: trigger, arrivalDetail: detail})
	go s.netUDPReadLoop(socket)
	return socketIndex
}

// NetUDPPeerResolve returns the peer of the numeric address, such as
// 127.0.0.1:9000, adding it to the peer table, or 0 when it does not parse or
// the table is full.
// VIOLATION STRHOT-344: B, netip.ParseAddrPort takes the address as a string, a view of the program bytes, #508.
func (s *NetState) NetUDPPeerResolve(address []byte) int32 {
	parsed, err := netip.ParseAddrPort(unsafe.String(unsafe.SliceData(address), len(address)))
	if err != nil {
		return 0
	}
	return s.netPeers.PeerFind(netip.AddrPortFrom(parsed.Addr().Unmap(), parsed.Port()), true)
}

// netPortOf returns the port of a bound address.
func netPortOf(address net.Addr) int {
	switch bound := address.(type) {
	case *net.TCPAddr:
		return bound.Port
	case *net.UDPAddr:
		return bound.Port
	}
	return 0
}

// netErrorOf returns the NetError of err.
func netErrorOf(err error) NetError {
	var addressError *net.AddrError
	var dnsError *net.DNSError
	var parseError *net.ParseError
	switch {
	case errors.Is(err, os.ErrDeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		return NetErrorTimeout
	case errors.As(err, &addressError), errors.As(err, &dnsError), errors.As(err, &parseError):
		return NetErrorAddress
	case errors.Is(err, netErrnoRefused):
		return NetErrorRefused
	case errors.Is(err, netErrnoReset), errors.Is(err, netErrnoBrokenPipe):
		return NetErrorReset
	case errors.Is(err, netErrnoAddressInUse):
		return NetErrorAddressInUse
	}
	return NetErrorOther
}

// netTCPDialRun connects socket, then reads it. The writer starts before
// the connected entry is posted, so it runs when the program can write.
// VIOLATION STRHOT-347: B, net.Dialer.Dial takes the address as a string, a view of the socket's address bytes, in the dial goroutine, #508.
func (s *NetState) netTCPDialRun(socket *netSocket) {
	stream, err := netTCPStreamOpen(unsafe.String(&socket.socketAddress[0], socket.socketAddressSizeBytes))
	if err != nil {
		s.netArrivalSend(socket, netArrival{arrivalSocket: socket, arrivalTrigger: NetTriggerError, arrivalDetail: int32(netErrorOf(err))})
		return
	}
	s.netMutex.Lock()
	if socket.socketClosedByProgram {
		s.netMutex.Unlock()
		stream.Close()
		return
	}
	socket.socketStream = stream
	s.netMutex.Unlock()
	if !s.netWriterStart(socket) {
		stream.Close()
		return
	}
	if !s.netArrivalSend(socket, netArrival{arrivalSocket: socket, arrivalTrigger: NetTriggerConnected}) {
		return
	}
	s.netTCPReadLoop(socket)
}

// netTCPAcceptLoop accepts connections until the listener closes. Each
// accepted entry is posted before the reader of the connection starts, so
// it comes first in the arrival order.
func (s *NetState) netTCPAcceptLoop(listener *netSocket) {
	for {
		stream, err := listener.socketListener.Accept()
		if err != nil {
			s.netArrivalSend(listener, netArrival{arrivalSocket: listener, arrivalTrigger: NetTriggerError, arrivalDetail: int32(netErrorOf(err))})
			return
		}
		accepted := s.netSocketNew(netSocketKindTCPStream)
		accepted.socketStream = stream
		s.netWriterStart(accepted)
		if !s.netArrivalSend(listener, netArrival{arrivalSocket: listener, arrivalTrigger: NetTriggerAccepted, arrivalAccepted: accepted}) {
			close(accepted.socketWriterWake)
			stream.Close()
			return
		}
		go s.netTCPReadLoop(accepted)
	}
}

// netTCPReadLoop reads socket into its ring until it closes. A full ring
// stops it until an update frees bytes, and TCP then slows the peer.
func (s *NetState) netTCPReadLoop(socket *netSocket) {
	for {
		s.netMutex.Lock()
		for socket.socketRingUsed == len(socket.socketRing) {
			s.netMutex.Unlock()
			select {
			case <-socket.socketSpaceReady:
			case <-socket.socketQuit:
				return
			}
			s.netMutex.Lock()
		}
		start := socket.socketRingWrite
		span := min(len(socket.socketRing)-socket.socketRingUsed, len(socket.socketRing)-start)
		s.netMutex.Unlock()
		read, err := socket.socketStream.Read(socket.socketRing[start : start+span])
		if read > 0 {
			s.netMutex.Lock()
			socket.socketRingUsed += read
			s.netMutex.Unlock()
			socket.socketRingWrite = (start + read) % len(socket.socketRing)
			if !s.netArrivalSend(socket, netArrival{arrivalSocket: socket, arrivalTrigger: NetTriggerReceived, arrivalOffset: int32(start), arrivalSizeBytes: int32(read)}) {
				return
			}
		}
		if err != nil {
			arrival := netArrival{arrivalSocket: socket, arrivalTrigger: NetTriggerClosed}
			if !errors.Is(err, io.EOF) {
				arrival.arrivalTrigger, arrival.arrivalDetail = NetTriggerError, int32(netErrorOf(err))
			}
			s.netArrivalSend(socket, arrival)
			return
		}
	}
}

// netUDPReadLoop reads datagrams into the ring until the socket closes. A
// datagram that does not fit in the ring or the channel is dropped and
// counted for the dropped entry of the next update.
func (s *NetState) netUDPReadLoop(socket *netSocket) {
	ring := socket.socketRing
	for {
		read, peer, err := socket.socketPacket.ReadFromUDPAddrPort(socket.socketDatagram)
		if err != nil {
			select {
			case <-socket.socketQuit:
				return
			default:
			}
			if errors.Is(err, net.ErrClosed) {
				return
			}
			// A dialed UDP socket reads the ICMP error of an earlier write.
			if !s.netArrivalSend(socket, netArrival{arrivalSocket: socket, arrivalTrigger: NetTriggerError, arrivalDetail: int32(netErrorOf(err))}) {
				return
			}
			continue
		}
		s.netMutex.Lock()
		if read > len(ring)-socket.socketRingUsed {
			s.netDroppedAdd(socket)
			s.netMutex.Unlock()
			continue
		}
		start := socket.socketRingWrite
		copied := copy(ring[start:], socket.socketDatagram[:read])
		copy(ring, socket.socketDatagram[copied:read])
		socket.socketRingUsed += read
		s.netMutex.Unlock()
		arrival := netArrival{arrivalSocket: socket, arrivalTrigger: NetTriggerReceived, arrivalOffset: int32(start), arrivalSizeBytes: int32(read), arrivalPeer: netip.AddrPortFrom(peer.Addr().Unmap(), peer.Port())}
		select {
		case s.netArrivals <- arrival:
			socket.socketRingWrite = (start + read) % len(ring)
		case <-socket.socketQuit:
			return
		default:
			s.netMutex.Lock()
			socket.socketRingUsed -= read
			s.netDroppedAdd(socket)
			s.netMutex.Unlock()
		}
	}
}

// netDroppedAdd counts a dropped datagram of socket, under netMutex.
func (s *NetState) netDroppedAdd(socket *netSocket) {
	socket.socketDropped++
	if socket.socketDropped == 1 {
		s.netDroppedList[s.netDroppedCount] = socket
		s.netDroppedCount++
	}
}

// netWriterStart starts the writer of socket, idle, and reports false when
// the program closed the socket first.
func (s *NetState) netWriterStart(socket *netSocket) bool {
	s.netMutex.Lock()
	if socket.socketClosedByProgram {
		s.netMutex.Unlock()
		return false
	}
	socket.socketWriterStart = true
	s.netMutex.Unlock()
	socket.socketWriterIdle <- struct{}{}
	go s.netWriteLoop(socket)
	return true
}

// netWriterHandoff waits for the writer of socket to be idle and hands it
// what the program queued. With closing the writer closes the socket after.
// It reports false, with nothing handed over, when the host stopped the
// program while the writer was still sending.
func (s *NetState) netWriterHandoff(socket *netSocket, closing bool) bool {
	select {
	case <-socket.socketWriterIdle:
	default:
		select {
		case <-socket.socketWriterIdle:
		case <-s.netStop:
			return false
		}
	}
	socket.socketClosing = closing
	socket.socketSend, socket.socketFlush = socket.socketFlush[:0], socket.socketSend
	socket.socketWriterWake <- struct{}{}
	return true
}

// netWriteLoop writes each handed off buffer. After a failed write it posts
// the error once and discards the rest. It closes the socket after the last
// buffer when the program closed the socket index.
func (s *NetState) netWriteLoop(socket *netSocket) {
	failed := false
	for range socket.socketWriterWake {
		flush := socket.socketFlush
		var err error
		switch {
		case failed:
		case socket.socketKind == netSocketKindUDP:
			err = netDatagramsWrite(socket.socketPacket, flush)
		default:
			_, err = socket.socketStream.Write(flush)
		}
		if err != nil && !failed {
			failed = true
			s.netArrivalSend(socket, netArrival{arrivalSocket: socket, arrivalTrigger: NetTriggerError, arrivalDetail: int32(netErrorOf(err))})
		}
		if socket.socketClosing {
			if socket.socketStream != nil {
				socket.socketStream.Close()
			}
			if socket.socketPacket != nil {
				socket.socketPacket.Close()
			}
			return
		}
		socket.socketWriterIdle <- struct{}{}
		if socket.socketWriteNoWait {
			s.netArrivalSend(socket, netArrival{arrivalSocket: socket, arrivalTrigger: NetTriggerSent})
		}
	}
}

// netDatagramsWrite sends the datagrams netDatagramQueue framed.
func netDatagramsWrite(packet *net.UDPConn, frames []byte) error {
	for len(frames) >= netDatagramHeaderSizeBytes {
		address := netip.AddrPortFrom(netip.AddrFrom16([16]byte(frames[:16])).Unmap(), uint16(frames[16])<<8|uint16(frames[17]))
		payloadSizeBytes := int(frames[18])<<8 | int(frames[19])
		payload := frames[netDatagramHeaderSizeBytes : netDatagramHeaderSizeBytes+payloadSizeBytes]
		var err error
		if address.Port() == 0 {
			_, err = packet.Write(payload)
		} else {
			_, err = packet.WriteToUDPAddrPort(payload, address)
		}
		if err != nil {
			return err
		}
		frames = frames[netDatagramHeaderSizeBytes+payloadSizeBytes:]
	}
	return nil
}

// NetAddressLengthMaximum is the longest address a dialing socket keeps.
const NetAddressLengthMaximum = 320

// NetAddressAppend appends host and port to dst joined as Go's net package
// takes them, as net.JoinHostPort does, with a host that holds a colon in
// brackets.
func NetAddressAppend(dst []byte, host []byte, port int32) []byte {
	if bytes.IndexByte(host, ':') >= 0 {
		dst = append(dst, '[')
		dst = append(dst, host...)
		dst = append(dst, ']')
	} else {
		dst = append(dst, host...)
	}
	dst = append(dst, ':')
	return strconv.AppendInt(dst, int64(port), 10)
}
