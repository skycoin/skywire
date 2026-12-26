# The hypervisor

A hypervisor is a visor that manages other visors: it serves the web UI, and
it holds the keys of the visors it is allowed to drive. Which visors those are
is decided by pairing, and the direction of that relationship is the thing
most often got backwards — see [Pairing a desk tab](#pairing-a-desk-tab).

To generate a config with the local hypervisor enabled, see
[configuration.md](configuration.md).

## Hypervisor web UI

In order to expose the hypervisor UI, generate a config file with the `-i` / `--ishv` flag:

```
skywire cli config gen -i
```

On a packaged install the UI is on by default. `skywire autoconfig --no-ishv`
turns it off and keeps it off: it writes `ISHYPERVISOR=false` to
`/etc/skywire.conf`. `skywire autoconfig --ishv` turns it on again.

After starting up the visor, the dashboard is on `http://127.0.0.1:8000` and
the desk (the wasm-visor hypervisor UI, with the dashboard as a tab inside it)
on `http://127.0.0.1:8010`. See [the two ports](#the-two-ports) below.

The **Rewards** page of a visor sets its reward address. To make a wallet
and get the account xpub to put there, see
[reward-xpub-gui.md](reward-xpub-gui.md).

### Serving the UI on the LAN

Both addresses default to 127.0.0.1, so only the machine itself can reach the
UI. A fresh hypervisor has no admin account, and whoever reaches `:8000` first
creates it and with it control of every managed visor, shells included. On a
VPS or a board with a public address that could be anyone.

An existing install moves to localhost on its next `skywire autoconfig` run,
which every automatic package update performs, unless `HVHTTPADDR` or
`HVDESKADDR` is set in `/etc/skywire.conf`. Autoconfig prints a note when the
UI serves this machine only.

Set the admin password first (see below), then serve the UI on every
interface:

```
skywire autoconfig --hvaddr :8000
```

That writes `HVHTTPADDR=':8000'` into `/etc/skywire.conf`, so later updates
keep it. You can also pin one LAN address, such as `192.168.0.2:8000`. Add
`--hvdeskaddr :8010` to serve the desk as well. Without a package install, pass
the same addresses to `skywire cli config gen --hvaddr :8000 --hvdeskaddr :8010`.
(`--hvaddr` is listed under `config gen --all`.)

Once the UI is on the LAN, another device can use the machine's mDNS name,
`http://<hostname>.local:8000/`. That name comes from the OS (Avahi on Linux,
Bonjour on macOS and Windows); the visor advertises nothing itself.

Without a login the UI answers only to IP addresses and to names that public DNS
does not serve, such as `localhost`, `<hostname>.local`, `.skynet` and `.dmsg`.
This keeps a website from pointing its own name at the hypervisor. To use your
own domain name, turn on the login and create an account, or list the name in
the visor config:

```json
"hypervisor": { "allowed_hosts": ["hv.example.org"] }
```

[Offline alerts](visor-alerts.md) can email you when a visor this hypervisor
manages goes offline.

### Reaching the UI over the mesh

To open the UI from another visor without a public port, serve it to that
visor's key only:

```
skywire cli serve add <port> --to 8000 --whitelist <pk>
```

The visor with the key `<pk>` then opens `http://<this-visor-pk>.skynet:<port>/`
through its [resolving proxy](resolving-proxy.md). Set the admin password first.
Pick another port than 80, which the visor uses for its own page. Taking a key
off the whitelist with `skywire cli serve whitelist`, or removing the port with
`skywire cli serve rm`, also closes the connections that key has open.

### The admin account

The UI password gate is on for a freshly generated hypervisor config. The
first visit creates the account, and the username is always `admin` — it is
fixed in the hypervisor, not a choice, and any other name is refused with
`name not allowed` without saying what would be accepted. The password needs
6–64 characters with at least one upper, one lower, one digit and one special.

To change a password you know, use `skywire cli visor hv passwd --old <old>
--new <new>` on the machine itself.

**If you have forgotten it**, the same command resets it — that is what
`--force` is for: it sets `--new` without asking for the old one (it is also
how you set the first password non-interactively).

```
skywire cli visor hv passwd --force --new <new-password>
```

It changes the web login and nothing else: every paired tab and every managed
visor is untouched. The account lives in the file named by `hypervisor.db_path`
in the visor config — `/opt/skywire/users.db` on a Linux package install,
`/Library/Application Support/Skywire/users.db` on macOS,
`C:/Program Files/Skywire/users.db` on Windows, and `~/.skywire/users.db` for a
userspace install. You should not need to touch it; deleting it also works, and
is the bigger hammer.

### Pairing a desk tab

A desk tab opened from that page runs its own visor and asks to drive the
host as a hypervisor. Approve it on the machine with
`skywire cli visor hv pair` (lists pending tabs by fingerprint, then
`hv pair <fingerprint>`), or mint a one-time code with
`skywire cli visor hv pair --code` and type it into the tab's Pair window.
Approval is written to the visor config and, on a package install, mirrored
into `HYPERVISORPKS` in `/etc/skywire.conf`, so it survives the next
`skywire autoconfig` run (every package update performs one).

Note which way that points: approval makes the TAB the hypervisor and the
machine the thing it drives. The tab does not appear in the machine's
`hv ls`; the machine appears in the tab's. Checking the wrong end and
concluding the pairing failed is an easy mistake — the tab is the manager.

### Resetting a tab's identity

A desk tab's visor has its own keypair, and it keeps it in the browser: in
the page's IndexedDB under `skywire-desk`, as part of the filesystem snapshot
the tab restores on load. It is NOT in `localStorage`, so clearing that alone
changes nothing.

Discarding it gives the tab a new public key, which the machine then sees as
a new pending peer to pair. The previous approval stays behind, against a key
nothing holds any more; `skywire cli visor hv rm <old-pk>` removes it.

The exec worker holds the database open while the visor runs, so a delete
attempted from the running page is refused as blocked. Navigate the tab away
first — the browser's own "clear site data" does this for you, or from the
page's console:

```js
location.href = 'about:blank';           // releases the worker's handle
indexedDB.deleteDatabase('skywire-desk'); // then this succeeds
location.href = '/';                      // back; a new key is generated
```

Run those one at a time, waiting for each. The delete reports success
whether or not there was anything to delete, so confirm by the key changing
rather than by the result: `skywire cli visor pk` in the tab's terminal
before and after.

### The two ports

The desk — the wasm-visor hypervisor UI — and the Angular dashboard are both
served, on two ports of the same hypervisor: the dashboard at the root of
`hypervisor.addr` (`:8000`) and the desk at the root of
`hypervisor.desk_addr` (`:8010`). Everything behind them is the same — one
API, one login, every page on both — and the desk's browser opens the
dashboard as its first tab. Set the desk address with `HVDESKADDR` in
`/etc/skywire.conf` or `config gen --hvdeskaddr`. A build with no skywire
command module has nothing to host a desk out of and serves only the
dashboard.

For what the desk's own windows do — and which of them a native hypervisor
changes — see [the desk tour](../wasm-visor-ui-tour.md).

## Hypervisor terminal UI

A terminal-based hypervisor that mirrors the web UI's read and write actions
without requiring a browser:

```
skywire cli visor hv tui
```

Lists all visors connected to the running hypervisor and (when one is selected)
shows transports, apps, route groups with full multi-hop paths, DMSG servers,
and a row of hotkey-driven actions: start/stop apps, set min_hops/mux_routes,
manage transports/routes, toggle resolving proxies, register skynet/forwarded
ports, run dmsg connect-all, view services-health, reload or shutdown.

When a hypervisor has another hypervisor in its `hypervisors` config, the
parent hypervisor transparently sees and manages the child's connected visors —
write actions are routed through the child automatically.

## Add remote hypervisor

A visor lets a hypervisor control it when it has that hypervisor's public key.
With a package, add it on the visor with autoconfig. The list replaces the one in
`/etc/skywire.conf`, so name every hypervisor:

```
sudo skywire autoconfig --hvpks <public-key>[,<public-key>...]
```

Or add one key on the running visor, without a restart:

```
skywire cli visor hv add <public-key>
```

This connects out at once and admits the key for RPC and pty at once. It is
written to skywire-config.json and, on a package install, mirrored into
`HYPERVISORPKS` in `/etc/skywire.conf`, so it survives the `skywire
autoconfig` run every package update performs. `hv rm <public-key>` undoes
all of it. A desk tab pairs the same way through `hv pair` (see above).

Without a package and with the visor stopped, change the JSON:

```
skywire cli config update hv --add-pks <public-key>
```

A paired hypervisor that is offline is not dialed aggressively: once its
dmsg entry is gone the visor doubles its wait up to one minute between
attempts, and connects within seconds when the peer comes back over a direct
transport (a re-opened tab).


A listed hypervisor PK is also what authorizes full remote CLI control of the
visor (`skywire cli --via dmsg://<pk> …`) — the trust model, the
remote-diagnosis workflow, and the mobile-visor specifics are in
[remote-visor-cli.md](remote-visor-cli.md).
