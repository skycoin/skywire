# vpn-server

`vpn-server` is the server of the Skywire VPN. All traffic of a
[vpn-client](../vpn-client/README.md) leaves through it.

```bash
skywire cli vpn server start
skywire cli vpn server start -w <pk>,<pk>
skywire cli vpn server status
skywire cli vpn server stop
```

It needs root, or administrator rights on Windows, because it creates a TUN
interface and sets up NAT. Client and server must be on different machines.

It runs on Linux, macOS and Windows. `--secure` works on Linux only, so on
macOS and Windows set `--secure=false`. Clients can then reach the server's
local network.

There is no passcode. Access is decided by the public key of the client, and an
empty whitelist accepts everyone.

| Flag | Meaning |
|---|---|
| `--whitelist` | comma separated public keys that may connect |
| `--netifc` | network interface for the outgoing traffic, found automatically when empty |
| `--secure` | keep clients out of the server's local network, default true |

```json
{
  "name": "vpn-server",
  "args": ["--whitelist", "<pk>,<pk>"],
  "auto_start": true,
  "port": 44
}
```

See [docs/vpn](../../../docs/vpn/README.md) for the user guide.
