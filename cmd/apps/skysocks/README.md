# skysocks

`skysocks` is the server of the SOCKS5 proxy over Skywire. Clients on other
visors reach the internet through it. The other half is
[skysocks-client](../skysocks-client/README.md).

```bash
skywire cli proxy server start
skywire cli proxy server start -w <pk>,<pk>
skywire cli proxy server status
skywire cli proxy server stop
```

A generated config starts the server with the visor. `skywire cli config gen
--serveproxy=false` turns that off, and `--proxywl <pk>,<pk>` limits who may
connect. There is no passcode. Access is decided by the public key of the
client, and an empty whitelist accepts everyone.

```json
{
  "name": "skysocks",
  "args": ["--whitelist", "<pk>,<pk>"],
  "auto_start": true,
  "port": 3
}
```

See [docs/skysocks](../../../docs/skysocks/README.md) for the user guide.
