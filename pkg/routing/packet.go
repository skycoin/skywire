// Package routing pkg/routing/packet.go c1-net-routing
package routing

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
)

// Packet defines generic packet recognized by all skywire visors.
// The unit of communication for routing/router is called packets.
// Packet format:
//
//	| type (byte) | route ID (uint32) | payload size (uint16) | payload (~) |
//	| 1[0:1]      | 4[1:5]            | 2[5:7]                | [7:~]       |
type Packet []byte

// Packet sizes and offsets.
const (
	// PacketHeaderSize represents the base size of a packet.
	// All rules should have at-least this size.
	PacketHeaderSize        = 7
	PacketTypeOffset        = 0
	PacketRouteIDOffset     = 1
	PacketPayloadSizeOffset = 5
	PacketPayloadOffset     = PacketHeaderSize
)

var (
	// ErrPayloadTooBig is returned when passed payload is too big (more than math.MaxUint16).
	ErrPayloadTooBig = errors.New("packet size exceeded")
	// ErrPayloadTooShort is returned for a packet that lacks fields of its type.
	ErrPayloadTooShort = errors.New("packet payload too short")
)

// PacketType represents packet purpose.
type PacketType byte

func (t PacketType) String() string {
	switch t {
	case DataPacket:
		return "DataPacket"
	case ClosePacket:
		return "ClosePacket"
	case KeepAlivePacket:
		return "KeepAlivePacket"
	case HandshakePacket:
		return "Handshake"
	case PingPacket:
		return "Ping"
	case PongPacket:
		return "Pong"
	case ErrorPacket:
		return "Error"
	case SACKPacket:
		return "SACK"
	case TransportPingPacket:
		return "TransportPing"
	case TransportPongPacket:
		return "TransportPong"
	case CascadeSetupPacket:
		return "CascadeSetup"
	case CascadeAckPacket:
		return "CascadeAck"
	case DHTPacket:
		return "DHT"
	case SetupRPCPacket:
		return "SetupRPC"
	case VisorRPCPacket:
		return "VisorRPC"
	case SkynetForwardPacket:
		return "SkynetForward"
	case AppDirectPacket:
		return "AppDirect"
	case DatagramPacket:
		return "Datagram"
	case TransportBwProbePacket:
		return "TransportBwProbe"
	case TransportBwAckPacket:
		return "TransportBwAck"
	case RepairPacket:
		return "Repair"
	case LegStatePacket:
		return "LegState"
	case DirectionPacket:
		return "Direction"
	case LegRehomePacket:
		return "LegRehome"
	default:
		return fmt.Sprintf("Unknown(%d)", t)
	}
}

// Known reports whether t is a packet type this build defines. It is the
// single place the wire-level "is this frame sane" checks ask, so a NEW packet
// type only has to be added to String() and to the bound below — see
// TestPacketTypeKnownTracksString, which fails when the two drift apart.
//
// It has to be kept current: the read loop used to compare against
// DirectionPacket directly, so every LegRehomePacket (added after it) was
// counted as a malformed frame and logged as "peer framing off" on both the
// intermediates and the exit.
func (t PacketType) Known() bool { return t <= LegRehomePacket }

