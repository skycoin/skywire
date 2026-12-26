# VPN Server

| Status   | Implemented |
|----------|------|
| Revision | 2026-12-26, skywire 39326defb |
| Code     | `pkg/vpn/server.go`, `pkg/vpn/os_server_*.go`, `cmd/apps/vpn-server` |

The server listens for VPN clients on the Skywire network. For each client it creates a TUN interface, passes the packets of the client to that interface, and sends the replies back.

## Platforms

The server runs on Linux, macOS and Windows. Secure mode, which keeps clients out of the server's local network, is implemented on Linux only. On macOS and Windows a server with `--secure=true`, the default, refuses every client.

## Routing

Each client gets its own TUN interface. The client-side and the server-side interface are in one subnet and have different IPs. How the addresses are chosen is described in [Handshake](./Handshake.md).

While it serves, the server does the equivalent of these commands on Linux.

It lets the kernel pass packets between interfaces:
```
sysctl -w net.ipv4.ip_forward=1
sysctl -w net.ipv6.conf.all.forwarding=1
iptables --policy FORWARD ACCEPT
```

It translates the source addresses to the address of the outgoing interface. `eth0` stands for the interface of the default route, or the one set with `--netifc`:
```
iptables -t nat -A POSTROUTING -o eth0 -j MASQUERADE
```

In secure mode it adds two rules per client, which drop traffic from the client's interface to private addresses:
```
iptables -I FORWARD -i tun0 -d 192.168.0.0/16,172.16.0.0/12,10.0.0.0/8 -j DROP
iptables -I INPUT -i tun0 -d 192.168.0.0/16,172.16.0.0/12,10.0.0.0/8 -j DROP
```

When the server stops, it removes its rules and restores the old forwarding values and the old FORWARD policy.

macOS uses `sysctl` and a `pf` NAT rule for the same purpose. Windows uses WinNAT (`New-NetNat`).
