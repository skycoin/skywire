# Skywire Configuration

The skywire visor runs from a JSON config file. There are two ways to
produce one, and which you should use depends on how skywire was
installed.

## Which one: `autoconfig` or `config gen`

**With a package (apt, pacman, the Windows or macOS installer), change settings
with `skywire autoconfig`:**

```
sudo skywire autoconfig --ishv --transport-port 7773
```

It writes each setting to `/etc/skywire.conf`, generates the JSON config from
that file and restarts the visor. You can also edit `/etc/skywire.conf`
yourself and then run `sudo skywire autoconfig`.

Every package update runs `skywire autoconfig` again. So `/etc/skywire.conf` is
the config that lasts, and the JSON is made from it. A change made only in the
JSON, by hand or with `cli config gen` or `cli config update`, can be gone
after the next update.

Commands that change the running visor, such as `skywire cli config set` and
`skywire cli visor hv add`, also save the setting to `/etc/skywire.conf` where
it has a variable. `config set` prints which one. See
[config-runtime.md](config-runtime.md).

**Without a package, change the JSON.** Nothing generates it again unless you
do, so use `cli config set` on a running visor, or edit the file while the
visor is stopped.

`autoconfig --help` lists the flags; each one it accepts corresponds to
a line it writes into `/etc/skywire.conf`. A setting there also wins over the
existing config: `ISHYPERVISOR=false`, which `skywire autoconfig --no-ishv`
writes, turns the hypervisor off and keeps it off. When the variable is not
set, a new install gets a hypervisor and an existing config keeps what it has.

**`skywire cli config gen` is the lower-level tool.** Reach for it when
there is no package and no SKYENV file — a checkout, a container, a
one-off config written somewhere specific — or when you want a config
without touching the system's. Nothing regenerates it for you, which is
exactly the property you want there and exactly the trap on a packaged
install.

The full reference for both is [config-gen.md](config-gen.md) — how the JSON
is produced, and every SKYENV variable. Per-flag help is
generated from the live command tree at
[cli/config](../skywire/cli/config/README.md) and
[visor](../skywire/visor/README.md). The most important flags are noted below.

## Config gen

To generate a config in a checkout:

```
skywire cli config gen -irx
```

* **service protocol** — deployment services are reached over **dmsg only**. `-d --dmsghttp` is the default and a no-op kept for back-compat; the former `--http` and `--dual` modes are gone.
* `-i --ishv` create a local hypervisor configuration (optional)
* `-r --regen` regenerate a config which may already exist, retaining the keys
* `-x --retainhv` retain any remote hypervisors set in the config (optional)

More options are displayed with `skywire cli config gen --all`, and the SKYENV
template behind a packaged install with `skywire cli config gen -q` — see
[config-gen.md](config-gen.md).

NOTE: If you have installed skywire as a package or via the windows .msi
or mac installer, prefer `skywire autoconfig` as above. If you do run
`skywire cli config gen` there, include the `-p` flag and run it as
root — and expect the next package update to replace the result.

## Refreshing a config from its SKYENV file

`SKYENV=<file> skywire autoconfig --no-restart` is the way to re-derive a
JSON config from a conf file without touching systemd. Both autoconfig and
`cli config gen` read `OUTPUT` from the conf file and write there — an `-o`
on the command line still wins, and a relative `OUTPUT` resolves against the
current working directory, exactly as a relative `-o` does — so a
checkout that keeps its own `skywire.conf` and `skywire-config.json` side by
side does not need the system paths at all. `--no-restart` leaves the service
alone, which is what you want whenever something other than systemd owns the
visor process — a dev loop, a container entrypoint, or an update applied over
the visor's own dmsgpty session. The regen retains the keys, the app list, the
resolver settings and the maps the visor persists itself
(`routing.router_settings`, `launcher.app_settings`), so it is safe to run on
every start. `scripts/dev-visor-loop.sh` does exactly that before each visor
start, which makes `./skywire.conf` the source of truth for the dev visor:
edit it, let the loop restart, and the change is in the JSON.

## Where the rest went

This page is about producing a config. The things you configure with one have
their own pages:

- [hypervisor.md](hypervisor.md) — the hypervisor web UI and its password,
  pairing a desk tab, the terminal UI, and adding a remote hypervisor
- [config-gen.md](config-gen.md) — every SKYENV variable
- [config-runtime.md](config-runtime.md) — changing a running visor without
  editing the config
- [dmsg-tools.md](dmsg-tools.md#run-a-dmsg-server-inside-the-visor) — folding
  a public dmsg server into the visor process
- [network-visualizer.md](network-visualizer.md) — the transport-graph UI
  (`cli tp viz`), which is not the hypervisor interface