// Possible PacketType values:
// - DataPacket      - Payload is just the underlying data.
// - ClosePacket     - Payload is a type CloseCode byte.
// - KeepAlivePacket - Payload is empty.
// - HandshakePacket - Payload is supportEncryptionVal byte.
// - PingPacket      - Payload is timestamp and throughput.
// - PongPacket      - Payload is timestamp.
// - ErrorPacket     - Payload is error.
const (
	DataPacket PacketType = iota
	ClosePacket
	KeepAlivePacket
	HandshakePacket
	PingPacket
	PongPacket
	ErrorPacket
	SACKPacket
	TransportPingPacket // transport-level ping (route ID = 0), payload: timestamp (8 bytes, unix nano)
	TransportPongPacket // transport-level pong (route ID = 0), payload: timestamp (8 bytes, echoed)
	CascadeSetupPacket  // cascade route setup (route ID = 0), payload: serialized CascadeSetup
	CascadeAckPacket    // cascade acknowledgment (route ID = 0), payload: serialized CascadeAck
	DHTPacket           // DHT RPC over transport (route ID = 0), payload: DHT message
	SetupRPCPacket      // RSN RPC relay over transport (route ID = 0), payload: virtual stream data
	VisorRPCPacket      // visor RPC over transport (route ID = 0), payload: virtual stream data
	SkynetForwardPacket // skynet port forwarding over direct transport (route ID = 0), virtual stream
	AppDirectPacket     // skywire-network app direct dial over direct transport (route ID = 0), virtual stream
	DatagramPacket      // faithful-UDP routed datagram (route ID > 0), payload: opaque bytes (AEAD-sealed at the DatagramRouteGroup layer). No sequence number — counter lives in the AEAD nonce (see RFC #2607).
	// TransportBwProbePacket is one packet of a back-to-back packet-pair
	// train (route ID = 0) used to estimate a transport's bottleneck
	// bandwidth from receive-side inter-arrival DISPERSION — a few KB, not a
	// saturating burst. Payload: probeID(u32) seq(u16) total(u16) + padding to
	// TransportBwProbeSize so the bottleneck link spaces consecutive packets.
	TransportBwProbePacket
	// TransportBwAckPacket carries the receiver's dispersion estimate back to
	// the prober (route ID = 0). Payload: probeID(u32) estBps(u64).
	TransportBwAckPacket
	// RepairPacket carries one FEC repair symbol for the mux data plane (route
	// ID > 0, same route group as the sequenced DataPackets it protects). Payload:
	// blockID(u32 BE) idx(u8) then the symbol bytes. When both edges advertise
	// CapFEC, the sender emits R repair packets per K-frame block onto its fast
	// legs; a receiver whose reorder frontier is gap-blocked reconstructs the
	// missing data frame from any K of the block's K+R symbols instead of waiting
	// for the slow leg. A peer without CapFEC never sees these and is unaffected.
	//
	// FORWARD-COMPAT (see #4270 RLNC note): the `idx` field ties a repair symbol
	// to a SPECIFIC known Cauchy generator row — i.e. this format assumes the
	// SENDER generated it (both ends share the generator, so no coefficients are
	// carried). A future hop-wise variant (an intermediate RECODING symbols, RLNC-
	// style) produces arbitrary linear combinations that must carry their own
	// coding vector; that is an ADDITIVE extension (a new packet type or an idx
	// sentinel selecting a coding-vector layout), NOT a break to this one — and the
	// decoder is already general (gfSolve solves any coefficient matrix). Keep the
	// symbol/block framing agnostic about WHO makes repair symbols so the hop-wise
	// path stays open without a format change.
	RepairPacket
	// LegStatePacket signals a mux leg's active/standby state to the REMOTE end
	// (route ID > 0, same route group as the leg it names — the packet is sent ON
	// that leg, so the leg is identified by the route ID it arrives stamped with,
	// exactly like an aux-leg HandshakePacket). Payload: one byte, 1 = standby,
	// 0 = active. Standby is otherwise a purely send-side decision, so on a
	// DOWNLOAD (the remote is the bulk sender) the remote would stripe across every
	// established leg — including ones this side has parked — head-of-line-stalling
	// the no-skip reorder buffer on the slowest. This packet mirrors the parking to
	// the sender so both ends stripe over the same active set. Gated by CapLegState;
	// a peer without it never receives one and keeps the send-side-only behavior.
	LegStatePacket
	// DirectionPacket pins (or releases) a unidirectional group's direction→
	// leg-class mapping — the LegState-style coordination the CapUniDir doc
	// promises for flips, applied to a MANUAL operator pin (route ID > 0, sent on
	// the group's primary leg). Payload: one byte — 0 = auto (release the pin, the
	// flip controller resumes), 1 = pin-default (initiator sends on the direct
	// leg / the download rides the multihop mux), 2 = pin-flipped (the swapped
	// mapping). Both ends must hold the same mapping or they send on the same leg
	// class; the receiver applies the pin too, so its flip controller does not
	// fight the sender's. The wire framing is length-prefixed and unknown types
	// fall through handlePacket harmlessly, so an OLD peer ignores this packet —
	// a pin against such a peer is best-effort local-only.
	DirectionPacket
	// LegRehomePacket moves a whole route CHAIN from one route group to another
	// between the same two visors, without a setup-node dial: both edges rewrite
	// the chain's single ConsumeRule from the standby group's descriptor to the
	// active group's, and the chain becomes one of the active group's mux legs
	// (route ID > 0 — it is sent ON the chain being moved, so the chain is
	// identified by the route the packet arrives on, exactly like an aux-leg
	// HandshakePacket). The intermediate hops carry no descriptor and are never
	// told. Payload: LegRehomeSize bytes, see MakeLegRehomePacket. Gated by
	// CapLegRehome; a peer without it never receives one. See
	// docs/design/leg-rehome.md.
	LegRehomePacket
)

// LegRehomeSize is the LegRehomePacket payload:
// nonce(8 BE) | flags(1) | srcPort(2 BE) | dstPort(2 BE).
const LegRehomeSize = 13

// LegRehomePacket payload flags.
const (
	// LegRehomeAck marks the exit's acceptance of a re-home request: its own
	// consume rule has been rewritten and the chain now belongs to the target
	// group on that side.
	LegRehomeAck byte = 0x01
	// LegRehomeCommit marks the initiator's third message, sent through the
	// TARGET group's rules once its own rewrite is done: the exit may promote
	// the adopted leg out of standby and start striping onto it.
	LegRehomeCommit byte = 0x02
	// LegRehomeRefused marks a refusal (no such target group, a different peer,
	// mux not enabled). Carried with LegRehomeAck cleared; both groups are left
	// exactly as they were.
	LegRehomeRefused byte = 0x04
	// LegRehomeSplit marks the REVERSE direction (router/leg_split.go): the
	// ports name a NEW standalone standby group of the INITIATOR, and the chain
	// the packet arrives on is to leave the group it belongs to and become that
	// group's only leg. Echoed on the ack and on a refusal, so an answer is
	// never mistaken for a forward re-home's.
	LegRehomeSplit byte = 0x08
	// LegRehomeAdopt marks a request to turn a LEG RESERVE (a split's group)
	// back into a stream-level tunnel (router/leg_adopt.go): the ports name the
	// INITIATOR's new tunnel descriptor, and the chain the packet arrives on
	// leaves its reserve group and becomes that tunnel's primary leg, to be
	// handshaked and accepted like a freshly set-up route group. Echoed on the
	// ack and on a refusal. A peer that predates it reads it as a forward
	// re-home naming a group that does not exist, and refuses.
	LegRehomeAdopt byte = 0x10
)

// FECRepairHdr is the fixed prefix of a RepairPacket payload: blockID(4) + idx(1)
// + symLen(2), followed by the repair symbol bytes. symLen is the block's adaptive
// erasure-symbol length, which the receiver needs to size the block for decoding.
const FECRepairHdr = 7

// TransportBwProbeSize is the on-wire size of each packet-pair probe packet.
// ~1400 B (sub-MTU) so consecutive packets are large enough to be spaced by
// the bottleneck link's serialization delay — the signal dispersion measures.
const TransportBwProbeSize = 1400

// TransportBwProbeHdr is the meaningful prefix of a probe payload:
// probeID(4) + seq(2) + total(2); the remainder is padding.
const TransportBwProbeHdr = 8

// TransportBwAckSize is the ack payload size: probeID(4) + estBps(8).
const TransportBwAckSize = 12

