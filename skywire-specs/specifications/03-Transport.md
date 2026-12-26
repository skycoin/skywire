# Transport

| Status   | Implemented |
|----------|------|
| Revision | 2026-12-26, skywire 39326defb |
| Code     | `pkg/transport`, `pkg/transport/network`, `pkg/transport/types` |

A *Transport* represents a bidirectional, encrypted line of communication between two *Visors* (called *Transport Edges*).

Each transport is identified by a unique *Transport ID* (UUID) and has a *Transport Type* that identifies the underlying protocol implementation.

## Transport Entry

A transport is represented in the Transport Discovery by an `Entry`:

```go
// Entry is the unsigned representation of a Transport.
type Entry struct {
    ID        uuid.UUID      `json:"t_id"`
    Edges     [2]cipher.PubKey `json:"edges"`
    Type      types.Type     `json:"type"`
    Label     Label          `json:"label"`
    Latency   float64        `json:"latency_ms,omitempty"`
    Bandwidth uint64         `json:"bandwidth,omitempty"`
    ThroughputBps float64    `json:"throughput_bps,omitempty"` // peak goodput seen
}
```

JSON representation:

```json
{
    "t_id": "e1808c31-6b23-d1d6-119c-ad1795238ff0",
    "edges": [
        "031d796272349d597d6d3130497ccd11cf8af12c7d186b1726358abfb49edad0c1",
        "03bd9724f335c5eb5a1011e7862d4af28488102c8edffc84585cf0826ac4864b38"
    ],
    "type": "stcpr",
    "label": "automatic",
    "latency_ms": 12.5,
    "bandwidth": 1234567
}
```

### Transport ID

The Transport ID is derived deterministically from the two edge public keys and the transport type. The edges are sorted in ascending order to ensure both sides compute the same ID.

### Transport Types

| Type | Protocol | Address Resolution | NAT Traversal |
|---|---|---|---|
| `stcpr` | TCP | Address Resolver service | No (requires public IP or port forwarding) |
| `sudph` | UDP | Address Resolver service | Yes (UDP hole-punching) |
| `squicr` | QUIC over UDP | Address Resolver service or a configured table | No |
| `swsr` | WebSocket | Address Resolver service or a configured table | No |
| `swtr` | WebTransport | Address Resolver service or a configured table | No |
| `webrtc` | WebRTC data channel | Signaling between the visors | Yes (ICE) |
| `stcp` | TCP | Local PK-to-IP table | No |
| `dmsg` | DMSG relay | DMSG Discovery | Yes (relayed through DMSG server) |

`local` names a visor's transport to itself. The names `quic` and `squic`, `ws`
and `wt` are older names of `squicr`, `swsr` and `swtr`.

### Transport Labels

Labels identify the origin of a transport and control access via the Transport Setup Node:

| Label | Created by | TPS can list | TPS can remove |
|---|---|---|---|
| `skycoin` | Transport Setup Node | Yes | Yes (if no active route) |
| `automatic` | Public autoconnect | Yes | Yes (if no active route) |
| `user` | Manual CLI / hypervisor UI | Yes | No |
| `setup` | Visor, to reach a route setup node | No | No |
| `sysfeed` | Visor, to reach a deployment service | No | No |

## Signed Entry

Transports are registered in the Transport Discovery as `SignedEntry`:

```go
type SignedEntry struct {
    Entry      *Entry         `json:"entry"`
    Signatures [2]cipher.Sig  `json:"signatures"`
    Registered int64          `json:"registered,omitempty"`
    Latency    *LatencyData   `json:"latency,omitempty"`
    Bandwidth  *BandwidthData `json:"bandwidth,omitempty"`
    Version    string         `json:"version,omitempty"`
}

type LatencyData struct {
    Min int64 `json:"min"` // microseconds
    Max int64 `json:"max"`
    Avg int64 `json:"avg"`
}

type BandwidthData struct {
    SentBytes uint64 `json:"sent_bytes"`
    RecvBytes uint64 `json:"recv_bytes"`
}
```

A visor does not send `Latency` and `Bandwidth` when it registers a transport. The Transport Discovery takes them from the telemetry feed of the visor, see [07](07-Transport_Management.md).

## Settlement Handshake

When a transport is established between two visors, a settlement handshake occurs:

1. The initiator dials the remote visor using the transport-type-specific mechanism (TCP connect, UDP hole-punch, or DMSG relay)
2. The initiator sends a `SignedEntry` with its own signature, as JSON
3. The responder checks the transport ID, type, edges and signature, and adopts the initiator's label so both ends agree on the transport's origin
4. The responder answers with one byte: OK, failure, invalid entry or signature error

The handshake does not contact the Transport Discovery. Each side publishes its own transports, see [07](07-Transport_Management.md).

## Managed Transport

In the visor, each transport is wrapped in a `ManagedTransport` (`pkg/transport/managed_transport.go`) which provides:

- **Read loop**: reads packets from the underlying connection, answers transport-level ping (route ID 0) and passes routing packets to the router
- **Byte counts**: sent and received bytes, counted per packet and written to the log store every 15 seconds
- **Ping**: a transport-level ping every 60 seconds, which measures RTT. Three unanswered pings in a row close the transport.
- **Latency stats**: min, max and average latency in milliseconds
- **Bandwidth stats**: cumulative sent and received bytes

One maintenance loop in the transport manager sends the pings and writes the byte counts for all transports. When a transport closes, it is removed from the published set.

## Transport Interface

```go
// Transport is the underlying network connection.
type Transport interface {
    net.Conn
    LocalPK() cipher.PubKey
    RemotePK() cipher.PubKey
    LocalPort() uint16       // skywire port, not an OS port
    RemotePort() uint16
    LocalRawAddr() net.Addr  // address of the underlying connection
    RemoteRawAddr() net.Addr
    Network() types.Type
}
```

## Network Client

Each transport type has a `network.Client` implementation that handles dialing and accepting connections:

```go
type Client interface {
    Dial(ctx context.Context, remote cipher.PubKey, port uint16) (Transport, error)
    Start() error
    Listen(port uint16) (Listener, error)
    LocalAddr() (net.Addr, error)
    PK() cipher.PubKey
    SK() cipher.SecKey
    Close() error
    Type() types.Type
}
```
