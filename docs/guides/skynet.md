# Using SkyNet port forwarding

SkyNet enables peer-to-peer port forwarding over Skywire transports.
Unlike DmsgWeb which routes through DMSG servers, SkyNet uses direct
peer-to-peer connections (STCPR, SUDPH) when available.

## Running a SkyNet Server

To expose a local port over the Skywire network:

```bash
# Start a server exposing local port 8080
skywire cli skynet srv start --ports 8080

# Start with a custom name
skywire cli skynet srv start --ports 3000 --name my-web-server

# Restrict access to specific public keys (whitelist)
skywire cli skynet srv start --ports 8080 --whitelist 02abc...,03def...
```

Check server status:
```bash
skywire cli skynet srv status
```

Stop a server (by instance name, default `skynet-<first-port>`):
```bash
skywire cli skynet srv stop --name skynet-8080
```

## Connecting with SkyNet Client

To forward a remote SkyNet server port to your localhost:

```bash
# Connect to a remote server and forward to local port
skywire cli skynet start --pk <server-public-key> --remote 8080 --local 9000

# A non-HTTP service (database, SSH, …) works the same way
skywire cli skynet start --pk <server-pk> --remote 3306 --local 3306
```

This makes the remote service available at `localhost:9000`.

Check client status:
```bash
skywire cli skynet status
```

Stop a client:
```bash
skywire cli skynet stop --name skynet-client-9000
```

## Connecting from the hypervisor UI

The Skynet page of the hypervisor UI also maps a remote port to a local one.
The local port answers only on the visor's own machine, unless you tick "Share
with the local network". The list shows which ports are shared. Ports mapped
by a version older than this setting stay shared. An older visor always
shares the port, and the UI says so.

## When skynet routes fail: dmsg fallback

A skynet route needs a transport between the visors or through others. When
both visors are behind NAT, or behind double NAT, no route may come up. The
client then falls back to dmsg, which every visor reaches through the dmsg
servers.

```bash
# auto is the default: skynet first, dmsg for a connection when no skynet
# route comes up within 5 seconds
skywire cli skynet start --pk <server-pk> --remote 8096 --local 8096

# one path only
skywire cli skynet start --pk <server-pk> --remote 8096 --local 8096 --transport skynet
skywire cli skynet start --pk <server-pk> --remote 8096 --local 8096 --transport dmsg
```

After skynet fails, auto sends connections straight over dmsg for a minute,
then tries skynet again. A skynet route that comes up late stays warm, so the
next connection uses it. When a route flag such as `--direct`, `--routes` or
`--min-hops` is set the default is `skynet`, since dmsg would not give the
route those flags ask for.

The server serves its ports over dmsg too unless it was started with
`--dmsg=false`. Its `--whitelist` applies on both paths: a key that is not on
it is refused over skynet and over dmsg alike.

`skywire cli skynet status` shows the paths each forward holds, such as
`1 skynet route group(s), 2 dmsg connection(s)`. Every skynet connection of a
forward rides one route group, so the route groups view lists that group, and
status.skywire lists the dmsg connections beside it.
`http://status.skywire/` lists the dmsg connections beside it.
## Example: Exposing a Web Server

On the server visor:
```bash
# Start a local web server (e.g., on port 8080)
python -m http.server 8080

# Expose it via SkyNet
skywire cli skynet srv start --ports 8080
```

On the client visor:
```bash
# Get the server's public key
SERVER_PK="02abc..."

# Forward remote port 8080 to local port 9000
skywire cli skynet start --pk $SERVER_PK --remote 8080 --local 9000

# Access the remote web server locally
curl http://localhost:9000
```