// Capability bitmap flags for extended handshake negotiation.
// Transmitted as a little-endian uint16 at HandshakePacket payload bytes 1-2.
const (
	CapMux     uint16 = 1 << 0 // Supports route multiplexing (sequenced DataPackets)
	CapSACK    uint16 = 1 << 1 // Supports SACK retransmission
	CapCascade uint16 = 1 << 2 // Supports cascade route setup protocol
	// CapPerFrameNoise: the peer supports per-frame AEAD inside the mux (each
	// sequenced DATA frame independently sealed with its sequence as the nonce),
	// so noise is no longer a stateful stream wrapper and the reorder buffer may
	// deliver out of order. When BOTH edges advertise it, the route-group
	// handshake also carries a piggybacked noise KK message (after the 3-byte
	// enc+caps prefix), and network.EncryptConn is bypassed.
	CapPerFrameNoise uint16 = 1 << 3
	// CapHOLRetx: the peer supports PROACTIVE head-of-line retransmit inside the
	// mux. When BOTH edges advertise it (and CapSACK, which it reuses), a receiver
	// whose reorder frontier has been gap-blocked for ~one fastest-live-leg RTT
	// prompts the sender with a SACK, and the sender immediately retransmits the
	// stuck frontier seq on its fastest live leg — bypassing the reactive
	// retxMinAge/reorderTimeout waits — so a single multi-leg download's stall is
	// bounded by a fast-leg RTT instead of collapsing below single-leg rate. It
	// adds NO new wire message (the existing SACK carries the frontier); a peer
	// without this bit cleanly falls back to the reactive SACK behavior.
	CapHOLRetx uint16 = 1 << 4
	// CapFEC: the peer supports forward-error-correction inside the mux. When BOTH
	// edges advertise it (and CapMux, which it requires), the sender groups K
	// consecutive sequenced DATA frames into a block and emits R RepairPackets on
	// its fast legs; a receiver whose reorder frontier is gap-blocked reconstructs
	// the missing data frame from any K of the block's K+R symbols (removing the
	// wait on the slow leg that striped the frame). Erasure recovery delay is then
	// bound by the FAST legs, not the slow one. A peer without this bit never
	// receives RepairPackets and falls back cleanly to reorder+SACK.
	CapFEC uint16 = 1 << 5
	// CapLegState: the peer supports leg active/standby signaling (LegStatePacket).
	// When BOTH edges advertise it (and CapMux, which it requires), the side that
	// parks/promotes a mux leg tells the other end, which mirrors the state on ITS
	// send side — so on a download the bulk sender stripes only across the legs the
	// receiver has kept active, instead of every established leg (the wide-mux
	// head-of-line stall). A peer without this bit never receives one and keeps the
	// prior send-side-only standby behavior.
	CapLegState uint16 = 1 << 6
	// CapUniDir: the peer supports UNIDIRECTIONAL per-leg send selection. When BOTH
	// edges advertise it (and CapMux), each end restricts its OWN send to legs
	// matching its direction — the initiator (upload/forward) sends on the DIRECT
	// (1-hop) leg, the acceptor (download/reverse) sends on the MULTIHOP mux legs —
	// so the light direction rides the low-latency direct transport and the heavy
	// direction aggregates over the mux, instead of both directions striping every
	// leg. Each end decides locally from its role + leg directness (no per-packet
	// signaling); the assignment can later be FLIPPED (heavy direction gets the
	// mux) via LegState-style coordination. A peer without the bit keeps striping
	// every leg both ways.
	CapUniDir uint16 = 1 << 7
	// CapLegRehome: the peer supports LEG RE-HOME — moving a standby route
	// group's whole built chain into an ACTIVE group as one of its mux legs, in
	// place, with no setup-node dial (LegRehomePacket). When BOTH edges advertise
	// it (and CapMux, which it requires), each edge rewrites that chain's single
	// consume rule from the standby group's descriptor to the active group's; the
	// descriptorless intermediate hops are untouched. It takes the bit
	// docs/design/shared-warm-route-pool.md Phase 3 reserved, and is the
	// incremental half of it: one chain still terminates in one consume rule, it
	// just changes owner. A peer without the bit never receives a LegRehomePacket
	// and the caller falls back to dialing a pool-sourced leg.
	CapLegRehome uint16 = 1 << 8
	// CapDeliveryCRC: the peer supports the in-mux DELIVERY check. When BOTH
	// edges advertise it (and CapMux, which it requires), every sequenced DATA
	// frame's payload becomes app_payload ‖ crc32c(seq_be ‖ app_payload) —
	// DeliveryCRCSize extra bytes, stamped before the per-frame AEAD seal so a
	// retransmit or an FEC reconstruction reproduces identical bytes. The
	// receiver verifies and strips the trailing 4 bytes at DELIVERY time (after
	// reordering, on the in-order path), so a reorder/flush defect that hands
	// the app the right bytes in the wrong order is caught in the router instead
	// of surfacing as an application hash failure. Per-frame AEAD already covers
	// wire corruption of ONE frame; this covers the reassembled run. A peer
	// without the bit is never stamped and never strips.
	CapDeliveryCRC uint16 = 1 << 9
)

// SeqSize is the byte size of the sequence number prepended to DataPacket
// payloads when mux mode is active.
const SeqSize = 4

// DeliveryCRCSize is the byte size of the CRC32C (Castagnoli) trailer appended
// to a sequenced DATA frame's payload when CapDeliveryCRC is negotiated.
const DeliveryCRCSize = 4

// SACKMaxWords bounds the SACK bitmap to the mux reorder window: each word
// acknowledges 64 sequences, so 32 words cover 2048 outstanding sequences —
// the receiver force-flushes its reorder buffer beyond that, so acking further
// is pointless. Keeps a SACK payload at most 5+32*8 = 261 bytes.
const SACKMaxWords = 32

// SACKMinPayloadSize is the smallest legal SACK payload:
// last_contiguous_seq (uint32) + word_count (uint8) = 5 bytes (zero words).
const SACKMinPayloadSize = 5

