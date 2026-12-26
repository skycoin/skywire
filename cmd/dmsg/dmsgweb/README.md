# dmsg web

`skywire dmsg web` opens websites that are served over dmsg.
`skywire dmsg web srv` serves a local port over dmsg.

## Open a dmsg website

```bash
skywire dmsg web
curl -x socks5h://127.0.0.1:4445 http://<pk>.dmsg/
```

The proxy on port 4445 sends `.dmsg` names over dmsg. It dials all other names
from this machine, or through the SOCKS5 proxy that `--addproxy` names.

To map one dmsg address to a local port as a plain TCP tunnel, without the
proxy:

```bash
skywire dmsg web --resolve <pk>:80 --port 8080
curl http://127.0.0.1:8080
```

## Serve a local port

```bash
skywire dmsg web srv --lport 8086 --dport 80
```

`--wl <pk>,<pk>` lets only these keys connect. Without `--sk` the server gets a
new random key at every start, so its address changes. Any TCP protocol works.

A running visor can do the same with `skywire cli serve add`.

## Config file

Both commands read their settings from a file when it is named in the
environment. `--envs` prints an example.

```bash
DMSGWEB=/path/to/dmsgweb.conf skywire dmsg web
DMSGWEBSRV=/path/to/dmsgwebsrv.conf skywire dmsg web srv
```

All flags are in the [command reference](../../../docs/skywire/dmsg/web/README.md).
