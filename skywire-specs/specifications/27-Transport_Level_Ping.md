# Transport-Level Ping

| Status   | Implemented |
|----------|------|
| Revision | 2026-12-26, skywire 39326defb |
| Code     | `pkg/transport/managed_transport.go`, `pkg/transport/manager.go`, `pkg/routing/packet.go` |

Transport-level ping measures latency directly on a transport, without a route and without the Route Setup Node. It uses two packet types (`TransportPingPacket` type 8, `TransportPongPacket` type 9) with route ID 0, which the transport handles before they reach the router.

## Packet Format

Both ping and pong use the standard 7-byte routing packet header with route ID = 0:

```
| type (1) | route ID = 0 (4) | payload size = 8 (2) | timestamp (8) |
```

- **TransportPingPacket (type 8):** payload is a unix nano timestamp (int64, big-endian)
- **TransportPongPacket (type 9):** payload echoes the timestamp from the ping

Total frame size: 15 bytes (7 header + 8 payload).

## Flow

1. The transport manager's maintenance loop sends a ping on each transport every 60 seconds (`transportPingInterval`).
2. The transport's read loop handles packets of type 8 and 9:
   - **TransportPingPacket:** answered at once with a TransportPongPacket that echoes the timestamp
   - **TransportPongPacket:** gives the RTT as `(now - sentAt)` in milliseconds and calls `SetLatency(rttMs)`

## Dead Transports

A transport that has answered a ping before is closed after three unanswered pings in a row (`pongMissThreshold`). A transport that never answered one is closed after five minutes without any received packet (`unarmedSilenceThreshold`).

## Latency Storage

Latency measurements are stored on the `ManagedTransport`:

```go
type LatencyStats struct {
    Min float64 `json:"min_ms"` // Minimum observed latency (ms)
    Max float64 `json:"max_ms"` // Maximum observed latency (ms)
    Avg float64 `json:"avg_ms"` // Average latency (ms)
}
```

`SetLatency(rttMs)` updates the average and maintains min/max. The visor's telemetry store samples latency every minute and publishes it on the visor's CXO feed. It is not part of the transport registration. See [07](07-Transport_Management.md).

## Bandwidth Tracking

Bandwidth is tracked at the transport layer, separately from latency:
- Every packet written or read adds its payload bytes to the counters. The 7-byte header is not counted.
- The counters are written to the in-memory log store every 15 seconds.
- The telemetry store samples them every minute as cumulative `sent_bytes` / `recv_bytes` and computes daily totals.

The Transport Discovery reads bandwidth and latency history from each visor's CXO feed.
