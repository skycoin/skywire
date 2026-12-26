# Packets

| Status   | Implemented |
|----------|------|
| Revision | 2026-12-26, skywire 39326defb |
| Code     | `pkg/routing/packet.go`, `pkg/router/router_packet.go` |

Packets are the data units transmitted over Skywire transports and routes. Every packet has a fixed 7-byte header followed by a variable-length payload.

## Packet Format

```
| type (1 byte) | route ID (4 bytes BE) | payload size (2 bytes BE) | payload |
| offset 0      | offset 1              | offset 5                  | offset 7 |
```

- `PacketHeaderSize` = 7 bytes
- Maximum payload size: 65535 bytes (uint16 max)
- Route ID 0 is reserved for transport-level frames (not routed)

## Packet Types

| Type | Value | Payload | Description |
|---|---|---|---|
| `DataPacket` | 0 | Application data | Carries route group payload. When CapMux is active, a 4-byte sequence number is prepended. |
| `ClosePacket` | 1 | CloseCode (1 byte) | Closes the route group. CloseCode 0 = `CloseRequested`. |
| `KeepAlivePacket` | 2 | Empty | Refreshes routing rule TTL at each hop. Intermediary nodes forward it; edge nodes consume it. |
| `HandshakePacket` | 3 | Encryption flag (1 byte) + capabilities (2 bytes LE) | Initiates Noise protocol handshake and negotiates capabilities. |
| `PingPacket` | 4 | Timestamp (8 bytes BE) + throughput (8 bytes BE) | Route-level latency measurement. Requires an established route. |
| `PongPacket` | 5 | Timestamp (8 bytes BE) | Route-level pong response. Echoes the timestamp from PingPacket. |
| `ErrorPacket` | 6 | Error message (variable) | Error notification to the route group. |
| `SACKPacket` | 7 | `last_contiguous_seq` (4 bytes BE) + `word_count` (1 byte) + `word_count` bitmap words (8 bytes BE each), optionally followed by a DSACK field `[flag:1][dsack_seq:4 BE]` | Selective acknowledgment for CapSACK retransmission. Minimum payload is 5 bytes (zero words); `word_count` is capped at 32 (2048 sequences). A reader MUST consume exactly `word_count` words and ignore any trailing bytes it does not recognise — that is what makes the optional DSACK field backward-compatible. The fixed 12-byte single-word form is legacy. |
| `TransportPingPacket` | 8 | Timestamp (8 bytes BE, unix nano) | Transport-level latency measurement. Route ID = 0. Intercepted before routing. |
| `TransportPongPacket` | 9 | Timestamp (8 bytes BE, echoed) | Transport-level pong response. Route ID = 0. Intercepted before routing. |
| `CascadeSetupPacket` | 10 | Serialized `CascadeSetup` | Cascading route setup, see [28](28-Cascading_Route_Setup.md). Route ID = 0. |
| `CascadeAckPacket` | 11 | Serialized `CascadeAck` | Answer to a cascade setup. Route ID = 0. |
| `DHTPacket` | 12 | DHT message | DHT RPC over a transport. Route ID = 0. |
| `SetupRPCPacket` | 13 | Virtual stream data | Route setup node RPC over a transport. Route ID = 0. |
| `VisorRPCPacket` | 14 | Virtual stream data | Visor RPC over a transport. Route ID = 0. |
| `SkynetForwardPacket` | 15 | Virtual stream data | Port forwarding over a direct transport. Route ID = 0. |
| `AppDirectPacket` | 16 | Virtual stream data | App connection over a direct transport. Route ID = 0. |
| `DatagramPacket` | 17 | Encrypted datagram | Datagram on a route, with no sequence number and no resend. |
| `TransportBwProbePacket` | 18 | Probe ID (4 bytes) + sequence (2 bytes) + total (2 bytes) + padding to 1400 bytes | One packet of a bandwidth probe. Route ID = 0. |
| `TransportBwAckPacket` | 19 | Probe ID (4 bytes) + estimated bandwidth (8 bytes) | Answer to a bandwidth probe. Route ID = 0. |
| `RepairPacket` | 20 | Block ID (4 bytes BE) + index (1 byte) + symbol length (2 bytes) + repair symbol | Forward error correction. Needs `CapFEC`. |
| `LegStatePacket` | 21 | 1 byte: 1 = standby, 0 = active | State of one mux leg. Needs `CapLegState`. |
| `DirectionPacket` | 22 | 1 byte: 0 = auto, 1 = default mapping, 2 = flipped mapping | Pins which legs each direction uses. |
| `LegRehomePacket` | 23 | Nonce (8 bytes BE) + flags (1 byte) + source port (2 bytes BE) + destination port (2 bytes BE) | Moves a route to another route group of the same two visors. Needs `CapLegRehome`. |

## Handshake Capabilities

The `HandshakePacket` payload byte 0 is the encryption flag (1 = encrypt, 0 = plaintext). Bytes 1-2 are a little-endian capability bitmap:

| Bit | Flag | Description |
|---|---|---|
| 0 | `CapMux` | Route multiplexing — DataPackets carry a 4-byte sequence number prefix |
| 1 | `CapSACK` | Selective acknowledgment — enables SACKPacket retransmission |
| 2 | `CapCascade` | Cascading route setup |
| 3 | `CapPerFrameNoise` | Each sequenced data frame is encrypted by itself, with its sequence number as the nonce. The handshake packet then carries a Noise `KK` message after the capability bytes. |
| 4 | `CapHOLRetx` | Early resend of the frame that blocks in-order delivery. Uses `SACKPacket`. |
| 5 | `CapFEC` | Forward error correction with `RepairPacket` |
| 6 | `CapLegState` | Leg standby signaling with `LegStatePacket` |
| 7 | `CapUniDir` | Each end sends only on the legs of its own direction |
| 8 | `CapLegRehome` | Moving a route between route groups with `LegRehomePacket` |
| 9 | `CapDeliveryCRC` | A 4-byte CRC32C at the end of each data frame, checked at delivery |

Capabilities are negotiated: a feature is enabled only when both peers advertise it.

## Packet Flow

### Edge Visor (Source)

1. Application writes data to the route group
2. If CapMux: prepend 4-byte sequence number
3. Construct `DataPacket` with the forward route ID from the ForwardRule
4. Write packet to the transport specified in the ForwardRule

### Intermediary Visor

1. Read packet from incoming transport
2. Look up route ID in routing table → get IntermediaryForwardRule
3. Reconstruct packet with the next-hop route ID
4. Write to the next transport

The intermediary never decrypts the payload (Noise encryption is end-to-end between edges).

### Edge Visor (Destination)

1. Read packet from transport
2. Look up route ID → get ConsumeRule
3. Deliver packet to the local route group
4. Route group decrypts via Noise and delivers to the application

## Transport-Level vs Route-Level Frames

Packets with route ID = 0 are transport-level frames. The table above names them.
- The transport handles them before they reach the router
- `TransportPingPacket` and `TransportPongPacket` measure transport latency without a route
- All other packet types need a valid route ID > 0 and are dispatched by the router
