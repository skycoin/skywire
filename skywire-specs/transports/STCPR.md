# STCPR - Skywire TCP with Address Resolver

| Status   | Implemented |
|----------|------|
| Revision | 2026-12-26, skywire 39326defb |
| Code     | `pkg/transport/network/stcpr.go`, `pkg/transport/network/addrresolver` |

STCPR (Skywire TCP Resolved) is a TCP-based transport that uses the address-resolver service to discover remote visor addresses by their public keys.

## Overview

Unlike STCP which requires a local PK-to-IP mapping table, STCPR dynamically resolves visor addresses through a centralized address-resolver service. This allows visors to connect without prior knowledge of each other's IP addresses.

## Architecture

```
┌─────────┐                    ┌──────────────────┐                    ┌─────────┐
│ Visor A │◄──── TCP ─────────►│ Address Resolver │◄──── TCP ─────────►│ Visor B │
└─────────┘                    └──────────────────┘                    └─────────┘
     │                                                                       │
     │                         Direct TCP Connection                         │
     └───────────────────────────────────────────────────────────────────────┘
```

## Connection Flow

### Binding (Server-side)

1. Visor starts listening on a TCP port (configurable, or auto-increments if port is in use)
2. Visor registers with address-resolver via `POST /bind/stcpr` with:
   - Its public key (authenticated via `httpauth`)
   - The port it's listening on
   - Its local IP addresses, and its public IP when it knows one
3. Visor re-registers every **90 seconds** to keep the entry alive in the address-resolver

### Dialing (Client-side)

1. Dialing visor calls `GET /resolve/stcpr/{pk}` on address-resolver to get the target visor's address
2. Address-resolver returns the address record of the target visor
3. Dialing visor establishes a direct TCP connection to the resolved address
4. Transport handshake is performed over the TCP connection

## Address Resolver API

The full API is specified in [20](../specifications/20-Address_Resolver.md).

### POST /bind/stcpr

Binds a visor's public key to its network address. Requires PK authentication.

**Request:**
```json
{
    "port": "7777",
    "addresses": ["192.168.1.100", "10.0.0.5"]
}
```

### GET /resolve/stcpr/{pk}

Resolves a public key to a network address. Requires PK authentication. `is_local` is set when the caller shares the target's public IP. The caller then uses `addresses`.

**Response:**
```json
{
    "remote_addr": "203.0.113.50:7777",
    "is_local": true,
    "port": "7777",
    "addresses": ["192.168.1.100", "10.0.0.5"]
}
```

### GET /security/nonces/{pk}

Returns the next expected nonce for a public key. Used by `httpauth` middleware.

## Re-registration

To maintain presence in the address-resolver, visors re-register periodically:

| Parameter | Value |
|-----------|-------|
| Re-registration interval | 90 seconds |
| Entry TTL (server-side) | 5 minutes by default (`entry_timeout`) |

If a visor fails to re-register, its entry expires and it becomes unreachable via STCPR.

## Transport Handshake

STCPR uses the same authentication as STCP — see
[STCP.md](STCP.md#transport-handshake). After the TCP connection is
established, a four-frame nonce-challenge exchange authenticates both parties
(`get_nonce` → nonce → signed addresses → OK), and only then is the connection
wrapped in a Noise `KK` handshake to derive session keys.

## Configuration

```json
{
    "transport": {
        "address_resolver": "<url>",
        "address_resolver_dmsg": "dmsg://<pk>:80",
        "transport_port": 0,
        "stcpr_port": 7777
    }
}
```

| Field | Description |
|-------|-------------|
| `stcpr_port` | Local TCP port to listen on (0 = `transport_port`, or any free port when that is 0 too) |
| `transport_port` | One port shared by QUIC and SUDPH over UDP, and by STCPR and WebSocket over TCP |
| `address_resolver` | HTTP URL of the address-resolver service |
| `address_resolver_dmsg` | DMSG address of the address-resolver service |

## Limitations

- **Centralized dependency**: Requires address-resolver service to be available
- **NAT traversal**: Does not perform hole-punching; requires port forwarding for visors behind NAT
- **Head-of-line blocking**: One lost packet delays everything behind it

## Code References

- Implementation: `pkg/transport/network/stcpr.go`
- Address resolver client: `pkg/transport/network/addrresolver/`
- Transport type constant: `STCPR` in `pkg/transport/types/types.go`

## See Also

- [SUDPH](SUDPH.md) - UDP hole-punching transport (better NAT traversal)
- [STCP](STCP.md) - Direct TCP with local PK table
- [DMSG](DMSG.md) - Overlay network transport
