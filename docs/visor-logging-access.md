# Visor logs: how to read them and who may

This page lists the ways to read the logs of a Skywire visor, on your own host
or on another one, the filters each way offers, and the keys that may use it.

## Quick reference

| Goal | Command | Who may |
|---|---|---|
| Follow the local visor's log | `skywire cli visor log --follow` | users of this host |
| Follow a remote visor's log | `skywire cli visor log --via auto://<pk> --follow` | the remote's hypervisors and pty whitelist |
| Read a remote visor's log file | `skywire cli log file <pk>` | the same |
| Take a profile of a remote visor | `skywire cli log pprof <pk> heap` | the same |
| Read stats, uptime or the reward address | `skywire cli log stats\|uptime\|reward <pk>` | the same |
| Read the survey | `skywire cli log info <pk>` | the same, and the survey whitelist |
| Check that a visor is up | `curl -x socks5h://127.0.0.1:4445 http://<pk>.dmsg/health` | everyone |

There are two logs. The **runtime log** is a ring buffer in memory that every
visor keeps (300 entries). The **log file** is
`<local_path>/log/skywire.log`. It exists only when the visor runs with
`-s` / `--storelog`.

---

## 1. Local visor — `cli visor log`

Talks to the running visor on `localhost:3435` (change it with `SKYWIRE_RPC` or
`--rpc`). It reads the ring buffer, so it works without `--storelog`.

```
skywire cli visor log [--follow] [--min-level <lvl>] [--module <regex>] [--json] [--interval <dur>]
```

| Flag           | Purpose                                                                  |
| -------------- | ------------------------------------------------------------------------ |
| `--follow`     | Stream new entries as they arrive (polls `RuntimeLogsSince` every `--interval`, default 500ms). |
| `--min-level`  | Drop entries below this severity. `trace<debug<info<warn<error<fatal<panic`. |
| `--module`     | Regex on the `_module` field (matches whatever the logger tagged itself with). |
| `--json`       | Keep the raw structured JSON instead of pretty-printing.                 |
| `--interval`   | Poll cadence in follow mode.                                             |

If the buffer overflows between two polls a `[N entries dropped]` marker is
printed once. The buffer is bounded by `runtimeLogMaxEntries` (300 by default).

### Reaching a remote visor with the same command

Add `--via auto://<pk>`, or `dmsg://<pk>` or `skynet://<pk>` to pick the
network. The local visor passes the call on to the remote one. **The local
visor's key must be in the remote visor's `hypervisors` list or on its pty
whitelist.**

```
skywire cli visor log --via auto://<pk> --follow --min-level warn --module sudph
```

The remote visor does the filtering, so only matching lines cross the network.

`--via hv://<pk>` reaches a visor attached to the local visor's hypervisor
(or to one of its sub-hypervisors) over the connection the hypervisor already
holds to it. No whitelist entry is needed on the remote, and there is no new
dmsg dial. Both the hypervisor and the target need a build with hv:// support.

---

## 2. Remote persistent log — `cli log file <pk>`

Streams the log file over dmsg, or over skynet with `--via skynet://<pk>`. The
remote visor must run with `-s` / `--storelog`. Without a log file the endpoint
returns 404 with a hint.

```
skywire cli log file <pk> [--min-level <lvl>] [--module <regex>] [--grep <regex>] \
                          [--since-line <N>] [--limit <N>] [--follow]
```

| Flag             | Maps to            | Purpose                                                  |
| ---------------- | ------------------ | -------------------------------------------------------- |
| `--min-level`    | `?min-level=`      | Keep lines `>=` severity (logrus-formatted lines only).  |
| `--module`       | `?module=`         | Regex on the `[module]` tag.                             |
| `--grep`         | `?grep=`           | Regex on the full line text.                             |
| `--since-line`   | `?since-line=`     | Skip the first N lines (1-based) — useful for resuming after a disconnect. |
| `--limit`        | `?limit=`          | Stop after N matching lines.                             |
| `--follow / -f`  | `?follow=1`        | Keep streaming new appends after EOF (tail -f mode).     |

Filtering happens **server-side** on the remote visor — over a slow dmsg
or skynet hop you don't want to ship the whole multi-MB log just to grep
it locally. Without a filter the whole file is served.

### Strict-level mode

When `--min-level` is set, lines that don't match the standard logrus
format (`[ts] LEVEL [module]: msg…`) are dropped — so free-form lines
from libraries that emit unstructured text can't sneak past a strict
filter. When `--min-level` is unset, unparseable lines pass through.

---

## 3. Remote pprof — `cli log pprof <pk> <profile>`

```
skywire cli log pprof <pk> <profile> [--seconds N] [--debug N] [--gc]
```

Profiles: `cpu`, `heap`, `allocs`, `goroutine`, `goroutineleak`,
`threadcreate`, `block`, `mutex`, `trace`, `flightrecorder`, `cmdline` and
`symbol`. The binary profile goes to stdout, for `go tool pprof`:

```
skywire cli log pprof <pk> heap > heap.pprof
go tool pprof heap.pprof
```

