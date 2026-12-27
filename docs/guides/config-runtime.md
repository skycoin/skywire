# Visor configuration — runtime changes

How to change a running visor with the CLI, and how long each change lasts.
Most changes take effect at once, without a restart.

For config file changes (`autoconfig`, `config gen`, `config update`, SKYENV),
see [config-gen.md](config-gen.md).

## The two commands to know

On a packaged install, `sudo skywire autoconfig` with the flag for a setting is
the usual way to change it for good. See [configuration.md](configuration.md).
The commands here change a visor while it runs.

`config set` changes any config field on the running visor, writes it to the
config file and saves it to `/etc/skywire.conf` where it has a variable:

```bash
skywire cli config set log_level=debug
skywire cli config set routing.min_hops=1 transport.public_autoconnect=false
skywire cli config set 'launcher.apps[skysocks].auto_start=false'
```

For each field it prints whether the change is `live` or `restart-required`,
and the variable it was saved as:

```
routing.min_hops: 1 -> 2 (live, saved as MINHOPS in skywire.conf)
```

It warns about a field that has no variable, because the next autoconfig run
may drop that change. `--restart` halts the visor after a change that needs it,
so that the service manager starts it again. `skywire cli config set --help`
lists the fields that apply live.

`routing.min_hops=0` turns routing off. Apps on this visor then get no routes.
They still connect over a direct transport, or over dmsg where they can use it.
Use `1` for no minimum.

`visor skyenv` shows and edits `/etc/skywire.conf`, the file a config is
generated from. Settings are named by their `skywire autoconfig` flag:

```bash
skywire cli visor skyenv
skywire cli visor skyenv ishv=true hvpks=<pk1>,<pk2>
skywire cli visor skyenv --unset hvpks
```

These edits take effect the next time `skywire autoconfig` runs.

Do not edit `skywire-config.json` by hand while the visor runs. The visor
writes the file itself and overwrites the edit.

## How long a change lasts

On a packaged install, `/etc/skywire.conf` is the source of truth and
`skywire-config.json` is generated from it. A package install or update runs
`skywire autoconfig`, which generates the JSON again. A change therefore has
one of these lifetimes:

1. **Runtime only.** Held in the running visor and gone at the next restart.
   Examples: `proxy mux mode`, `tp auto`, `visor hv enable` without `-w`.
2. **Written to the JSON.** Survives a restart. A regeneration carries some
   of these over and drops the others.
3. **Also written to `/etc/skywire.conf`.** Survives a package update. The
   visor does this itself when it writes its config, for the settings that
   have a SKYENV variable, if its config was generated from a `skywire.conf`.

Settings that the visor copies to `skywire.conf` include:

- `hypervisors`, `pty.whitelist`, `is_public`, `log_level`, `reward_address`
- `routing.min_hops`, `routing.policy_per_dial`, `routing.calculate_routes`,
  `routing.mux_fec`
- `transport.public_autoconnect`, `transport.autoconnect` and the transport
  ports
- the hypervisor switches and its addresses
- the resolving proxies: enabled, bind address and upstream
- autostart of the built-in apps, such as skychat, skysocks and vpn-server
- app settings that have a variable: the whitelists of vpn-server and skysocks,
  `--secure` and `--netifc` of vpn-server, the server key of vpn-client and
  skysocks-client, the VPN killswitch, and the settings of skychat,
  skycoin-web, skycoin-daemon and vpn-router

The WiFi passphrase of vpn-router is not copied, because every user of the
machine can usually read `skywire.conf`. If `VPNROUTERPASSPHRASE` is set
there, change it there.

`config gen -r`, which autoconfig runs, also carries state over from the old
JSON when no SKYENV variable sets it. That covers the secret key, the launcher
apps (`auto_start`, `args`, `env`, `launcher_mode`, `restart_policy`, `routing_policy` and the
apps you added), `routing.router_settings`, `launcher.app_settings`,
`dmsg.protocol`, `dmsg.carriers`, `persistent_transports`, `pty_fs_mounts` and
`embedded_services`.