// SACKPayloadSize is retained for the wire-compat single-word (legacy 12-byte)
// SACK shape referenced by size-sensitive callers; the current encoder emits a
// variable-length body (see MakeSACKPacket).
const SACKPayloadSize = 12

// SACKDSACKFieldSize is the size of the optional trailing DSACK field appended by
// MakeSACKPacketWithDSACK: [flag:1][dsackSeq:4 BE]. A peer that predates the field
// reads exactly word_count words and ignores these trailing bytes.
const SACKDSACKFieldSize = 5

// sackDSACKFlag marks the trailing DSACK field as present (guards against a
// zero-padded or truncated read being misparsed as a DSACK of seq 0).
const sackDSACKFlag = 0x01

// CloseCode represents close code for ClosePacket.
type CloseCode byte

func (cc CloseCode) String() string {
	switch cc {
	case CloseRequested:
		return "Closing requested by visor"
	case CloseLegRetired:
		return "Single mux leg retired"
	default:
		return fmt.Sprintf("Unknown(%d)", byte(cc))
	}
}

const (
	// CloseRequested is used when a closing is requested by visor.
	CloseRequested CloseCode = iota
	// CloseLegRetired closes ONE leg of a multiplexed route group without
	// tearing down the whole group. Intermediary relays handle it exactly like
	// CloseRequested (delete the leg's intermediary rule, forward onward), so
	// they reclaim the retired leg's rules immediately instead of waiting out
	// the ~10-minute idle-rule GC. The DESTINATION endpoint treats it specially:
	// it prunes only the leg whose consume rule the packet arrived on and keeps
	// the route group (and its other legs) alive. A visor that predates this
	// code falls back to the default branch and closes the whole group, so a
	// source must only emit CloseLegRetired to peers known to support it (gated
	// separately from this receive-side handling, which is inert until a source
	// opts in).
	CloseLegRetired
)

// RouteID represents ID of a Route in a Packet.
type RouteID uint32

// MakeDataPacket constructs a new DataPacket.
// If payload size is more than uint16, MakeDataPacket returns an error.
func MakeDataPacket(id RouteID, payload []byte) (Packet, error) {
	if len(payload) > math.MaxUint16 {
		return Packet{}, ErrPayloadTooBig
	}

	packet := make([]byte, PacketHeaderSize+len(payload))

	packet[PacketTypeOffset] = byte(DataPacket)
	binary.BigEndian.PutUint32(packet[PacketRouteIDOffset:], uint32(id))
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], uint16(len(payload))) //nolint: gosec
	copy(packet[PacketPayloadOffset:], payload)

	return packet, nil
}

// MakeClosePacket constructs a new ClosePacket.
func MakeClosePacket(id RouteID, code CloseCode) Packet {
	packet := make([]byte, PacketHeaderSize+1)

	packet[PacketTypeOffset] = byte(ClosePacket)
	binary.BigEndian.PutUint32(packet[PacketRouteIDOffset:], uint32(id))
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], uint16(1))
	packet[PacketPayloadOffset] = byte(code)

	return packet
}

// MakeKeepAlivePacket constructs a new KeepAlivePacket.
func MakeKeepAlivePacket(id RouteID) Packet {
	packet := make([]byte, PacketHeaderSize)

	packet[PacketTypeOffset] = byte(KeepAlivePacket)
	binary.BigEndian.PutUint32(packet[PacketRouteIDOffset:], uint32(id))
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], uint16(0))

	return packet
}

// MakePingPacket constructs a new MakePingPacket.
func MakePingPacket(id RouteID, timestamp, throughput int64) Packet {
	packet := make([]byte, PacketHeaderSize+16)

	packet[PacketTypeOffset] = byte(PingPacket)
	binary.BigEndian.PutUint32(packet[PacketRouteIDOffset:], uint32(id))
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], uint16(16))
	binary.BigEndian.PutUint64(packet[PacketPayloadOffset:], uint64(timestamp))    //nolint: gosec
	binary.BigEndian.PutUint64(packet[PacketPayloadOffset+8:], uint64(throughput)) //nolint: gosec

	return packet
}

// MakePongPacket constructs a new PongPacket.
func MakePongPacket(id RouteID, timestamp int64) Packet {
	packet := make([]byte, PacketHeaderSize+16)

	packet[PacketTypeOffset] = byte(PongPacket)
	binary.BigEndian.PutUint32(packet[PacketRouteIDOffset:], uint32(id))
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], uint16(16))
	binary.BigEndian.PutUint64(packet[PacketPayloadOffset:], uint64(timestamp)) //nolint: gosec

	return packet
}

// MakeHandshakePacket constructs a new HandshakePacket with capability bitmap.
// Payload layout: [encryption flag (1 byte)][capabilities (2 bytes, little-endian)]
// Old visors only read byte 0 and ignore the rest, so this is backward compatible.
func MakeHandshakePacket(id RouteID, supportEncryption bool, capabilities uint16) Packet {
	packet := make([]byte, PacketHeaderSize+3)

	supportEncryptionVal := byte(1)
	if !supportEncryption {
		supportEncryptionVal = 0
	}

	packet[PacketTypeOffset] = byte(HandshakePacket)
	binary.BigEndian.PutUint32(packet[PacketRouteIDOffset:], uint32(id))
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], uint16(3))
	packet[PacketPayloadOffset] = supportEncryptionVal
	binary.LittleEndian.PutUint16(packet[PacketPayloadOffset+1:], capabilities)

	return packet
}

// MakeHandshakePacketRaw constructs a HandshakePacket with an arbitrary payload.
// Used for forwarding handshake packets through intermediary nodes.
func MakeHandshakePacketRaw(id RouteID, payload []byte) Packet {
	packet := make([]byte, PacketHeaderSize+len(payload))

	packet[PacketTypeOffset] = byte(HandshakePacket)
	binary.BigEndian.PutUint32(packet[PacketRouteIDOffset:], uint32(id))
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], uint16(len(payload))) //nolint:gosec
	copy(packet[PacketPayloadOffset:], payload)

	return packet
}

