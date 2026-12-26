# Serving Localhost Ports Over Skywire

Expose local TCP ports over the Skywire network (skynet and/or DMSG).
Remote visors can connect via skynet routes or DMSG.

This is the generic recipe for running **any** app over skynet/dmsg — no
public IP, no DNS, no CA. Two halves:

1. **Far end** — the host running the app forwards its port (`serve add`),
   making it reachable at `<base32-pk>.dmsg` / `.skynet`. For HTTP you can
   forward straight to the app (built-in reverse-proxy) or via a real reverse
   proxy like Caddy for multiple vhosted sites — [see below](#hosting-a-website).
2. **Near end** — the client reaches it with `skywire cli got`, or points a
   browser at the [resolving proxy](#reaching-a-served-app) and visits the
   `.dmsg` / `.skynet` hostname.

As long as the far end has forwarded the port, the near end just needs the
resolving proxy and the hostname.

The commands live under `skywire cli serve`.

## Managing Served Ports

### Add a port

```bash
skywire cli serve add <port> [flags]
```

Flags:
- `--to <host:port|port>`: the local target. `9883` means `localhost:9883`.
  A `host:port` may also name another machine on the LAN.
- `-l, --label`: label shown on the visor landing page
- `-d, --desc`: description on the landing page
- `--skynet` / `--dmsg`: expose over each network face (default: both)
- `--landing`: show a link on the visor landing page (default: true)
- `--whitelist`: comma-separated PKs allowed to access the port
  (empty = allow all peers)
- `--preserve-host`: for port 80, pass the original `Host` header to the
  backend
- `--inject-pk`: for HTTP, add the caller's public key as a header, see
  [PK-aware websites](guides/skynet-website-auth.md)
- `--visor-pages`: serve the visor's own landing page on this port

Examples:

```bash
# Forward port 8080 with defaults (skynet + DMSG, landing-page link)
skywire cli serve add 8080 --to 8080

# Same thing with metadata
skywire cli serve add 8080 --to 8080 --label "My App" --desc "Web dashboard"

# Skynet only
skywire cli serve add 3000 --to 3000 --dmsg=false

# Replace the landing page on the bare name with your own site (vhosts,
# below, serve other names on port 80)
skywire cli serve add 80 --to 127.0.0.1:3000 --label "My Website"
```

Port 80 is an HTTP reverse proxy through the visor's web server. Every other
port is raw TCP.

### Remove a port

```bash
skywire cli serve rm <port>
```

This stops the forward and closes its open connections.

### List served ports

```bash
skywire cli serve            # bare command lists (default action)
skywire cli serve ls         # explicit alias
```

Output columns: `PORT`, `TO`, `LABEL`, `SKYNET`, `DMSG`, `LANDING`,
`DESCRIPTION`.

## Hosting a Website

To serve a static website on your visor's port 80:

```bash
# Start a local file server (the static-file helper)
skywire cli util serve /path/to/site
# Output: Serving /path/to/site on http://127.0.0.1:43210

# Reverse-proxy port 80 to it
skywire cli serve add 80 --to 127.0.0.1:43210 --label "My Site"
```

The visor's system endpoints (`/health`, `/node-info`, `/services`) are
always reachable — the website only replaces unmatched routes.

WebSocket upgrades on port 80 are passed to the site. The proxy sets the
`Origin` header of an upgrade to the local target.

### Without a reverse proxy — one app, no extra software

The example above is the zero-dependency path: the visor has a **built-in
port-80 HTTP reverse-proxy**, so a single site needs nothing but the one
`serve add` command. The visor forwards port-80 HTTP straight to your local
app. Good for a single dashboard, API, or static site.

### Many sites by name: vhosts

The visor's port 80 picks a site by the name it was asked for. The resolving
proxy turns `http://example.com.<label>.skynet/` into a request for
`example.com`, so one visor can serve many named sites. The bare
`<label>.skynet` is the visor's own name and keeps its landing page and its
routes (`/health`, `/ping`, `/services`, `/node-info`).

A vhost serves one name from a local service, with no reverse proxy needed:

```bash
skywire cli serve vhost add status --to 8092
skywire cli serve vhost add blog --to 127.0.0.1:4000 --alias blog.example.org
```

The vhost named `*` takes every name no other vhost has. Point it at Caddy or
nginx and that server chooses the site by Host, as it does on clearnet:

```bash
skywire cli serve vhost add '*' --to 80 --preserve-host
```

`skywire cli serve vhost` lists them and `serve vhost rm <name>` removes one.

### Your own landing page

The bare name's page is set apart from the vhosts. `serve add 80` replaces the
landing page with a local site of your own, and the vhosts stay as they are:

```bash
skywire cli serve add 80 --to 127.0.0.1:8080
```

The site can be anything local, including the same Caddy on a second port:

```caddyfile
http://:8080 {
	root * /srv/landing
	file_server
}
```

The visor's routes still answer on the bare name. `serve rm 80` brings the
default landing page back and keeps the vhosts.

Older setups sent port 80 straight to Caddy with `serve add 80 --to
127.0.0.1:80 --preserve-host`. That still works, but Caddy then also gets the
bare name, so the landing page is gone. To move to a catch-all vhost:

```bash
skywire cli serve vhost add '*' --to 80 --preserve-host
skywire cli serve rm 80
```

### HTTPS and per-PK auth → "websites over skywire"

That's a whole topic of its own — **websites over skywire** — covered in depth
elsewhere so it isn't re-explained here:

- **[PK-aware websites over skynet / dmsg](guides/skynet-website-auth.md)** —
  the Caddy config, serving on skynet + clearnet at once, `inject_pk`, and the
  trust boundary. (`node.skycoin.com` serves its whole stack — node API,
  explorer, blog — from one visor this way.)
- **[Resolver TLS mode](skynet-tls.md)** — HTTPS for `.dmsg`/`.skynet` browser
  requests, and the base32 hostname format.

Rule of thumb: **one HTTP app → the built-in proxy** above; **a few named
sites → vhosts**; **many sites / HTTPS / auth → a reverse proxy behind the `*`
vhost** and those two guides.

## Access Control

A served port can have a list of public keys that may connect. An empty list
means that every authenticated peer may connect.

```bash
skywire cli serve whitelist 8080 <pk>,<pk>       # replace the list
skywire cli serve whitelist 8080 clear --force   # open the port to all peers
```

A change applies at once. Connections from keys that are no longer allowed are
closed.

Port 80 has these levels of access:

- `/health`, `/services` and `/feeds` are open to everyone.
- `/node-info` is open to the survey whitelist, to the visor's hypervisors and
  to the keys on its pty whitelist.
- `/skywire.log` and `/debug/pprof` are open to the hypervisors and the pty
  whitelist only. See [visor logging](visor-logging-access.md).
- The website follows the `--whitelist` of the served port.

## Reaching a Served App

Once a port is served, any peer visor can reach it. There's nothing
app-specific about this — it's the same for a website, an API, a database,
or SSH.

### From the CLI

`skywire cli got` is a unified HTTP client that speaks `http://`,
`https://`, `skynet://` and `dmsg://`. The skywire schemes are
routed through the local visor's RPC.

```bash
skywire cli got skynet://<public-key>/path
skywire cli got skynet://<public-key>:<port>/path
skywire cli got dmsg://<public-key>:<port>/path
skywire cli got req POST skynet://<public-key>/endpoint -D '{"key":"val"}'
skywire cli got dl skynet://<public-key>/large-file -o output.file
```

### From a browser (or any app) — the resolving proxy

The visor has a resolving proxy for `.dmsg` and `.skynet` names. Turn it on and
point the browser, or any program that speaks SOCKS5, at it. No DNS and no
public certificate authority is involved:

```bash
skywire cli resolver up
```

Set the browser's proxy to `socks5h://127.0.0.1:4445`. With `socks5h` the proxy
resolves the name and not the browser. Then visit:

```
http://<base32-pk>.skynet/           a visor
http://<base32-pk>.dmsg/             the same visor over dmsg
http://<name>.<base32-pk>.dmsg/      a named site on it
```

[The resolving proxy guide](guides/resolving-proxy.md) has the details. A host
without a visor can run `skywire dmsg web`, which resolves `.dmsg` names only.

The `<base32-pk>` label is the DNS-safe form of a visor's public key:

```bash
skywire cli visor pk dnslabel <hex-pk>
# → aong2hr4en7v6bnxr3az5hzruad7qsbv27xr5ajioyicfaor3n2mc
# so node.skycoin.com is reachable at
#   node.skycoin.com.aong2hr4en7v6bnxr3az5hzruad7qsbv27xr5ajioyicfaor3n2mc.dmsg
```

The browser window of the desk opens the same names without any proxy setting,
see [the real-origin browser](real-origin-browser.md). For HTTPS over the mesh,
see [Resolver TLS mode](skynet-tls.md).

## Persistence

Served-port configuration lives in `<local_path>/forwarded_ports.json` and
persists across visor restarts. It is separate from the visor config
file.

## RPC Integration

Applications can manage served ports programmatically:

```go
rpcClient.RegisterForwardedPort(visorapi.ForwardedPort{
    Port:          8080,
    LocalPort:     8080,
    Label:         "My App",
    Skynet:        true,
    DMSG:          true,
    ShowOnLanding: true,
})

rpcClient.DeregisterTCPPort(8080)

ports, _ := rpcClient.ListForwardedPorts()
```
