# skywire cli skynet

`skywire cli skynet` forwards TCP ports between visors. The
[user guide](../../../../docs/guides/skynet.md) explains it, and
`--help` on each command lists all flags.

Forward a port of a remote visor to this machine:

```bash
skywire cli skynet start --pk <server-pk> --remote 8080 --local 9000
skywire cli skynet status
skywire cli skynet stop --name skynet-client-9000
```

Expose a local port, as an app that you start and stop:

```bash
skywire cli skynet srv start --ports 8080
skywire cli skynet srv status
skywire cli skynet srv stop --name skynet-8080
```

Expose a local port permanently, with `skywire cli serve`:

```bash
skywire cli serve add 8080 --to 127.0.0.1:8080
skywire cli serve whitelist 8080 <pk>,<pk>
skywire cli serve ls
skywire cli serve rm 8080
```

The apps behind the first two are described in
[cmd/apps/skynet-client](../../../apps/skynet-client/README.md) and
[cmd/apps/skynet](../../../apps/skynet/README.md).

## When it does not work

- `skywire cli skynet status` shows the state of each client and the paths it
  uses.
- The service must listen on the server before a client can use it.
- The local port of a client must be free. Try another `--local` port.
- The key of the client must be on the whitelist of the server, if it has one.