For anything else that must survive an update, set the variable in
`skywire.conf`. See [the SKYENV variables](config-gen.md#skyenv-variables).

### Skip autoconfig in a package update

Set `NOAUTOCONFIG=true` in the environment of the install command:

```bash
sudo NOAUTOCONFIG=true apt install skywire-bin
```

It is read from the environment only. A line in `/etc/skywire.conf` has no
effect.

**Warning:** if you skip autoconfig, you must update the config yourself when
a new version is released. The reward system checks the **config version**,
not only the version of the program, so a visor that runs a new binary with
an old config may lose reward eligibility. Run `skywire autoconfig`, or
`skywire cli config gen -r` where there is no package, to regenerate the
config and keep the keys.

## Inspecting the Current Config

```bash
# Show the full running config
skywire cli config show

# Show a specific section
skywire cli config show .dmsg
skywire cli config show .routing
skywire cli config show .transport

# Show a specific field
skywire cli config show .dmsg.sessions_count
skywire cli config show .transport.public_autoconnect
skywire cli config show .log_level

# Query nested structures
skywire cli config show '.launcher.apps[] | .name'
skywire cli config show '.launcher.apps[] | select(.auto_start == true) | .name'
skywire cli config show .routing.route_setup_nodes

# Show config file path
skywire cli config show --path
```

The filter argument uses [jq syntax](https://jqlang.github.io/jq/manual/).

## DMSG (`dmsg`)

| Config field | Runtime command |
|---|---|
| `dmsg.sessions_count` | `skywire cli dmsg set-sessions -n <count>` |
| `dmsg.discovery`, `dmsg.servers`, `dmsg.protocol` | Needs a restart |

Config gen: [`MINDMSGSESS`](config-gen.md#deployment)

## Transport (`transport`)

| Config field | Runtime command |
|---|---|
| `transport.public_autoconnect` | `skywire cli config set transport.public_autoconnect=true` |
| public autoconnect until the next restart | `skywire cli tp auto on\|off` |
| `is_public` | `skywire cli tp public true\|false` |
| `transport.transport_port`, `transport.stcpr_port`, `transport.sudph_port` | Needs a restart |

Config gen: [`VISORISPUBLIC`, `DISABLEPUBLICAUTOCONN`](config-gen.md#transports),
[`TRANSPORTPORT`, `STCPRPORT`, `SUDPHPORT`](config-gen.md#ports)

## Routing (`routing`)

| Config field | Runtime command |
|---|---|
| `routing.min_hops` | `skywire cli route minhops <n>` |
| `routing.calculate_routes` | `skywire cli route calc --enable\|--disable` |
| `routing.router_settings` | `skywire cli route settings` |
| `routing.route_setup_nodes` | Needs a restart |

Config gen: [`MINHOPS`, `ROUTESETUPPKS`, `CALCULATEROUTES`](config-gen.md#routing)

## Apps (`launcher`)

| Config field | Runtime command |
|---|---|
| `launcher.apps[].auto_start` | `skywire cli visor app arg autostart <name> true\|false` |
| `launcher.apps[].args` | `skywire cli visor app args <name> "<args>"` |
| VPN client killswitch | `skywire cli visor app arg killswitch <name> true\|false` |
| VPN server secure mode | `skywire cli visor app arg secure <name> true\|false` |
| VPN server network interface | `skywire cli visor app arg netifc <name> <iface\|remove>` |
| server a client app connects to | `skywire cli visor app arg pk <name> <pk>` |
| whitelist of `skysocks` or `vpn-server` | `skywire cli visor app arg whitelist <name> <pks\|none>` |
| routing policy | `skywire cli visor app arg routing-policy <name> <policy>` |

Config gen: [`VPNSERVER`, `PROXYSERVER` and the others](config-gen.md#apps)

## Resolving proxies

The `dmsg_web` and `skynet_web` sections.

| Change | Runtime command |
|---|---|
| on or off until the next restart | `skywire cli resolver up`, `skywire cli resolver down` |
| `dmsg_web.enable`, `skynet_web.enable` | `skywire cli config set dmsg_web.enable=true` |
| bind address, written to the config | `skywire cli resolver up --bind <ip>` |
| upstream SOCKS5 proxy, written to the config | `skywire cli config set dmsg_web.upstream_socks=<host:port>` |

`resolver up` takes `--dmsg-only` or `--skynet-only` for one of the two. See
[resolving-proxy.md](resolving-proxy.md).

Config gen: [`DMSGWEB`, `SKYNETWEB`](config-gen.md#apps)

## Hypervisor (`hypervisor`)

| Config field | Runtime command |
|---|---|
| `hypervisor.enable` | `skywire cli visor hv enable -w`, `skywire cli visor hv disable -w` |
| `hypervisors` (add or remove a remote hypervisor) | `skywire cli visor hv add <pk>`, `skywire cli visor hv rm <pk>` |
| `pty.whitelist` | `skywire cli config set pty.whitelist='["<pk>"]'` |

`hv add` connects to the hypervisor and gives its key access to this visor's
RPC and terminal at once. The key is written to the config, and to
`HYPERVISORPKS` in `/etc/skywire.conf` as described above. See
[remote-visor-cli.md](remote-visor-cli.md) for what that access allows.

Config gen: [`ISHYPERVISOR`](config-gen.md#hypervisor-ui),
[`HYPERVISORPKS`, `DMSGPTYPKS`](config-gen.md#remote-access)

## Log level (`log_level`)

```bash
skywire cli config set log_level=debug
```

Config gen: [`LOGLVL`](config-gen.md#miscellaneous)

## Survey whitelist (`survey_whitelist`)

Needs a restart. Config gen: [`SURVEYPKS`](config-gen.md#survey-access)

## Reward address

```bash
skywire cli reward <xpub>
```

A single address instead of an xpub needs `--accept-risk`. See
[reward-xpub.md](reward-xpub.md).

Config gen: [`REWARDSKYADDR`](config-gen.md#rewards)

## Served ports

Ports served to the network are stored in `forwarded_ports.json` in the
visor's local folder, not in the visor config. Changes are immediate and
persistent.

```bash
skywire cli serve                                  # list
skywire cli serve add 8080 --to 8080 --whitelist <pk1>,<pk2>
skywire cli serve whitelist 8080 <pk1>             # replace the whitelist
skywire cli serve whitelist 8080 clear --force     # open to every visor
skywire cli serve rm 8080
```

Removing a port closes its open connections. Changing the whitelist closes
the open connections of keys that are no longer on it.

See also: [Port forwarding](../skywire_forwarding.md)