For sampling profiles (`cpu`, `profile`, `trace`), `--seconds` controls
the sample duration (30 seconds by default). `--debug N` returns text instead of
a binary profile. `--gc` collects garbage before a heap profile.

`skywire cli log heapdump <pk>` writes a heap dump, and
`skywire cli log level <pk>` shows or sets the log level.

---

## 4. Other remote endpoints

| Endpoint                       | CLI                          | Purpose                                                                  |
| ------------------------------ | ---------------------------- | ------------------------------------------------------------------------ |
| `/health`                      | (any HTTP client)            | Public liveness + transport counts. **No auth gate.**                    |
| `/services`                    | (any HTTP client)            | Public list of forwarded ports. **No auth gate.**                        |
| `/feeds`                       | (any HTTP client)            | Public list of CXO feeds the visor publishes. **No auth gate.**          |
| `/transports`                  | (HTTP over a skywire transport) | The visor's signed transport list. No list of keys, but it is refused over plain dmsg. |
| `/node-info`                   | `cli log info <pk>`          | Survey (host info, geolocation, etc.).                                   |
| `/node-info/checksum`          | (HTTP)                       | SHA256 of the survey — collectors use this to skip unchanged surveys.    |
| `/stats[/path]`                | `cli log stats <pk> [path]`  | Per-visor telemetry rollup (bbolt-backed).                               |
| `/uptime[/path]`               | `cli log uptime <pk> [path]` | Three-tier uptime bitmaps + session history.                             |
| `/reward.txt`                  | `cli log reward <pk>`        | Reward address (file only present if configured).                        |
| `/skywire.log`, `/visor.log`   | `cli log file <pk>`          | The log file (requires `-s`/`--storelog`). Two names for the same file, see §2. |
| `/pty`, `/pty/*`              | (browser)                    | Web terminal, gated by the pty whitelist (see §6).                       |
| `/`                            | (browser)                    | Landing page; hides authed links from non-whitelisted PKs.               |

All `/stats/*` and `/uptime/*` handlers degrade gracefully to **503** when
the visor hasn't wired its `statsReader`/`uptimeRecorder` (e.g., the bbolt
store didn't open).

---

## 5. Who may read what

| Surface | Keys that may use it |
|---|---|
| `/health`, `/services`, `/feeds`, landing page | everyone |
| `/transports` | everyone who connects over a skywire transport |
| `/node-info`, `/node-info/checksum` | the survey whitelist and the operator keys |
| `/skywire.log`, `/debug/*`, `/stats/*`, `/uptime/*`, `/reward.txt` | the operator keys |
| `/pty` | the operator keys |
| `--via` commands | the operator keys |

The **operator keys** are the visor's own key, the keys in `hypervisors` and the
keys in `pty.whitelist`. The **survey whitelist** is the union of
`survey_whitelist`, which the deployment supplies, and `user_survey_whitelist`,
which you set. Being on the survey whitelist gives access to the survey and to
nothing else.

### Give somebody access

```bash
skywire cli pty whitelist add <pk>
```

This also gives the key a shell on the visor, so add only keys that you trust
with the host. The same command with `rm` takes the access away.

To let a key read the survey only, set the list of extra survey keys. The
command replaces the whole list:

```bash
skywire cli config set 'user_survey_whitelist=["<pk>"]'
```

### The local HTTP address

With `log_server.local_addr` set, the same pages are served on that address of
the host without a whitelist, because there is no key to check. Keep it on
loopback. `log_server.local_disabled` turns it off.

---

## 6. The web terminal at `/pty`

`/pty` is on the same web server and opens a shell, for the operator keys only.
See [the pty documentation](pty/skywire-pty.md).

---

## 7. Common recipes

```bash
# Tail the local visor for everything sudph-related, just warnings+.
skywire cli visor log --follow --min-level warn --module 'sudph'

# Same, on a remote visor.
skywire cli visor log --via auto://<pk> --follow --min-level warn --module sudph

# The first 200 lines of a peer's log file that contain "BindSUDPH".
skywire cli log file <pk> --grep 'BindSUDPH' --limit 200

# Watch for new error entries on a peer.
skywire cli log file <pk> --follow --min-level error

# Heap profile of a remote visor.
skywire cli log pprof <pk> heap > peer-heap.pprof
go tool pprof peer-heap.pprof
```

---

## 8. Diagnosing access failures

| Symptom                                                 | Likely cause                                                                   |
| ------------------------------------------------------- | ------------------------------------------------------------------------------ |
| `cli visor log` fails: `RPC connection failed`          | Visor not running, or `--rpc`/`SKYWIRE_RPC` points at the wrong address.       |
| `cli visor log --via` fails: `bridge: write header`     | Local visor not running. The bridge needs a *local* visor to proxy through.    |
| `cli log file <pk>` returns `visor.log not found`       | The remote runs without `-s`/`--storelog`. The runtime ring buffer is still readable via the `--via` RPC path. |
| `cli log file <pk>` is refused                           | Your visor's key is not one of the remote's operator keys (§5).                    |
| `cli visor log --via` is refused                        | The same. The survey whitelist does not open this path.                        |
| `cli log pprof <pk> trace` truncates                    | Visor caps trace duration at 30s. Use a shorter `--seconds`.   |
