# Remote shell without a visor: the standalone pty host

`skywire dmsg pty host` gives a remote shell on a machine, addressed by public
key, without running a visor there. A visor already has this built in (`pty` in
its config), so use the standalone host when:

- the machine does not run a visor
- the shell must stay up while the visor restarts
- you want a direct TCP way in for when dmsg is not reachable

[skywire-pty.md](../pty/skywire-pty.md) covers the pty of a visor, and
[standalone-pty.md](../pty/standalone-pty.md) the other standalone commands.

Three modes:

- **DMSG-only**: defaults. Listens on dmsg at the configured port
  (default 22). Reachable from peers via `skywire cli pty exec`.
- **DMSG + TCP**: add `--tcplisten :PORT` to additionally accept
  noise-XK on a direct TCP port. Same identity, same whitelist.
- **TCP-only** (`--no-dmsg`): skip the dmsg client + listener
  entirely. Use when DMSG is unavailable or undesired
  (emergency-recovery, air-gapped); pair with `--tcplisten` and
  `--sk-from-visor` to inherit the host visor's PK.

## Config

Write a config file with a new key:

```bash
skywire dmsg pty host confgen ./dmsgpty-host-config.json
```

Then add the keys that may connect to `wl`:

```json
{
  "sk": "<secret key, hex>",
  "dmsgdisc": "dmsg://<discovery-pk>:80",
  "dmsgsessions": 1,
  "dmsgport": 22,
  "wl": ["<peer-pk-1>", "<peer-pk-2>"],
  "cliaddr": "/tmp/pty.sock",
  "clinet": "unix"
}
```

- `wl` is the whitelist. An empty list rejects every request from another key.
  The host's own key (derived from `sk`) is always allowed.
- `cliaddr` and `clinet` are the local control socket. `skywire dmsg pty cli`
  uses it to drive the host from the same machine.

Most fields also have a flag. `--confstdin` reads the config from stdin.

## DMSG + TCP listener

```bash
skywire dmsg pty host -c ./dmsgpty-host-config.json --dmsgport 22 --tcplisten :2022
```

- `--dmsgport` is the dmsg port that peers dial.
- `--tcplisten :2022` also accepts direct TCP connections. The handshake and
  the whitelist are the same as on the dmsg side. A visor has the same entry
  in its own config as `pty.ssh_listen`.

### Reaching the TCP listener from outside the LAN

`--tcplisten :2022` binds on all interfaces. To accept connections
from the public internet, port-forward to the host:

- **Home / consumer router**: forward external TCP 2022 →
  `<host-lan-ip>:2022`. Allow inbound on the router firewall if
  required.
- **VPS / cloud host**: open the port in the provider's security
  group / cloud firewall. Also open the host firewall
  (`ufw allow 2022/tcp`, `firewall-cmd --add-port=2022/tcp
  --permanent`, etc.).
- **Mesh network (Tailscale, WireGuard, ZeroTier)**: bind to the
  mesh interface — `--tcplisten 100.x.y.z:2022` — and avoid
  exposing the port publicly. The mesh handles connectivity.
- **systemd socket-activation**: drop the `--tcplisten` flag and
  use `--listen-fd N` instead. systemd accepts the connection on
  a unit-defined `.socket` and hands the FD to a per-connection
  `dmsgpty-host@.service`. Lets you front the listener with
  TLS-terminating proxies or service-meshes that hand off raw FDs.

Peers connect from another host with:

```bash
skywire cli pty shell <host-pk>@<host-public-ip>:2022
```

The client uses the key of its local visor by default (`--visor-key`), or the
one given with `--sk`. That key must be on the host's whitelist.

To run a single command:

```bash
skywire cli pty shell <host-pk>@<host-public-ip>:2022 -- hostname
```

## TCP-only mode (no DMSG)

For air-gapped or DMSG-unreachable hosts:

```bash
skywire dmsg pty host -c ./dmsgpty-host-config.json --no-dmsg --tcplisten :2022 --sk-from-visor /opt/skywire/skywire.json
```

- `--no-dmsg` skips the dmsg.Client + dmsg listener. The host runs
  as a TCP-only daemon.
- `--sk-from-visor <skywire-config.json>` loads the SK from a
  visor's `.sk` field. Lets the dmsgpty-host share the visor's PK
  identity so the whitelist on the peer's visor (which trusts the
  visor's PK) also applies to direct pty access.
- `--listen-fd N` is an alternative to `--tcplisten` for
  socket-activation deployments — one connection per process,
  exits on session end.

## Check that it works

```bash
# on the host: the local control socket is up
ls -la /tmp/pty.sock

# from another machine: the TCP port answers
nc -zv <host-public-ip> 2022

# from another machine: open a shell on the host
skywire cli pty shell <host-pk>@<host-public-ip>:2022
```

## See also

- `skywire dmsg pty host --help` — full flag reference (the command
  is hidden from the generated command reference)
- [Standalone skychat](standalone-skychat.md) — analogous
  detached-from-visor pattern for the chat-app