// MakeDatagramPacket constructs a DatagramPacket. Faithful-UDP path:
// no sequence number, no reorder buffer, no SACK on the receive side.
// Loss is loss, ordering is best-effort, head-of-line blocking does
// not occur on the route group's read path. Payload is opaque to the
// router — the DatagramRouteGroup wraps it in a per-datagram AEAD
// (see RFC #2607 Stage 3) before this constructor is called, so what
// lands on the wire is ciphertext + the 8-byte nonce-counter prefix
// produced at that layer. This function is wire-format only.
//
// Returns ErrPayloadTooBig if the payload (after AEAD wrapping) does
// not fit in a single skywire frame. Callers should check the
// DatagramRouteGroup's MaxPayload() before constructing.
func MakeDatagramPacket(id RouteID, payload []byte) (Packet, error) {
	if len(payload) > math.MaxUint16 {
		return Packet{}, ErrPayloadTooBig
	}

	packet := make([]byte, PacketHeaderSize+len(payload))

	packet[PacketTypeOffset] = byte(DatagramPacket)
	binary.BigEndian.PutUint32(packet[PacketRouteIDOffset:], uint32(id))
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], uint16(len(payload))) //nolint:gosec
	copy(packet[PacketPayloadOffset:], payload)

	return packet, nil
}

// MakeSequencedDataPacket constructs a DataPacket with a 4-byte sequence number
// prepended to the payload. Used when mux mode is active.
func MakeSequencedDataPacket(id RouteID, seq uint32, payload []byte) (Packet, error) {
	totalPayload := SeqSize + len(payload)
	if totalPayload > math.MaxUint16 {
		return Packet{}, ErrPayloadTooBig
	}

	packet := make([]byte, PacketHeaderSize+totalPayload)

	packet[PacketTypeOffset] = byte(DataPacket)
	binary.BigEndian.PutUint32(packet[PacketRouteIDOffset:], uint32(id))
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], uint16(totalPayload)) //nolint:gosec
	binary.BigEndian.PutUint32(packet[PacketPayloadOffset:], seq)
	copy(packet[PacketPayloadOffset+SeqSize:], payload)

	return packet, nil
}

// SequenceNumber extracts the 4-byte sequence number from a sequenced DataPacket payload.
func (p Packet) SequenceNumber() uint32 {
	return binary.BigEndian.Uint32(p[PacketPayloadOffset:])
}

// DataPayloadAfterSeq returns the data payload after the sequence number prefix.
func (p Packet) DataPayloadAfterSeq() []byte {
	return p[PacketPayloadOffset+SeqSize:]
}

// MakeRepairPacket constructs a RepairPacket carrying one FEC repair symbol for
// route group id. Payload: blockID(u32 BE) idx(u8) symLen(u16 BE) symbol...
func MakeRepairPacket(id RouteID, blockID uint32, idx uint8, symLen int, symbol []byte) (Packet, error) {
	totalPayload := FECRepairHdr + len(symbol)
	if totalPayload > math.MaxUint16 || symLen > math.MaxUint16 {
		return Packet{}, ErrPayloadTooBig
	}

	packet := make([]byte, PacketHeaderSize+totalPayload)

	packet[PacketTypeOffset] = byte(RepairPacket)
	binary.BigEndian.PutUint32(packet[PacketRouteIDOffset:], uint32(id))
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], uint16(totalPayload)) //nolint:gosec
	binary.BigEndian.PutUint32(packet[PacketPayloadOffset:], blockID)
	packet[PacketPayloadOffset+4] = idx
	binary.BigEndian.PutUint16(packet[PacketPayloadOffset+5:], uint16(symLen)) //nolint:gosec
	copy(packet[PacketPayloadOffset+FECRepairHdr:], symbol)

	return packet, nil
}

// RepairBlockID extracts the FEC block ID from a RepairPacket.
func (p Packet) RepairBlockID() uint32 {
	return binary.BigEndian.Uint32(p[PacketPayloadOffset:])
}

// RepairIndex extracts the repair-symbol index (0..R-1) from a RepairPacket.
func (p Packet) RepairIndex() uint8 {
	return p[PacketPayloadOffset+4]
}

// RepairSymLen extracts the block's adaptive symbol length from a RepairPacket.
func (p Packet) RepairSymLen() int {
	return int(binary.BigEndian.Uint16(p[PacketPayloadOffset+5:]))
}

// RepairSymbol returns the repair symbol bytes of a RepairPacket.
func (p Packet) RepairSymbol() []byte {
	return p[PacketPayloadOffset+FECRepairHdr:]
}

// LegStatePayloadSize is the LegStatePacket payload: one byte (1=standby, 0=active).
const LegStatePayloadSize = 1

// MakeLegStatePacket constructs a LegStatePacket announcing that the leg it is
// sent on is now standby (true) or active (false) on this side, so the remote can
// mirror the state on its send side. id is the leg's next-hop route ID (the packet
// is sent ON that leg, exactly like an aux-leg handshake, so the leg is identified
// by the route it arrives on — no leg index is carried).
func MakeLegStatePacket(id RouteID, standby bool) Packet {
	packet := make([]byte, PacketHeaderSize+LegStatePayloadSize)
	packet[PacketTypeOffset] = byte(LegStatePacket)
	binary.BigEndian.PutUint32(packet[PacketRouteIDOffset:], uint32(id))
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], LegStatePayloadSize)
	if standby {
		packet[PacketPayloadOffset] = 1
	}
	return packet
}

