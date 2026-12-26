# SUDPH - Skywire UDP Hole-Punch

| Status   | Implemented |
|----------|------|
| Revision | 2026-12-26, skywire 39326defb |
| Code     | `pkg/transport/network/sudph.go`, `pkg/transport/network/addrresolver`, `pkg/transport/network/packetfilter` |

SUDPH (Skywire UDP Hole-Punch) is a UDP-based transport that uses hole-punching techniques to establish direct peer-to-peer connections between visors behind NAT or firewalls.

## Overview

SUDPH enables direct connections between visors that would otherwise be unreachable due to NAT. It uses an address-resolver server as a rendezvous point to coordinate the hole-punching process, then establishes a direct UDP connection using the KCP protocol for reliable delivery.

## Architecture

```
                          ┌──────────────────┐
                          │ Address Resolver │
                          │   (Rendezvous)   │
                          └────────┬─────────┘
                                   │
              ┌────────────────────┼────────────────────┐
              │ UDP (register)     │     UDP (register) │
              ▼                    │                    ▼
       ┌────────────┐              │             ┌────────────┐
       │   NAT A    │              │             │   NAT B    │
       └──────┬─────┘              │             └──────┬─────┘
              │                    │                    │
       ┌──────┴─────┐   UDP hole-punch           ┌──────┴─────┐
       │  Visor A   │◄─────────────────────────►│  Visor B   │
       │  (port AP) │      Direct connection     │  (port BP) │
       └────────────┘                            └────────────┘
```

## How UDP Hole-Punching Works

### The NAT Problem

When a visor is behind NAT, it has a private IP address that is not directly reachable from the internet. NAT creates temporary mappings when the visor sends outbound packets, but these mappings aren't usable for incoming connections from arbitrary hosts.

### The Solution

1. Both visors (`A` and `B`) register with the address-resolver server (`S`)
2. When `A` wants to connect to `B`:
   - `A` asks `S` for `B`'s public address
   - `S` notifies `B` that `A` wants to connect and provides `A`'s address
3. Both visors send UDP packets to each other simultaneously
4. These packets "punch holes" in their respective NATs by creating outbound mappings
5. Once mappings exist on both sides, direct communication is possible

### Same LAN Optimization

When both visors share the same public IP (same LAN), SUDPH:
1. Detects matching public IPs during address resolution
2. Retrieves the remote visor's local/LAN addresses
3. Sends the hole-punch packets to those LAN addresses instead of the public address. The looked up addresses are kept for 10 minutes.

## Connection Flow

### Binding (Server-side)

1. Visor listens on a UDP port (configurable, or auto-increments if in use)
2. Creates a `PacketFilter` to multiplex the UDP socket between:
   - Address-resolver connection (for registration and signaling)
   - Peer connections (for hole-punched transports)
3. Performs the four-frame nonce-challenge handshake with the address-resolver over UDP (the same exchange STCP uses — see [STCP.md](STCP.md#transport-handshake) — not Noise)
4. Sends binding information (port, local addresses)
5. Waits for incoming dial requests via `addrCh` channel

### Dialing (Client-side)

1. Dialing visor calls `GET /resolve/sudph/{pk}` to get target's address
2. Address-resolver notifies the target visor of the incoming dial request
3. Both visors send "holepunch" packets to each other's addresses
4. Dialing visor creates a KCP connection over the hole-punched UDP path
5. Transport handshake completes the connection

## Key Components

### Packet Filter (`pfilter`)

The `pfilter.PacketFilter` multiplexes a single UDP socket for multiple logical connections:

| Priority | Connection Type | Purpose |
|----------|-----------------|---------|
| 2 | `dialConn` | Outgoing dials, one per connection, matched by KCP conversation |
| 3 | `sudphVisorsConn` | Accepts incoming hole-punch connections |

The connections are checked in the order of this number. The UDP socket can be shared with QUIC (`transport_port`). `udpDemux` (`pkg/transport/network/udpdemux.go`) then splits the packets by protocol first.

### KCP Protocol

[KCP](https://github.com/xtaci/kcp-go) provides reliable, ordered delivery over UDP:

- ARQ (Automatic Repeat reQuest) for reliability
- Configurable congestion control
- Lower latency than TCP in high-loss networks

### Hole-Punch Message

A constant message `"holepunch"` is sent in initial UDP packets to establish NAT mappings:

```go
const holePunchMessage = "holepunch"
```

## Address Resolver API

### UDP Binding (nonce-challenge handshake)

Visors bind via UDP with the same four-frame nonce-challenge handshake used for
STCP transports (`get_nonce` -> nonce -> signed addresses -> OK). It is NOT a
Noise handshake:

1. Visor completes the nonce-challenge handshake with the address-resolver
2. After handshake, visor sends binding data:
   ```json
   {
       "port": "8080",
       "addresses": ["192.168.1.100", "10.0.0.5"]
   }
   ```
3. Address-resolver stores the visor's public address and local addresses

### GET /resolve/sudph/{pk}

Resolves a public key to network address. Also triggers notification to the target visor.

**Response:**
```json
{
    "remote_addr": "203.0.113.50:8080",
    "port": "8080",
    "addresses": ["192.168.1.100", "10.0.0.5"]
}
```

### GET /security/nonces/{pk}

Returns the next expected nonce for HTTP authentication.

## Timing Parameters

| Parameter | Value | Description |
|-----------|-------|-------------|
| Dial timeout | 30 seconds | Maximum time to wait for hole-punch to succeed |
| Hole-punch retries | Continuous | Keeps trying until timeout |

## Configuration

```json
{
    "transport": {
        "address_resolver": "<url>",
        "address_resolver_dmsg": "dmsg://<pk>:80",
        "transport_port": 0,
        "sudph_port": 7777
    }
}
```

| Field | Description |
|-------|-------------|
| `sudph_port` | Local UDP port to listen on (0 = `transport_port`, or any free port when that is 0 too) |
| `transport_port` | One port shared by QUIC and SUDPH over UDP, and by STCPR and WebSocket over TCP |
| `address_resolver` | HTTP URL of the address-resolver service |
| `address_resolver_dmsg` | DMSG address of the address-resolver service |

## Limitations

- **Symmetric NAT**: May fail with symmetric NAT that assigns different ports per destination
- **UDP blocking**: Some networks block UDP traffic
- **Requires rendezvous**: Depends on address-resolver for initial coordination
- **Connection time**: Hole-punching adds setup latency

## NAT Type Compatibility

| NAT Type | Success Rate |
|----------|--------------|
| Full Cone | High |
| Restricted Cone | High |
| Port Restricted Cone | Medium-High |
| Symmetric | Low |

## Code References

- Implementation: `pkg/transport/network/sudph.go`
- Packet filter: `pkg/transport/network/packetfilter`
- Address resolver client: `pkg/transport/network/addrresolver/`
- Transport type constant: `SUDPH` in `pkg/transport/types/types.go`

## Useful Links

- [UDP Hole Punching (Bford)](https://bford.info/pub/net/p2pnat/index.html) - Seminal paper on NAT traversal
- [KCP Protocol](https://github.com/xtaci/kcp-go) - Reliable UDP implementation

## See Also

- [STCPR](STCPR.md) - TCP transport (no hole-punching, requires port forwarding)
- [STCP](STCP.md) - Direct TCP with local PK table
- [DMSG](DMSG.md) - Overlay network fallback
