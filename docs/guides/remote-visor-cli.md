# Controlling a Remote Visor from the CLI

Every `skywire cli` command normally talks to the visor on the same
machine over local RPC (`localhost:3435`). The same commands can drive
a visor on **another** machine over the skywire network itself — full
typed API: start and stop apps, change routing-session settings
(min-hops, mux), manage transports and routes, and read the runtime
log ring.

The motivating workflow: diagnosing a device you cannot shell into.
Instead of reproducing a VPN/proxy failure by tapping through a
phone's GUI, attach that visor to a machine you control and run the
client from your desk with the logs in front of you — the difference
between "it doesn't connect" and an actual trace.

Two independent mechanisms exist, and they differ in direction:

| | Direction | What you get | Target needs |
|---|---|---|---|
| **`--via` CLI bridge** | controller dials target | the full `skywire cli` surface against the target | controller's PK in the target's `hypervisors` or `pty.whitelist` |
| **Hypervisor attach** | target dials controller | web UI, `hv ls`, `hv tui` (apps, routing knobs, transports, logs) | controller's PK in the target's `hypervisors` |

A PK in `hypervisors` enables **both**: the target trusts it and dials out to it.

## Who may control a visor

A visor accepts control from its **own PK**, from every PK in the
config's **`hypervisors`** list, and from every PK in
**`pty.whitelist`**. A PK on that list has *full* control, including a
remote shell. Only list keys you own.

A key with limits in `pty.key_access` gets the shell within those limits and
cannot control the visor.

Two things to know before you troubleshoot:

- **The visor listens for commands over dmsg only if it trusted a key when it
  started.** Without any hypervisor or whitelisted key it logs `No
  hypervisor PKs or dmsgpty whitelist; dmsg visor-RPC server disabled`.
  Restart it after adding the first key. Later keys work at once.
- **A key added with `skywire cli visor hv add <pk>` stays.** It goes into the
  config, and into `HYPERVISORPKS` in `/etc/skywire.conf` on a package
  install, so an update keeps it. `hv rm` ends the access of that key and its
  open sessions, unless the key is also in `pty.whitelist`.

Trust is transitive upward: when a visor connects to its hypervisor,
the hypervisor pushes its *own* hypervisors into the visor's live
whitelist — so a hypervisor-of-hypervisors reaches every visor down
the chain without being listed on each one.

## Set up

**On the controller**, a normal visor, get its PK:

```
skywire cli visor pk
```

It needs to run a hypervisor only for the web UI, `hv ls` and `hv tui`.
[hypervisor.md](hypervisor.md) shows how to turn that on. The `--via` commands
work from any visor whose key the target lists.

**On the target**, add the controller's PK:

```
skywire cli visor hv add <controller-pk>
```

The target connects to it at once and keeps it across restarts. If this is the
first key the target trusts, restart the target, so that it starts to listen.

To set it up before the visor runs, put the key in skywire.conf and run
`skywire autoconfig`:

```
HYPERVISORPKS=('<controller-pk>')
```

`cli_addr` is not involved. It is the address of the *local* RPC only.

## Driving the target

Add `--via dmsg://<target-pk>` to any command. The local visor opens
a dmsg stream to the target's visor-RPC port and bridges bytes; the
CLI speaks its normal protocol over it, using the **local visor's
identity** — which is exactly the PK the target was told to trust. No
separate CLI keypair.

```
skywire cli --via dmsg://<pk> visor info
skywire cli --via dmsg://<pk> tp                # transports
skywire cli --via dmsg://<pk> route groups      # active route groups
skywire cli --via dmsg://<pk> visor app ls
skywire cli --via dmsg://<pk> visor app log skysocks-client beginning
```

`--via skynet://<pk>` does the same over a skywire transport
(stcpr/sudph, auto-created) instead of the dmsg relay — lower latency
when a direct path exists; prefer `dmsg://` for NAT-bound targets.
`--rpc dmsg://<pk>` / `--rpc skynet://<pk>` are accepted as aliases.

`--via auto://<pk>` tries `skynet://` first. If the target does not
answer over skynet within 5 seconds, the command goes over `dmsg://`.
`dmsg://` and `skynet://` keep their meaning and never switch.

