# Route Setup Process

| Status   | Implemented |
|----------|------|
| Revision | 2026-12-26, skywire 39326defb |
| Code     | `pkg/router/setupnode.go`, `pkg/router/setup_batch.go`, `pkg/router/router_serve.go`, `pkg/router/router_dial.go` |

Route setup is coordinated by a trusted Route Setup Node (RSN). The process establishes a bidirectional route between two visors (source and destination) across zero or more intermediate visors. The RSN itself is specified in [13](13-Setup_Node.md). A second method, in which the source visor carries the signed messages, is specified in [28](28-Cascading_Route_Setup.md).

## Protocol

1. The source visor sends a `DialRouteGroup` RPC to the RSN with a `BidirectionalRoute` containing the forward path (source → destination) and reverse path (destination → source). Each path is a sequence of hops, where each hop references a transport ID.

2. When the circuit breaker is enabled, the RSN checks it for the destination. If the destination has too many recent failures, the request fails at once with `ErrCircuitOpen`. The breaker is off by default.

3. The RSN connects to every visor along both paths, on DMSG port 136 (`DmsgAwaitSetupPort`). Connections are reused from the `ClientPool` when available. Fresh dials use a 10-second timeout.

4. The RSN sends `ReserveIDs` to each visor to reserve the required number of route IDs. The number of IDs per visor is determined by how many rules that visor will receive.

5. The RSN generates routing rules:
   - For the forward path `A → X → Y → B`:
     - Visor A: `ForwardRule(routeID_A, routeID_X, transportID_AX, srcPK=A, dstPK=B, srcPort, dstPort)`
     - Visor X: `IntermediaryForwardRule(routeID_X, routeID_Y, transportID_XY)`
     - Visor Y: `IntermediaryForwardRule(routeID_Y, routeID_B, transportID_YB)`
     - Visor B: `ConsumeRule(routeID_B, srcPK=A, dstPK=B, srcPort, dstPort)`
   - For the reverse path `B → Y → X → A`: same pattern in reverse.

6. The RSN sends the `IntermediaryForward` rules to the intermediary visors (X, Y) concurrently, with `AddIntermediaryRules`.

7. The RSN sends the responding edge rules (Forward + Consume) to visor B via `AddEdgeRules`.

8. The RSN returns the initiating edge rules (Forward + Consume) to visor A as the RPC response.

## Post-Setup Handshake

After the RSN distributes the rules, the two edge visors (A and B) perform a handshake over the new route:

1. The initiator (A) sends a `HandshakePacket` with the encryption flag and the capability bitmap (see [06](06-Packets.md)). It repeats the packet every second until B answers.
2. The responder (B) receives the handshake, negotiates capabilities, and sends its own `HandshakePacket`.
3. Both sides encrypt with Noise, pattern `KK`. When both advertise `CapPerFrameNoise`, the `KK` messages travel inside the handshake packets and each data frame is encrypted by itself. Otherwise the route group is wrapped in a Noise stream.

The wait for the peer's handshake is limited to 10 seconds (`handshakeAwaitTimeout`). When it expires, the dial fails and the local rules are deleted. The route is never used without encryption for this reason.

## Failure Handling

- If any `ReserveIDs` call fails, the entire setup fails. Connections used in the attempt are discarded from the pool.
- If `AddEdgeRules` on the destination fails, the setup fails and reserved IDs on other visors expire via their routing rule TTL.
- On success, connections are returned to the pool for reuse.
- The RSN counts consecutive failures per destination PK. When the breaker is enabled, it opens after the threshold and refuses further setups to that destination for a while. See [13](13-Setup_Node.md).

## Route Keepalive

Routes have a `KeepAlive` duration, 10 minutes by default (`DefaultRouteKeepAlive`). Data refreshes it, and each route group also sends periodic `KeepAlivePacket` frames. Rules that are not refreshed in time are removed by the routing table's garbage collection, which runs every 10 seconds.
