# Network map

`skywire cli tp viz` shows the visors of the network and the transports between
them as a graph in the browser.

**From the running visor.** This also shows the routes and transports of your
own visor and lets you start and stop its apps:

```
skywire cli tp viz --visor
skywire cli tp viz --status
skywire cli tp viz --stop
```

It runs until `--stop` or until the visor restarts.

**On its own.** This shows only the public network data and runs until you
press Ctrl-C:

```
skywire cli tp viz
```

Open `http://127.0.0.1:8080`. In this mode `-a` and `-p` change the address and
the port.

What the page shows:

- **Visors** as nodes. A node with more transports is larger. Green is online,
  red is offline, yellow is not in the uptime data.
- **Transports** as lines, colored by type: stcpr green, sudph blue, dmsg
  yellow. Filters hide a type.
- **Services** such as public proxies and VPN servers.
- **Groups** by country or by shared IP address. On its own the page knows IP
  groups only when `--survey-dir` names a folder with visor surveys.

Click a node to see its transports. Click its key to copy it.

The network data is cached under `/tmp` for 5 minutes. `--no-cache` turns that
off. This page is separate from the [hypervisor](hypervisor.md) web UI.