// LegStateStandby reports whether a LegStatePacket announces standby (true) or
// active (false). A malformed/empty payload reads as active (the safe default —
// it never parks a leg the sender still wants to use).
func (p Packet) LegStateStandby() bool {
	payload := p.Payload()
	return len(payload) >= LegStatePayloadSize && payload[0] == 1
}

// MakeLegRehomePacket constructs a LegRehomePacket. id is the next-hop route ID
// of the chain being moved, so the packet rides that chain and each edge
// identifies it by the route it arrives on. srcPort/dstPort are the SENDER's own
// ports for the TARGET group; the receiver mirrors them onto the arriving
// chain's PK pair to find its own side of that group, which is what confines a
// re-home to two groups already joining the same two visors. nonce ties the
// request, the ack and the commit of one re-home together.
func MakeLegRehomePacket(id RouteID, nonce uint64, srcPort, dstPort Port, flags byte) Packet {
	packet := make([]byte, PacketHeaderSize+LegRehomeSize)
	packet[PacketTypeOffset] = byte(LegRehomePacket)
	binary.BigEndian.PutUint32(packet[PacketRouteIDOffset:], uint32(id))
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], LegRehomeSize)
	p := packet[PacketPayloadOffset:]
	binary.BigEndian.PutUint64(p[0:8], nonce)
	p[8] = flags
	binary.BigEndian.PutUint16(p[9:11], uint16(srcPort))
	binary.BigEndian.PutUint16(p[11:13], uint16(dstPort))
	return packet
}

// LegRehomeFields reads a LegRehomePacket payload. ok is false for a malformed
// or truncated one, which the receiver drops: a re-home never proceeds on a
// half-read instruction, since it would move a live chain to the wrong group.
func (p Packet) LegRehomeFields() (nonce uint64, srcPort, dstPort Port, flags byte, ok bool) {
	payload := p.Payload()
	if len(payload) < LegRehomeSize {
		return 0, 0, 0, 0, false
	}
	nonce = binary.BigEndian.Uint64(payload[0:8])
	flags = payload[8]
	srcPort = Port(binary.BigEndian.Uint16(payload[9:11]))
	dstPort = Port(binary.BigEndian.Uint16(payload[11:13]))
	return nonce, srcPort, dstPort, flags, true
}

// DirectionPacket payload modes: the direction→leg-class mapping an operator
// pins on a unidirectional (CapUniDir) group, or auto to release the pin.
const (
	// DirectionAuto releases a manual pin — the flip controller resumes on both
	// ends from the current mapping.
	DirectionAuto byte = 0
	// DirectionPinDefault pins the DEFAULT mapping: the initiator sends on the
	// DIRECT (1-hop) leg, the acceptor (the download) on the MULTIHOP mux legs.
	DirectionPinDefault byte = 1
	// DirectionPinFlipped pins the FLIPPED mapping: the initiator sends on the
	// multihop mux legs, the acceptor on the direct leg (upload gets the mux).
	DirectionPinFlipped byte = 2
)

// DirectionPayloadSize is the DirectionPacket payload: one mode byte.
const DirectionPayloadSize = 1

// MakeDirectionPacket constructs a DirectionPacket pinning (mode 1/2) or
// releasing (mode 0) the unidirectional direction→leg-class mapping, addressed
// to the route group the id belongs to. Sent on the group's primary leg; the
// receiver applies the same pin so both ends keep sending on disjoint classes.
func MakeDirectionPacket(id RouteID, mode byte) Packet {
	packet := make([]byte, PacketHeaderSize+DirectionPayloadSize)
	packet[PacketTypeOffset] = byte(DirectionPacket)
	binary.BigEndian.PutUint32(packet[PacketRouteIDOffset:], uint32(id))
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], DirectionPayloadSize)
	packet[PacketPayloadOffset] = mode
	return packet
}

// DirectionMode returns a DirectionPacket's mode byte (DirectionAuto /
// DirectionPinDefault / DirectionPinFlipped). A malformed/empty payload reads
// as DirectionAuto — the safe default (it never forces a mapping the sender
// did not ask for; at worst it releases a pin back to the controller).
func (p Packet) DirectionMode() byte {
	payload := p.Payload()
	if len(payload) < DirectionPayloadSize {
		return DirectionAuto
	}
	return payload[0]
}

// HandshakeCapabilities extracts the capability bitmap from an extended handshake payload.
// Returns 0 if the payload is too short (old visor).
func (p Packet) HandshakeCapabilities() uint16 {
	payload := p.Payload()
	if len(payload) >= 3 {
		return binary.LittleEndian.Uint16(payload[1:3])
	}
	return 0
}

// MakeHandshakePacketWithNoise builds a handshake packet whose payload is the
// standard [enc][caps] prefix followed by a piggybacked noise KK handshake
// message. Used only when CapPerFrameNoise is negotiated; a nil/empty noiseMsg
// yields the same 3-byte payload as MakeHandshakePacket.
func MakeHandshakePacketWithNoise(id RouteID, supportEncryption bool, capabilities uint16, noiseMsg []byte) Packet {
	payload := make([]byte, 3+len(noiseMsg))
	if supportEncryption {
		payload[0] = 1
	}
	binary.LittleEndian.PutUint16(payload[1:3], capabilities)
	copy(payload[3:], noiseMsg)
	return MakeHandshakePacketRaw(id, payload)
}

// HandshakeNoisePayload returns the piggybacked noise handshake message from an
// extended handshake payload (bytes after the 3-byte enc+caps prefix), or nil.
func (p Packet) HandshakeNoisePayload() []byte {
	payload := p.Payload()
	if len(payload) > 3 {
		return payload[3:]
	}
	return nil
}

