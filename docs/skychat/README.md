# Skywire Skychat

**Skychat** is skywire's messaging app: direct messages, group chat, and a
pairing handshake between two keys — addressed by **public key**, carried
over skynet, dmsg, a direct noise-XK TCP transport, or CXO feeds. Like the
[pty](../pty/README.md), it's one subsystem reached through two command
structures:

- **`skywire app skychat`** — the **server app**. One binary; its *mode* is
  chosen by **flags** (not subcommands): which transports it listens on,
  whether it runs under a visor or `--standalone`, and whether CXO feeds
  are enabled.
- **`skywire cli skychat …`** — the **client**: `send`, `listen`, `group`,
  `pair`, `history`, `events`, `chat` (TUI), `alias`, `status`.

A lighter, separate tool — **`skywire cli dmsg chat`** — is a standalone
interactive chat over dmsg with no visor and no app; handy for a quick
one-off conversation, distinct from the `app skychat` server.

## The modes

Modes are flag-selected on `app skychat`; several combine.

| Mode | Identity | Transport(s) | Run it with | Use when |
|------|----------|--------------|-------------|----------|
| **visor-hosted** (default) | the **visor's** key | dmsg + skynet (`--dmsg`/`--skynet`, both on) | launched by the visor; driven by `cli skychat` | the node runs a visor — the default, fleet case |
| **standalone** | `-c`/`--sk`/env (no visor key handover) | **TCP-direct only** | `app skychat --standalone …` | you want a chat process **independent of the visor lifecycle** — survives restarts; reachable via TCP-direct |
| **TCP-direct** (transport) | `-c`/`--sk`/env | direct noise-XK TCP | `--tcp-listen :8800` / `--tcp-peer tcp://pk@host:port`; client `send --via tcp://…` | NAT-pierce, deterministic latency, survives dmsg outages — works **embedded or standalone** |
| **CXO-backed** | `-c`/`--sk`/env | native TCP CXO feeds (no dmsg) | `--cxo` (DM) / `--cxo-group …` (groups), `--cxo-listen :8802`, `--cxo-peer …` | DM and group chat that does not depend on the visor. Works in `--standalone`. (The groups of `cli skychat group` live in the visor.) |

Detailed docs:

- **[skychat-visor.md](skychat-visor.md)** — the visor-hosted app and the
  `cli skychat` client. **Start here.**
- **[standalone-skychat.md](standalone-skychat.md)** — `--standalone`,
  TCP-direct, and CXO (DM + groups).

## The trust model

Identity is a **secret key**; the derived **PK** is the address peers pin.
Provide it with `-c <skywire-config.json>` (reuses the visor's SK → same
PK as the visor), `--sk <hex>`, or `DMSGCURL_SK`. In standalone with no
identity, a **random ephemeral SK** is generated each start — fine for
testing, useless for durable whitelists.

- **TCP-direct**: a noise-XK handshake pins the server PK; `--tcp-whitelist`
  is the `authorized_keys` (empty = open to any authenticated key).
- **CXO**: feeds are addressed by feed PK; group rosters are owner-signed;
  `--cxo-peer` lists who you subscribe to.
- **HTTP control surface**: localhost by default; `--password-file` (bcrypt)
  gates it if exposed; the hypervisor reverse-proxies it with
  `--internal-token`.

## Features built on skychat

