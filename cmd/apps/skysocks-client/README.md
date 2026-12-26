# skysocks-client

`skysocks-client` connects to a [skysocks](../skysocks/README.md) server on
another visor and opens a SOCKS5 proxy on `127.0.0.1:1080`. Programs that use
this proxy reach the internet from the server's address.

```bash
skywire cli proxy list
skywire cli proxy start --pk <server-pk>
curl -x socks5h://127.0.0.1:1080 https://api.ipify.org
skywire cli proxy status
skywire cli proxy stop
```

To connect whenever the visor starts, set the server and `auto_start` in the
visor config. The server key is `--srv` here, and `--pk` on the command line.

```json
{
  "name": "skysocks-client",
  "args": ["--addr", "127.0.0.1:1080", "--srv", "<server-pk>"],
  "auto_start": true,
  "port": 13
}
```

See [docs/skysocks/client.md](../../../docs/skysocks/client.md) for the user
guide, and `skywire app skysocks client --help` for all flags of the app.