// MakeErrorPacket constructs a new ErrorPacket.
// If payload size is more than uint16, MakeErrorPacket returns an error.
func MakeErrorPacket(id RouteID, errPayload []byte) (Packet, error) {
	if len(errPayload) > math.MaxUint16 {
		return Packet{}, ErrPayloadTooBig
	}

	packet := make([]byte, PacketHeaderSize+len(errPayload))

	packet[PacketTypeOffset] = byte(ErrorPacket)
	binary.BigEndian.PutUint32(packet[PacketRouteIDOffset:], uint32(id))
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], uint16(len(errPayload))) //nolint: gosec
	copy(packet[PacketPayloadOffset:], errPayload)

	return packet, nil
}

// MakeSACKPacket constructs a SACK (Selective Acknowledgment) packet.
// Payload: [last_contiguous_seq (4 bytes BE)][word_count (1 byte)][words...(8 bytes BE each)]
// For word w and bit i, a set bit means (last_contiguous_seq + 1 + w*64 + i)
// has been received. The variable-length body lets a SACK acknowledge the whole
// outstanding window (up to SACKMaxWords*64 sequences), not just the first 64 —
// without it, a persistent frontier gap leaves the sender unable to purge the
// received-but-unackable sequences above the gap, its retx buffer fills, new
// packets stop being stored for retransmission, and a later loss wedges the mux
// stream permanently (the "carries-then-stalls" failure).
func MakeSACKPacket(id RouteID, lastContiguousSeq uint32, words []uint64) Packet {
	return makeSACKPacket(id, lastContiguousSeq, words, 0, false)
}

// MakeSACKPacketWithDSACK is MakeSACKPacket plus a trailing DSACK (duplicate-SACK)
// field: dsackSeq is a sequence the receiver got AGAIN (a duplicate). On the mux's
// reliable, ordered legs a duplicate is almost always the sender's own spurious
// retransmit, so this tells the sender to WIDEN its RACK reorder window — it
// retransmitted too eagerly (RFC 8985 §7.2 reorder-window adaptation). The field
// is appended AFTER the received bitmap as [flag:1=0x01][dsackSeq:4 BE]; a peer
// that predates it reads exactly word_count words (SACKWords) and ignores the
// trailing bytes, so the packet stays backward compatible with no capability bit.
func MakeSACKPacketWithDSACK(id RouteID, lastContiguousSeq uint32, words []uint64, dsackSeq uint32) Packet {
	return makeSACKPacket(id, lastContiguousSeq, words, dsackSeq, true)
}

func makeSACKPacket(id RouteID, lastContiguousSeq uint32, words []uint64, dsackSeq uint32, dsack bool) Packet {
	if len(words) > SACKMaxWords {
		words = words[:SACKMaxWords]
	}
	// Trim trailing all-zero words: nothing above the last set word is acked,
	// so they carry no information and only cost bytes.
	for len(words) > 0 && words[len(words)-1] == 0 {
		words = words[:len(words)-1]
	}
	payloadSize := SACKMinPayloadSize + len(words)*8
	if dsack {
		payloadSize += SACKDSACKFieldSize
	}
	packet := make([]byte, PacketHeaderSize+payloadSize)

	packet[PacketTypeOffset] = byte(SACKPacket)
	binary.BigEndian.PutUint32(packet[PacketRouteIDOffset:], uint32(id))
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], uint16(payloadSize)) //nolint:gosec
	binary.BigEndian.PutUint32(packet[PacketPayloadOffset:], lastContiguousSeq)
	packet[PacketPayloadOffset+4] = byte(len(words)) //nolint:gosec // len(words) <= SACKMaxWords (32), capped above
	for w, word := range words {
		binary.BigEndian.PutUint64(packet[PacketPayloadOffset+5+w*8:], word)
	}
	if dsack {
		off := PacketPayloadOffset + 5 + len(words)*8
		packet[off] = sackDSACKFlag
		binary.BigEndian.PutUint32(packet[off+1:], dsackSeq)
	}

	return packet
}

// WithRouteID returns a copy of p for the next hop, with all else unchanged.
func (p Packet) WithRouteID(id RouteID) Packet {
	next := slices.Clone(p)
	binary.BigEndian.PutUint32(next[PacketRouteIDOffset:], uint32(id))
	return next
}

// SACKLastContiguousSeq extracts the last contiguous sequence number from a SACK packet.
func (p Packet) SACKLastContiguousSeq() uint32 {
	return binary.BigEndian.Uint32(p[PacketPayloadOffset:])
}

// SACKWords extracts the received-bitmap words from a SACK packet. Bit (w*64+i)
// set means (SACKLastContiguousSeq + 1 + w*64 + i) has been received. Returns
// nil for a malformed / truncated payload (treated as "nothing above the
// contiguous point acked", which is safe — it only forgoes purging).
func (p Packet) SACKWords() []uint64 {
	payload := p.Payload()
	if len(payload) < SACKMinPayloadSize {
		return nil
	}
	n := int(payload[4])
	if n > SACKMaxWords || len(payload) < SACKMinPayloadSize+n*8 {
		return nil
	}
	words := make([]uint64, n)
	for w := range n {
		words[w] = binary.BigEndian.Uint64(payload[5+w*8:])
	}
	return words
}

// SACKDSACK extracts the optional trailing DSACK (duplicate-SACK) sequence from a
// SACK packet: the seq the receiver reported getting twice (see
// MakeSACKPacketWithDSACK). Returns (seq, true) when present, (0, false) when the
// SACK carries no DSACK field (the common case) or is truncated. The offset is
// computed from the word_count byte, so it lands exactly past the bitmap the same
// way SACKWords reads it.
func (p Packet) SACKDSACK() (uint32, bool) {
	payload := p.Payload()
	if len(payload) < SACKMinPayloadSize {
		return 0, false
	}
	n := int(payload[4])
	if n > SACKMaxWords {
		return 0, false
	}
	off := SACKMinPayloadSize + n*8
	if len(payload) < off+SACKDSACKFieldSize || payload[off] != sackDSACKFlag {
		return 0, false
	}
	return binary.BigEndian.Uint32(payload[off+1:]), true
}

