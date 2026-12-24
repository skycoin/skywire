// Copyright 2026 The gVisor Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package ip

import (
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

// SegmentCoalescedTCP splits pkt, a TCP packet that receive offload coalesced
// from segments of pkt.GROSegmentSize payload bytes, into new packets of at
// most that payload size.
//
// pkt's network header must be set and be directly followed by the TCP
// header, which may already be parsed into pkt's transport header. Each
// segment gets copies of both headers with its sequence number, flags and
// checksum updated; FIN and PSH are kept only on the last segment and CWR only
// on the first. updateNetworkHeader is then called with the segment's index and
// network header, and the length of its TCP header and payload. It must update
// the network header's length and checksum, and any field that differs per
// segment, such as the IPv4 ID.
//
// Each segment is passed to write as soon as it is built and released after
// write returns, so at most one segment exists at a time. Segmentation stops
// at the first error from write.
//
// It returns ok false, without calling write, if pkt.GROSegmentSize is below
// header.TCPMinimumMSS, if pkt has no valid TCP header, or if a segment's TCP
// header and payload would exceed maxTransportLen.
// Otherwise it returns ok true, the number of segments written, and the number
// not written, which includes the one that failed.
func SegmentCoalescedTCP(pkt *stack.PacketBuffer, maxTransportLen uint32, reserveHeaderBytes int, updateNetworkHeader func(i int, netHdr []byte, transportLen int), write func(*stack.PacketBuffer) tcpip.Error) (sent, remain int, ok bool, err tcpip.Error) {
	mss := int(pkt.GROSegmentSize)
	if mss < header.TCPMinimumMSS {
		return 0, 0, false, nil
	}

	b := pkt.TransportHeader().Slice()
	parsed := len(b) != 0
	if !parsed {
		var pulled bool
		if b, pulled = pkt.Data().PullUp(header.TCPMinimumSize); !pulled {
			return 0, 0, false, nil
		}
		if b, pulled = pkt.Data().PullUp(int(header.TCP(b).DataOffset())); !pulled {
			return 0, 0, false, nil
		}
	}
	if len(b) < header.TCPMinimumSize || int(header.TCP(b).DataOffset()) != len(b) {
		return 0, 0, false, nil
	}
	if uint32(len(b)+mss) > maxTransportLen {
		return 0, 0, false, nil
	}
	var tcpHdrBuf [header.TCPHeaderMaximumSize]byte
	tcpHdr := header.TCP(tcpHdrBuf[:copy(tcpHdrBuf[:], b)])

	// Read the network header before ToBuffer shares pkt's chunks, since
	// slicing a header after that would make pkt copy the chunk.
	net := pkt.Network()
	pseudoXsum := header.PseudoHeaderChecksum(header.TCPProtocolNumber, net.SourceAddress(), net.DestinationAddress(), 0)
	netHdr := pkt.NetworkHeader().Slice()
	payload := pkt.Data().ToBuffer()
	defer payload.Release()
	if !parsed {
		payload.TrimFront(int64(len(tcpHdr)))
	}
	total := (int(payload.Size()) + mss - 1) / mss

	seq := tcpHdr.SequenceNumber()
	flags := tcpHdr.Flags()
	for i := 0; payload.Size() > 0; i++ {
		n := min(mss, int(payload.Size()))
		data := payload.Clone()
		data.Truncate(int64(n))
		payload.TrimFront(int64(n))

		seg := stack.NewPacketBuffer(stack.PacketBufferOptions{
			ReserveHeaderBytes: reserveHeaderBytes + len(netHdr) + len(tcpHdr),
			Payload:            data,
			IsForwardedPacket:  true,
		})
		seg.Mark = pkt.Mark
		seg.Hash = pkt.Hash
		seg.InputNICID = pkt.InputNICID

		segFlags := flags
		if i != 0 {
			segFlags &^= header.TCPFlagCwr
		}
		if payload.Size() != 0 {
			segFlags &^= header.TCPFlagFin | header.TCPFlagPsh
		}
		segTCP := header.TCP(seg.TransportHeader().Push(len(tcpHdr)))
		copy(segTCP, tcpHdr)
		segTCP.SetSequenceNumber(seq + uint32(i*mss))
		segTCP.SetFlags(uint8(segFlags))
		seg.TransportProtocolNumber = header.TCPProtocolNumber

		segNetHdr := seg.NetworkHeader().Push(len(netHdr))
		copy(segNetHdr, netHdr)
		seg.NetworkProtocolNumber = pkt.NetworkProtocolNumber
		updateNetworkHeader(i, segNetHdr, len(tcpHdr)+n)

		xsum := checksum.Combine(pseudoXsum, uint16(len(tcpHdr)+n))
		xsum = checksum.Combine(xsum, seg.Data().Checksum())
		segTCP.SetChecksum(0)
		segTCP.SetChecksum(^segTCP.CalculateChecksum(xsum))

		writeErr := write(seg)
		seg.DecRef()
		if writeErr != nil {
			return i, total - i, true, writeErr
		}
	}
	return total, 0, true, nil
}
