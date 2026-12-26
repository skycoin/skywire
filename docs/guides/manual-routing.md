# Manual routing

You rarely need this page. An app that connects to another visor plans and sets
up its own route. There are two reasons to step in:

- You want an app to use a path that you choose.
- You want to look at or install single routing rules, to debug or test the
  routing layer.

## Choose the path for an app

Calculate a route, look at it, and start the app on it:

```
skywire cli route calc <server-pk> --count 1 --json > route.json
skywire cli proxy start --pk <server-pk> --route route.json
```

`--route` pins one tunnel to that path, so it cannot be combined with
`--tunnels` above 1.

A session that is already running can get and lose paths. The group commands
work for the VPN client too, with `-n vpn-client`:

```
skywire cli proxy mux info
skywire cli proxy mux add --route route.json
skywire cli proxy mux rm <transport-id>
```

[multipath.md](multipath.md) covers these commands.

## Find a path

`route calc` works the path out on your machine from transport discovery data:

```
skywire cli route calc <dst-pk>
skywire cli route calc <src-pk> <dst-pk> --count 5 --by-latency
```

`route find` asks the route finder service instead. With one key the source is
your visor:

```
skywire cli route find <dst-pk>
skywire cli route find <src-pk> <dst-pk> --min 2 --max 3
```

`route trace <pk>` pings each hop on the way to a visor.

A route of N hops passes N-1 visors in between. `--min 2` asks for at least one.

## Routing rules

A route is a chain of rules, one on each visor it passes. Each visor only knows
its own rules. There are three types:

| Command | Rule | Where it goes |
|---|---|---|
| `route add fwd` | forward | the visor where the route starts |
| `route add intfwd` | intermediary forward | each visor in between |
| `route add app` | consume | the visor where the route ends |

List the rules of your visor, show one, and show the next free route ID:

```
skywire cli route
skywire cli route -i <route-id>
skywire cli route -n
```

Remove one rule, or all of them:

```
skywire cli route rm <route-id>
skywire cli route rm --all
```

!!! warning "Rules do not steer apps"
    An app that connects sets up its own route and does not look for a rule
    with a matching key and port. Use the commands at the top of this page to
    choose the path of an app. `route rm --all` also removes the rules of
    running apps.

### Example: a rule chain over one visor in between

The chain goes from A over B to C. It uses the VPN client port 43 and the VPN
server port 44. Each visor needs a transport to the next one. Get its ID there
with:

```
skywire cli tp -p <next-pk>
```

The route IDs 1, 2 and 3 are examples. Use a free ID on each visor. The next
route ID (`-j`) must be the ID of the rule on the next visor.

On A, where the route starts:

```
skywire cli route add fwd -i 1 -j 2 -k <tpid-A-B> -l <pk-A> -m 43 -p <pk-C> -q 44
```

On B, in between:

```
skywire cli route add intfwd -i 2 -j 3 -k <tpid-B-C>
```

On C, where it ends:

```
skywire cli route add app -i 3 -l <pk-C> -m 44 -p <pk-A> -q 43
```

This is one direction. Traffic back from C to A needs a chain of its own.

A rule expires after 10 minutes without traffic. Give `--keep-alive 1h` to
`route add` for a longer time.

| Flag | Meaning |
|---|---|
| `-i` | route ID on this visor |
| `-j` | route ID on the next visor |
| `-k` | ID of the transport to the next visor |
| `-l`, `-m` | public key and port of this end |
| `-p`, `-q` | public key and port of the other end |

## App ports

| Port | App |
|---|---|
| 1 | skychat |
| 3 | skysocks, the proxy server |
| 13 | skysocks-client |
| 43 | vpn-client |
| 44 | vpn-server |

`skywire cli visor app ls` shows the apps of your visor and their ports.

## When a rule chain does not work

- Check that each transport is still there with `skywire cli tp`. A transport
  that was closed and opened again between the same two visors with the same
  type has the same ID.
- Check that each `-j` is the ID of the rule on the next visor.
- Check that the rules have not expired with `skywire cli route`.

## Related

- [multipath.md](multipath.md): several routes for one connection, and routing policies
- [transports.md](transports.md): the links that routes are made of
- [remote-visor-cli.md](remote-visor-cli.md): run these commands on another visor