- **`group` — federated group chat** over CXO feeds: `create`, `invite`
  /`join`, `send`/`listen`, `history`, `promote`/`demote`/`leave`,
  `list`/`info`. Four kinds: `public`, `private` (approved joins, encrypted), `channel`
  (admins post) and `private-channel` (both); see
  [skychat-visor.md](skychat-visor.md#group-kinds).
  Admins moderate with `ban`/`mute`/`read-only` and can delete any message
  for everyone with `remove <group> <pk> <ts>`. They pin messages with
  `pin`/`unpin`, and set what members may post with `permissions` and
  `slowmode`; see
  [skychat-visor.md](skychat-visor.md#moderation).
- **`pair` — per-partner pairing**: `--pair-enable`, which a generated config
  sets, gives each partner a private CXO feed with short-lived keys. `pair add`
  (request), `accept`/`decline`, `send`, `poll`, `list`, `remove`. Replies
  arrive on `cli skychat listen` and `cli skychat events --channel pair`. See
  [skychat_pairing.md](../skychat_pairing.md).
- **`events` — agent-friendly stream**: structured **NDJSON** chat events —
  the scripting/automation surface (skychat's analog of `pty exec`).
- **`history` — persisted store**: optional BoltDB (`--persist…`) with
  per-peer caps, TTL, rate-limit, and SSE seed.
- **`alias`** — local PK→name aliases. **`chat`** — a bubbletea split-pane
  TUI.

## File size limits

Files move peer to peer, so without a limit a peer could fill a node's disk
or tie up its bandwidth. Two app flags bound what a node takes in.

| Flag | Default | Meaning |
|------|---------|---------|
| `--max-file-size` | `100` (MB) | Largest file accepted from a peer. A larger offer is refused before any of it is read. The same limit stops this node sending a larger file. |
| `--max-files-total` | `2048` (MB) | Total size of `<work-dir>/skychat-downloads`. A new file that would go past it is refused. |

`0` turns either limit off. Nothing already in the downloads dir is deleted
to make room; free space by removing files there yourself.

100 MB covers photos, recorded voice and video messages, documents and most
short videos. 2 GB keeps a full downloads dir well inside the 8 to 32 GB SD
card of a single board computer.

The limits apply to every way a file arrives: a 1:1 file, a file held from
a first contact, a parked offer asked for later, a group file pull, and a
backfill request. A sender that understates the size is cut off at the
size it declared, and a transfer that breaks off removes its partial file.

A refused file shows in the chat as "refused: larger than 100 MB" or
"refused: storage for received files is full". The sender sees "too large
for the recipient (limit 100 MB)", and `send-file` fails with HTTP 413
(507 when the recipient is full).

`app args` replaces the app's whole argument list, so first list what it
has with `skywire cli visor app flags skychat` and keep the flags you set:

```
skywire cli visor app args skychat "--pair-enable --persist --max-file-size 500 --max-files-total 8192"
```

The same flags appear in the app settings form of both hypervisor UIs. See
the values a running app uses with `skywire cli skychat status`.

## Ports (defaults / conventions)

| Port | What |
|------|------|
| `:8001` | visor-hosted HTTP control surface (`--addr`) |
| `:8002` | standalone HTTP control surface (convention) |
| `:8800` / `:8801` | TCP-direct (`--tcp-listen`; guides commonly forward `:8801`) |
| `:8802` | CXO feed listener (`--cxo-listen`) |

> **SSE-hub gotcha.** Each HTTP control surface has its **own SSE hub**. A
> message that lands on the visor-managed `:8001` hub does **not** appear on
> a standalone `:8002` hub, and vice versa. If you run both, `listen` on
> **both** or you'll miss messages. DMs sent through a visor route land on
> `:8001`, not the standalone surface.

## Full command map

### `skywire cli skychat …` — the client
| Command | Role |
|---------|------|
| `cli skychat send -t <pk> -m <msg> [-n skynet\|dmsg] [--via tcp://…] [-w 5s]` | send a DM (ack with `--wait`; `--via` bypasses the local app over TCP) |
| `cli skychat listen [--from <pk>] [-n net]` | stream incoming messages (SSE) |
| `cli skychat chat [-t <pk>] [-n net]` | interactive TUI |
| `cli skychat events` | structured NDJSON event stream |
| `cli skychat history` | print persisted history |
| `cli skychat status` | app counters / health |
| `cli skychat alias add\|ls\|rm` | local PK aliases |
| `cli skychat group create\|invite\|join\|send\|listen\|history\|list\|info\|add\|promote\|demote\|leave\|delete` | group chat |
| `cli skychat pair add\|accept\|decline\|send\|poll\|list\|remove` | pairing |
| `cli skychat send-file [--to <pk> \| --group] <path>` | send a file to a peer or to the active `--cxo-group` |
| `cli skychat profile`, `voice`, `pin`, `unpin` | profile, 1:1 calls, pins in the chat list |
| `cli skychat bridge telegram --chat <id> --group <id> [--systemd]` | relay a group to a Telegram chat, token from `TG_BRIDGE_TOKEN` |

### `skywire app skychat` — the server
One command, mode chosen by flags: `--standalone`, `--dmsg`/`--skynet`,
`--tcp-listen`/`--tcp-peer`/`--tcp-whitelist`, `--cxo`/`--cxo-group`/
`--cxo-listen`/`--cxo-peer`, `--pair-enable`, `--persist…`, `--addr`,
`-c`/`--sk`, `--password-file`. See [standalone-skychat.md](standalone-skychat.md)
and `skywire app skychat --help`.

### `skywire cli dmsg chat`
Standalone interactive chat over dmsg, no visor — a separate lightweight tool.

## See also

- [skychat-visor.md](skychat-visor.md) — visor-hosted app + `cli skychat`
- [standalone-skychat.md](standalone-skychat.md) — standalone / TCP-direct / CXO
- [../pty/README.md](../pty/README.md) — the parallel pty subsystem
