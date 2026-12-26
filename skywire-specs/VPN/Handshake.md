# Client/Server Handshake

| Status   | Implemented |
|----------|------|
| Revision | 2026-12-26, skywire 39326defb |
| Code     | `pkg/vpn/client_hello.go`, `pkg/vpn/server_hello.go`, `pkg/vpn/handshake_status.go`, `pkg/vpn/ip_generator.go` |

Before the client and the server exchange traffic they exchange one hello message each. Both messages are JSON objects sent over the app connection. The client sends first. The server waits for it for at most 30 seconds.

The server chooses 4 IP addresses for each client, for the client-side and the server-side TUN interface. They are in one subnet, and the interfaces of different clients do not share a subnet. The addresses must not clash with the network interfaces or the default gateway of the client.

### Client Hello Message

```go
type ClientHello struct {
	UnavailablePrivateIPs []netip.Addr `json:"unavailable_private_ips"`
}
```

The field lists the IPs the server must not use. The client includes the IPs of its network interfaces and its default gateway.

### Server Hello Message

```go
type ServerHello struct {
	Status     HandshakeStatus `json:"status"`
	TUNIP      netip.Addr      `json:"tun_ip"`
	TUNGateway netip.Addr      `json:"tun_gateway"`
}
```

`Status` is the result of the handshake:

- 0 - OK
- 1 - Client message was malformed
- 2 - No free IPs left to give
- 3 - Internal server error
- 4 - Forbidden, the client's public key is not in the server's whitelist

The client uses `TUNIP` and `TUNGateway` to set up its TUN interface.

### Server-Side IP Generation

The subnets use the `/29` (`255.255.255.248`) mask. The server takes them from the private IP ranges:
- `192.168.2.0` - `192.168.255.255`
- `172.16.0.0` - `172.31.255.255`
- `10.0.0.0` - `10.255.255.255`

`192.168.0.0` and `192.168.1.0` are left out because many home networks use them. The step is 8, so the subnets are `192.168.2.8, 192.168.2.16, ...`. A subnet that contains an unavailable IP is skipped.

For the subnet `192.168.2.8` the server assigns:
- `192.168.2.9` - Server-side TUN gateway
- `192.168.2.10` - Server-side TUN IP
- `192.168.2.11` - Client-side TUN gateway
- `192.168.2.12` - Client-side TUN IP
