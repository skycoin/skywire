# SkyNet client

The `skynet-client` app forwards a TCP port that another visor exposes to a
port on localhost. The other side runs a
[SkyNet server](../skynet/README.md) or `skywire cli serve`.

```bash
skywire cli skynet start --pk <server-pk> --remote 8080 --local 9000
curl http://localhost:9000
skywire cli skynet status
skywire cli skynet stop --name skynet-client-9000
```

It works for any TCP service. Several clients can run at once, each under its
own name. The default name is `skynet-client-<local-port>`. `stop` without a
name stops all of them.

By default a connection uses a skynet route, and falls back to dmsg when no
route comes up within 5 seconds. `--transport skynet` or `--transport dmsg`
allows one path only. The [user guide](../../../docs/guides/skynet.md) explains
this and the route options.

## App flags

The visor starts the app with these flags in `args`. The server key is `--srv`
here, and `--pk` on the command line above.

```json
{
  "name": "skynet-client-9000",
  "binary": "skynet-client",
  "args": ["--srv", "<server-pk>", "--remote", "8080", "--local", "9000"],
  "auto_start": true,
  "port": 91
}
```

`port` is the routing port of this app. It must differ from the port of every
other app in the config.
