# Example server app

`example-server-app` answers the [example-client-app](../example-client-app/README.md)
on another visor. The visor starts it from its config.

Build it. The binary goes to `build/apps`:

```sh
make example-apps
```

Add it to `launcher.apps` in the visor config, and set `launcher.bin_path` to the
directory with the binary:

```json
{
  "name": "example-server-app",
  "binary": "example-server-app",
  "auto_start": true,
  "port": 45
}
```

Then start the visor with `skywire visor -c skywire-config.json`.