`--via hv://<pk>` goes through your own hypervisor to a visor that is
attached to it.

### The diagnosis session

The shape that replaces poking at a device's GUI — one terminal
following the target's runtime log ring, one driving the client:

```
# terminal 1: the target's own account of what happens
skywire cli --via dmsg://<pk> visor log --follow --min-level debug

# terminal 2: run the client on the target
skywire cli --via dmsg://<pk> proxy start <server-pk> --min-hops 3
```

`visor log` reads the target's in-memory ring — route-setup,
transport, and router events arrive tagged with the app session, so a
route-finder refusal or a dead intermediate shows up as itself rather
than as a hung connect. `--module <regex>` and `--min-level` narrow
it. The flags of `proxy start` (`--min-hops`, `--tunnels`,
`--existing-tp`…) apply to the *target's* routing session, so a
"fails at min_hops 3, works at 1" report reproduces exactly.

One caveat: `proxy start --verbose` opens its scoped log stream over
local gRPC and does **not** follow `--via` — with a remote target it
would stream the *local* visor's logs. Use the `visor log --follow`
terminal instead.

### Hypervisor views

When the controller runs a hypervisor, every visor listing it
connects inbound and can be driven through:

```
skywire cli visor hv ls     # all connected visors, one row each
skywire cli visor hv tui    # interactive: apps, min_hops/mux, transports, routes
```

plus the web UI on `localhost:8000`. These ride the connection the
*target* dialed, so they work even for targets whose inbound RPC
surfaces are off.

## Testing the mobile app's visor from a desktop

The Android app generates and owns its visor's config, and out of the
box the phone trusts nobody and runs no RPC surface — nothing on the
phone listens unless its owner asked. The ask is **Settings → Remote
management → Grant access…**: paste the controlling visor's PK
(`skywire cli visor pk` on that machine), then disconnect/reconnect
the core. The grant is one key, shown on the card, revocable in one
tap; granting and revoking both apply on the next core start.

That single grant works in both directions. The phone dials the
desktop hypervisor, so it appears in `hv ls` / `hv tui` / the web UI.
It also accepts commands from the desktop over dmsg:

```
skywire cli --via dmsg://<phone-pk> visor info
skywire cli --via dmsg://<phone-pk> visor log --follow --min-level debug
skywire cli --via dmsg://<phone-pk> proxy start <server-pk> --min-hops 3
```

— the two-terminal diagnosis session above, against the phone in your
pocket. The phone's PK is on the app's identity screen and in the
diagnostics export.

The phone grants less than a desktop visor. The key can read state and logs,
start and stop apps, and change routing. It cannot change the phone's config,
passwords or reward address. The grant gives no remote shell and no file
access. The app has a separate **Pty access** screen for that. The app writes
`hypervisors` again on every start with exactly the granted key, so a key added
in any other way does not stay.

Expect a phone visor to be reachable only while the app's core is
running (foreground service); Android may still throttle the radio in
deep Doze, which shows up as dmsg session drops, not as auth errors.

## Troubleshooting

- **Dial fails or times out on `--via dmsg://<pk>`.** The PK is wrong, the
  target is offline in dmsg, or its listener is off because it trusted no key
  when it started. Look for `Dmsg visor-RPC server listening` in the log of
  the target's last start.
- **Connection accepted, then dropped at once.** The connecting visor's PK is
  not on the target's whitelist, or it has limits in `pty.key_access`. Check
  that you dial from the visor whose key you listed. On the target,
  `skywire cli visor hv pair` lists the keys that tried over a direct
  transport and can approve them.
- **`bridge needs the local visor RPC at localhost:3435`.** `--via` goes
  through the *local* visor. Start one.
- **A visor is missing from `hv ls`.** The target does not have the
  controller's PK in its `hypervisors`. Run `hv add` on the target.

Related: [hypervisor.md](hypervisor.md) (hypervisor setup,
`hv tui`), [config-runtime.md](config-runtime.md)
(runtime vs config-file changes),
[manual-routing.md](manual-routing.md) (what to do with the routes
you can now see).
