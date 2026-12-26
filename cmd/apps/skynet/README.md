# SkyNet server

The `skynet` app exposes local TCP ports to other visors. A
[SkyNet client](../skynet-client/README.md) on another visor forwards such a
port to its own localhost.

```bash
skywire cli skynet srv start --ports 8080
skywire cli skynet srv start --ports 8080 --whitelist <pk>,<pk>
skywire cli skynet srv status
skywire cli skynet srv stop --name skynet-8080
```

The [user guide](../../../docs/guides/skynet.md) has the options and examples.
For a port that stays exposed across restarts, `skywire cli serve add` is the
simpler way.

## App flags

The visor starts the app with these flags in `args`. They are not all the same
as the flags of `skywire cli skynet srv start`.

| Flag | Meaning |
|---|---|
| `--ports` | comma separated list of local ports to expose |
| `--whitelist` | comma separated public keys that may connect, empty allows all |
| `--no-dmsg` | serve over skynet routes only, not over dmsg |
| `--rpc` | visor RPC address, default `localhost:3435` |

```json
{
  "name": "skynet-8080",
  "binary": "skynet",
  "args": ["--ports", "8080"],
  "auto_start": true,
  "port": 90
}
```

## How it works

The app registers each port with the visor over RPC and removes it again when
it stops. The visor itself accepts the connections, on skynet port 57 and over
dmsg, and checks the whitelist on both paths.
