# VPN

| Status   | Implemented |
|----------|------|
| Revision | 2026-12-26, skywire 39326defb |
| Code     | `pkg/vpn`, `cmd/apps/vpn-client`, `cmd/apps/vpn-server` |

The VPN consists of two apps, a [client](./Client.md) and a [server](./Server.md). Both run under the control of a visor. All traffic of the client's machine leaves the network at the server. The [handshake](./Handshake.md) assigns the addresses.

## TUN Interface

Client and server create a TUN interface and exchange IP packets through it. They are connected over the Skywire network, like all other apps.

- Linux and macOS use the library `github.com/songgao/water`.
- Windows uses `golang.zx2c4.com/wireguard/tun`, which needs the WinTUN driver.
- Android gets the interface from the system's VPN service. See [android/README.md](../../android/README.md).

Every interface has an MTU of 1500 and a `/29` netmask.

## Client Routes

In this example `192.168.1.1` is the default gateway of the machine, `203.0.113.7` is the address of a Skywire service, `192.168.2.12` is the client's TUN IP and `192.168.2.11` its TUN gateway.

1. Each address that carries Skywire traffic gets its own `/32` route through the old default gateway.
2. Two routes cover all IPv4 addresses, `0.0.0.0/1` and `128.0.0.0/1`. They go through the TUN gateway. The default route of the system stays in place, which keeps the cleanup simple.

The macOS commands are:
```
ifconfig utun2 192.168.2.12 192.168.2.11 mtu 1500 netmask 255.255.255.248 up
route add -net 203.0.113.7 192.168.1.1 255.255.255.255
route add -net 0.0.0.0 192.168.2.11 128.0.0.0
route add -net 128.0.0.0 192.168.2.11 128.0.0.0
```

Linux makes the same changes through netlink. The Windows commands are:
```
netsh interface ip set address name="<interface>" source=static addr=<ip> mask=<mask> gateway=<gateway>
netsh interface ipv4 set subinterface "<interface>" mtu=1500
route add <ip> mask <mask> <gateway>
```

The client removes the routes when it stops.

## Configuration

Server flags:
- `--whitelist` - comma separated public keys that may connect. Empty means everyone.
- `--netifc` - network interface for the outgoing traffic, when there is more than one.
- `--secure` - keep clients out of the server's local network. On by default.

Client flags:
- `--srv` - public key of the server.
- `--killswitch` - keep direct Internet access blocked while the client reconnects. By default it is restored.
- `--dns` - DNS server for the tunnel.
- `--mux` - number of parallel routes to the server.
- `--min-hops` - least number of intermediate visors on the route.

`skywire app vpn-client --help` lists the remaining flags.

## Encryption and Authentication

The Skywire route is encrypted between the two visors, and each visor is identified by its public key. The VPN adds no encryption of its own. The server decides access by the public key of the client.