// TransportPingPayloadSize is the size of a transport ping/pong payload (8 bytes for unix nano timestamp).
const TransportPingPayloadSize = 8

// MakeTransportPingPacket constructs a transport-level ping packet.
// Route ID is 0 (no route); payload is an 8-byte unix nano timestamp.
func MakeTransportPingPacket(timestamp int64) Packet {
	packet := make([]byte, PacketHeaderSize+TransportPingPayloadSize)
	packet[PacketTypeOffset] = byte(TransportPingPacket)
	// route ID = 0 (bytes 1-4 already zero)
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], TransportPingPayloadSize)
	binary.BigEndian.PutUint64(packet[PacketPayloadOffset:], uint64(timestamp)) //nolint:gosec
	return packet
}

// MakeTransportPongPacket constructs a transport-level pong packet.
// Echoes the timestamp from the ping.
func MakeTransportPongPacket(timestamp int64) Packet {
	packet := make([]byte, PacketHeaderSize+TransportPingPayloadSize)
	packet[PacketTypeOffset] = byte(TransportPongPacket)
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], TransportPingPayloadSize)
	binary.BigEndian.PutUint64(packet[PacketPayloadOffset:], uint64(timestamp)) //nolint:gosec
	return packet
}

// MakeTransportBwProbePacket constructs one packet of a bandwidth-probe train
// (route ID = 0), padded to TransportBwProbeSize.
func MakeTransportBwProbePacket(probeID uint32, seq, total uint16) Packet {
	payloadLen := TransportBwProbeSize - PacketHeaderSize
	packet := make([]byte, PacketHeaderSize+payloadLen)
	packet[PacketTypeOffset] = byte(TransportBwProbePacket)
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], uint16(payloadLen)) //nolint:gosec
	binary.BigEndian.PutUint32(packet[PacketPayloadOffset:], probeID)
	binary.BigEndian.PutUint16(packet[PacketPayloadOffset+4:], seq)
	binary.BigEndian.PutUint16(packet[PacketPayloadOffset+6:], total)
	return packet
}

// BwProbeFields returns (probeID, seq, total) from a TransportBwProbePacket
// payload, and false if the payload is too short.
func (p Packet) BwProbeFields() (probeID uint32, seq, total uint16, ok bool) {
	pl := p.Payload()
	if len(pl) < TransportBwProbeHdr {
		return 0, 0, 0, false
	}
	return binary.BigEndian.Uint32(pl), binary.BigEndian.Uint16(pl[4:]), binary.BigEndian.Uint16(pl[6:]), true
}

// MakeTransportBwAckPacket constructs the prober-bound estimate reply.
func MakeTransportBwAckPacket(probeID uint32, estBps uint64) Packet {
	packet := make([]byte, PacketHeaderSize+TransportBwAckSize)
	packet[PacketTypeOffset] = byte(TransportBwAckPacket)
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], TransportBwAckSize)
	binary.BigEndian.PutUint32(packet[PacketPayloadOffset:], probeID)
	binary.BigEndian.PutUint64(packet[PacketPayloadOffset+4:], estBps)
	return packet
}

// BwAckFields returns (probeID, estBps) from a TransportBwAckPacket payload,
// and false if the payload is too short.
func (p Packet) BwAckFields() (probeID uint32, estBps uint64, ok bool) {
	pl := p.Payload()
	if len(pl) < TransportBwAckSize {
		return 0, 0, false
	}
	return binary.BigEndian.Uint32(pl), binary.BigEndian.Uint64(pl[4:]), true
}

// MakeCascadeSetupPacket constructs a cascade setup packet (route ID = 0).
func MakeCascadeSetupPacket(payload []byte) (Packet, error) {
	if len(payload) > math.MaxUint16 {
		return nil, ErrPayloadTooBig
	}
	packet := make([]byte, PacketHeaderSize+len(payload))
	packet[PacketTypeOffset] = byte(CascadeSetupPacket)
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], uint16(len(payload))) //nolint:gosec
	copy(packet[PacketPayloadOffset:], payload)
	return packet, nil
}

// MakeCascadeAckPacket constructs a cascade ACK packet (route ID = 0).
func MakeCascadeAckPacket(payload []byte) (Packet, error) {
	if len(payload) > math.MaxUint16 {
		return nil, ErrPayloadTooBig
	}
	packet := make([]byte, PacketHeaderSize+len(payload))
	packet[PacketTypeOffset] = byte(CascadeAckPacket)
	binary.BigEndian.PutUint16(packet[PacketPayloadSizeOffset:], uint16(len(payload))) //nolint:gosec
	copy(packet[PacketPayloadOffset:], payload)
	return packet, nil
}

// ValidatePayloadSize refuses a packet too short for the fixed fields of its
// type. The sender picks the size, and the field accessors index unchecked.
func (p Packet) ValidatePayloadSize() error {
	required := 0
	switch p.Type() {
	case ClosePacket, HandshakePacket:
		required = 1
	case PingPacket:
		required = 16
	case PongPacket:
		required = 8
	case SACKPacket:
		required = SACKMinPayloadSize
	case RepairPacket:
		required = FECRepairHdr
	}
	if size := len(p.Payload()); size < required {
		return fmt.Errorf("%w: %s has %d bytes, needs %d", ErrPayloadTooShort, p.Type(), size, required)
	}
	return nil
}

// Type returns Packet's type.
func (p Packet) Type() PacketType {
	return PacketType(p[PacketTypeOffset])
}

// Size returns Packet's payload size.
func (p Packet) Size() uint16 {
	return binary.BigEndian.Uint16(p[PacketPayloadSizeOffset:])
}

// RouteID returns RouteID from a Packet.
func (p Packet) RouteID() RouteID {
	return RouteID(binary.BigEndian.Uint32(p[PacketRouteIDOffset:]))
}

// Payload returns payload from a Packet.
func (p Packet) Payload() []byte {
	return p[PacketPayloadOffset:]
}
