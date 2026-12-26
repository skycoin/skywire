# VPN Client

| Status   | Implemented |
|----------|------|
| Revision | 2026-12-26, skywire 39326defb |
| Code     | `pkg/vpn/client.go`, `pkg/vpn/env.go`, `cmd/apps/vpn-client` |

The client sends the traffic of its machine to a [VPN server](./Server.md) over a Skywire connection. It creates a TUN interface, routes outgoing traffic into it, and passes the packets it reads from it to the server.

Traffic to the Skywire services must stay outside the tunnel, because it carries the tunnel. The visor passes those addresses to the client in environment variables at startup (`pkg/vpn/env.go`): the dmsg servers, the dmsg discovery, the transport discovery, the address resolver, the route finder, the STCP table and the remote addresses of the transports. The client adds a direct route for each. The routes are described in [Specs](./Specs.md).
