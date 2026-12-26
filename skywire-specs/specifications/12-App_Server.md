# App Server

| Status   | Implemented |
|----------|------|
| Revision | 2026-12-26, skywire 39326defb |
| Code     | `pkg/app`, `pkg/app/appserver`, `pkg/app/launcher` |

The *App Server* (`pkg/app/appserver/`) manages the lifecycle of Skywire applications within a visor. It handles process management, inter-process communication, and network connectivity for apps.

## Application Types

### Internal Apps

Internal apps run as goroutines within the visor process. This is the default for the apps that are part of the skywire binary:
- **skychat**: messaging over Skywire routes
- **vpn-server** / **vpn-client**: VPN over Skywire routes
- **skysocks** / **skysocks-client**: SOCKS5 proxy over Skywire routes
- **skynet** / **skynet-client**: port forwarding over Skywire routes

`skywire cli visor app catalog` lists every app the visor can run.

### External Apps

External apps run as separate processes. The visor passes the app its configuration as JSON in the environment variable `PROC_CONFIG`. The app connects back to the app server on the TCP address `launcher.server_addr` and authenticates with the key from that configuration.

## App Configuration

Apps are configured in the `launcher.apps` section of the visor config:

```json
{
  "name": "skychat",
  "args": ["--addr", ":8001"],
  "auto_start": true,
  "port": 1
}
```

| Field | Description |
|---|---|
| `name` | Name of the app entry, unique in the list |
| `binary` | Program to run, looked up in `launcher.bin_path`. Empty means the app named by `name`. |
| `args` | Command-line arguments passed to the app |
| `auto_start` | Whether to start the app on visor startup |
| `port` | Skywire routing port the app listens on |
| `launcher_mode` | `internal` or `external`. Empty means external when `binary` is set, internal otherwise. |
| `restart_policy` | `on-failure` or `always`. Empty means the app stays stopped when it exits. |
| `user`, `group`, `work_dir`, `env` | User, group, working directory and extra environment of an external app |

## App Network Interface

Apps communicate over the Skywire network via the `appnet` package. When an app opens a connection to a remote visor, the visor's router establishes a route and provides the app with a bidirectional stream.

The app server tracks:
- Running app processes and their PIDs
- App connection states
- App logs (read with `skywire cli visor app log <name> <timestamp>`)

## Runtime App Management

| Action | CLI command |
|---|---|
| List apps | `skywire cli visor app ls` |
| Start app | `skywire cli visor app start <name>` |
| Stop app | `skywire cli visor app stop <name>` |
| Set autostart | `skywire cli visor app arg autostart <name> true\|false` |
| Set killswitch | `skywire cli visor app arg killswitch <name> true\|false` |
| Set secure mode | `skywire cli visor app arg secure <name> true\|false` |
| Set network interface | `skywire cli visor app arg netifc <name> <iface>` |
| View logs | `skywire cli visor app log <name> <timestamp>`, where `beginning` as timestamp prints the whole log |
