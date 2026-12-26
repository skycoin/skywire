# Skywire Chat (skychat)

`skychat` is an app that runs alongside the skywire visor and
provides messaging between visors over dmsg and/or skywire routes.
It exposes a local HTTP server (default `127.0.0.1:8001`) for the
browser UI plus the `skywire cli skychat` family of subcommands for
headless / scripted use.

This README focuses on what the app does and how to drive it from the
CLI. For the per-pair encrypted CXO layer, see
[docs/skychat_pairing.md](../../../docs/skychat_pairing.md).

## Quick start

`skychat` is auto-launched by the visor when present in the apps
list. A typical entry in `skywire-config.json`:

```jsonc
{
  "name": "skychat",
  "auto_start": true,
  "port": 1
}
```

The HTTP UI lands on `http://127.0.0.1:8001` once the visor starts.

## Sending a message (CLI)

```bash
skywire cli skychat send -t <peer-pk> -m "hello"
```

The command waits up to 5
seconds for the peer's chat-app to acknowledge receipt. Output:

- Acked: `Acked by <pk> in <N>ms (id=<uuid>)`, exit 0.
- Timeout: `send to <pk> via <net> not acked: <reason>`, exit 1.

`--wait 0` does not wait. The command then succeeds as soon as the local
visor has written the message.

Other flags:

- `--net skynet|dmsg` — choose network. Default `skynet`.
- `--via tcp://<pk>@host:port` — send straight to an address.
- `--retries N` — HTTP/transport retry count. Default 1.
- `--wait DURATION` — peer-ack wait (server-clamped [100ms, 60s]).

## Listening for inbound messages

```bash
skywire cli skychat listen
```

Prints every message as it arrives. Your own messages, sent from another
window, show with a `>` before the key. Output shape:

```
[<sender-pk>/<net>] <body>
```

Flags:

- `--from <PK>` — filter by sender.
- `--net skynet|dmsg` — filter by transport.
- `--raw` — emit unescaped multi-line bodies (humans only).
- `--json` — full JSON event per line (machine-readable).

The listener uses SSE under the hood (`GET /sse` on the chat-app's
HTTP server). It auto-reconnects on visor restart and replays
recent messages from a 256-message ring buffer so brief disconnects
don't lose data.

## Group chat

```bash
# Create a group, a private group, or a broadcast channel
skywire cli skychat group create --name my-room
skywire cli skychat group create --name ops --kind private
skywire cli skychat group create --name news --kind channel

# Hand it out — as a link, or as a short address
skywire cli skychat group invite  <group-id>   # skychat:invite:<base64url>
skywire cli skychat group address <group-id>   # skychat://<host-pk>/<group-id>

# Member: join by either form
skywire cli skychat group join <invite-link>
skywire cli skychat group join skychat://<host-pk>/<group-id>

# "what is this thing someone sent me?"
skywire cli skychat group resolve <address-or-link>

# Send / read
skywire cli skychat group send <group-id> "hi everyone"
skywire cli skychat group listen
skywire cli skychat group info <group-id>
skywire cli skychat group list
```

### Group kinds

| kind | admission | bodies | who posts |
|---|---|---|---|
| `public` | open — anyone who asks | plaintext on the feed | every member |
| `private` | an admin approves each request | encrypted | every member |
| `channel` | open — anyone who asks | plaintext on the feed | admins only |
| `private-channel` | an admin approves each request | encrypted | admins only |

Public and channel bodies are plaintext for the same reason: admission is
open, so the key would go to any stranger who asked and would protect
nothing. Transport is Noise-encrypted regardless. Visors on builds older than
`private-channel` cannot join one. A channel differs from
the reversible `read_only` flag in being permanent — it is what the group
*is*, not what an admin has currently switched on — which is why the
reader-side gate drops a non-admin's leaves whatever their age.

**A channel's kind is immutable.** The store refuses any write that would
change a persisted group's `Kind`, including one that merely omits it —
`EnsureKind` would re-derive an empty kind from `Mode`, and a channel shares
`ModePublic` with a public group, so a forgetful write would silently hand
the floor to every subscriber. There is no migration: the honest way to turn
a channel into a group is to create a group.

### What makes a channel scale

Three things differ from a group, and all three follow from "the audience
is unbounded and one-way":

**Subscriptions are O(admins), not O(members).** Under the group rule an
admin follows every member — an input pipe worth having when everyone can
post. In a channel a subscriber's feed can never carry a message, so both
roles follow only the admins. Without this, an admin of a 10,000-subscriber
channel would open 10,000 CXO subscriptions to feeds guaranteed to stay
empty.

**History and files come from admins.** `PeerBackfillEnabled` is always
false for a channel, whatever the stored flag says: a subscriber has nothing
of its own to serve, so mirroring the room onto every follower would give a
large channel one copy of itself per member. `SetPeerBackfill` is refused on
a channel rather than accepted-and-ignored.

**Backlog arrives in chunks, and files only on request.** A joiner takes the
newest page immediately and walks backwards as it reads
(`history.Store.ListGroupBefore`, `GET /group/<id>/history?before=<ts_nano>`)
instead of pulling an entire archive before showing anything. Attachments
are published as feed references and nothing more — `acceptInbound` refuses
an unrequested file in a channel even from an admin, so one admin attaching
a 2 GB file cannot land it on every subscriber's disk at once. Opening the
card requests that one file from a host that has it.

### Addresses vs invite links

Two ways to name a conversation, and they trade against each other rather
than one superseding the other:

```
skychat://<pk>                 a person — opens a DM
skychat://<pk>/<group-id>      a group or channel
skychat:invite:<base64url>     a group invite
```

An **address** is short enough to print, read aloud, or encode in a
low-density QR code, and stays valid as the group changes. It is not
self-contained: a group's feed port is allocated at random per group, so
whoever holds an address asks the host what the group is before joining
(one round trip on `skyenv.SkychatGroupProbePort`, describe-only — it
decides nothing and mutates nothing). That means the host has to be
reachable.

An **invite link** carries the port, mode, admin list and proof-of-work
price inline, so it works while the host is offline — at a few hundred
characters, which is why it is not the thing you scan.

Both go through the same admission gate. An address is a shorter way to
name a group, not a way around its door.

Whether a bare public key belongs to a person or to the host of a channel
is not decidable by inspection — they are the same 66 characters. Only a
group ID in the address distinguishes them, which is why `resolve` exists
and why the UI asks before it offers an action.

### Discovery catalog

A channel is the one thing here that is useless without discovery: a group
gets its members from people who already know each other, but a channel
wants an audience it has not met. So a visor can publish a catalog of its
own groups and channels, and anyone holding its public key can ask:

```bash
skywire cli skychat group publish <group-id> on   # opt in (admin-only)
skywire cli skychat group catalog <host-pk>       # ask a visor
skywire cli skychat group catalog                 # see your own listing
```

**Opt-in, off by default, and that direction is load-bearing.** The catalog
is the only mechanism in skychat that turns one public key into a *list*, so
an entry has to be asked for — nothing a visor hosts becomes enumerable
because somebody didn't read a checkbox, and existing records stay unlisted
across the upgrade.

`Listed` is **local and not gossiped**: it says what *this* visor answers
questions about, which is a hosting decision rather than a property of the
group. Two admins of the same channel can legitimately differ on whether
they advertise it, and neither can un-list the other's copy — which is
honest, because they never could.

It shares the well-known probe port but is a *separate frame*, not the same
request with an empty field, because the two disclose different things: a
probe confirms one 122-bit group ID the asker already held, while a catalog
turns a key into a list. Entries carry no member count — a listing is an
invitation to join, not a report on who already did.

There is no network-wide index, no aggregator and no registration. A catalog
is served by the host itself and answers only for the host's own groups, so
discovering anything still starts from a public key a human gave you. That
keeps the trust model identical to the rest of skychat while removing the
part that was actually painful: needing a fresh invite link per person for
something meant to be public.

On the web page this is **Browse rooms**. Nothing is joined by looking at the
list.

Groups are built on top of CXO TreeStore feeds. Each member publishes its own
messages on its own feed and the others subscribe to it. The code is in
`pkg/skychat/group/`.

Asking to join costs something. Public keys are free to mint, so every
per-PK gate a group has — the ban list, the approval queue, the
allowlist — can be outrun by whoever generates identities faster than an
admin declines them. Three things bound that: a join request must carry a
proof of work bound to the group and to the requester's own key (default
~18 bits, tens of milliseconds once, minutes by the thousand); requests
that would consume something are rate-limited per group; and the approval
queue is capped, so a flood cannot bury the real requests. A throttled or
unpaid request is never stored, so refusing one costs the admin a single
hash. Set the price with `skywire cli skychat group join-pow <group-id>
<bits>` (0 disables it, 26 is the cap) or from the group's admin panel;
`group info` shows it as `join_cost_bits`. Raise it while a group is
being flooded — links already handed out keep working, their holders are
simply told the new price and pay it. This is not Sybil resistance: a
determined attacker still gets in, it just stops being free.

Any online member can catch a new member up. Members mirror the leaves
they receive onto their own feed — verbatim, still signed by the original
author, so a mirroring peer is never trusted, only convenient — and each
non-admin follows a couple of other members as well as the admins. That
is what keeps a group readable when its admins happen to be offline;
before it, two members could both be online and still not see each other.
The creator chooses at create time (`group create --no-peer-backfill` to
opt out) and any admin can change it later with
`skywire cli skychat group peer-backfill <group-id> on|off`; `group info`
shows the current setting as `history_served_by`. Turning it off restores
the admins-only topology, and the group then goes dark whenever no admin
is up. The cost of leaving it on is storage — every member keeps a copy
of the room rather than just the admins — and it does not widen who may
read: only members hold an allowlist seat, and private groups stay
encrypted.

Group keys are encrypted at rest. Each group's AES key in `groups.db` is
sealed with a key derived
from the visor's own secret key (HKDF-SHA256 → ChaCha20-Poly1305), so a
copy of the database on its own is inert. Records written by an older
build are re-sealed the first time the visor opens the file, which it
logs. This is not disk encryption: an attacker who takes the visor
config as well can derive the sealing key. What it buys is that the file
that actually travels — backups, bug reports, container volumes — stops
being enough. Note the flip side: a `groups.db` is tied to the visor
that wrote it and cannot be moved to another identity.

Private groups re-key when a member is evicted. Kicking or banning
someone generates a new AES key and publishes it on the group feed as
one copy per remaining member, each sealed to that member's own public
key (secp256k1 ECDH), so the key the evicted member still holds opens
nothing published afterwards — a ban takes away reading, not just
connecting. Older messages stay readable: every visor keeps the keys it
has already held. `skywire cli skychat group rotate-key <group-id>`
re-keys on demand (a device or key you think was exposed), and
`group info` shows the current `key_epoch` so you can confirm every
member converged.

An invite link names the group's other admins alongside the founder,
and a joiner asks all of them, so admission survives the founder
being offline or its key being lost — promote a second admin
(`skywire cli skychat group promote`) and every link minted
afterwards has a fallback door. The founder is still the group's
immutable recovery anchor and is still asked first; it just isn't the
only one who can let people in.

The browser UI mirrors this, backed by an HTTP proxy to the visor's
group RPC — `GET/POST /group`, `POST /group/join` (which takes either
`{invite}` or `{address}`), `GET /group/resolve?address=…`, and
`/group/<id>/{invite,send,leave,history}`. It needs the visor RPC
connection (`--pair-enable`); without it there are no groups and the
page only does direct messages. Group text is decrypted by the visor
for private groups, so the browser never handles keys.

## Web page

The page at `http://127.0.0.1:8001` is the same chat page the hypervisor
shows in its Chat tab (`pkg/visor/ui2`, `pkg/skychat/chatpage`). On a narrow
screen it shows either the chat list or the open chat, not both.

What is on it:

- **Chat list** with folders (All, Unread and the kinds of chat), search
  over chats and messages (Ctrl+K), pinned chats, and **Saved Messages**,
  which are notes to yourself kept on this visor.
- **New chat**, **Join a group** (a `skychat://` address, an invite link or a
  scanned QR code), **Browse rooms** (the catalog of another visor) and
  **New contact**.
- **Messages**: reply, forward, copy, pin for the whole group, select several,
  delete for me, delete for everyone.
- **Voice calls**, a call list, and recorded voice and video messages.
- **Chat settings**: your name and picture, your chat address, browser
  notifications, "Ask before strangers can message me", blocked peers, the
  ringback tone, and export and import of the chat.

The camera, the microphone and browser notifications only work on a secure
page. Over plain http that means `127.0.0.1` or `localhost`.

### Your profile

Your name and picture are answered to anyone who asks your visor for them, on
the same port as group probes and the discovery catalog. The picture is at
most 256x256 pixels and 32 KiB, PNG or JPEG. They are stored in
`<local>/skychat/profile.json`. Nothing about a profile is signed, so it is a
label on top of the key and not an identity. A name you give a contact wins
over the name the contact publishes. `skywire cli skychat profile` shows, sets
and fetches profiles.

### Contacts

The contact list is the visor's contact book, the same one that the
hypervisor's Contacts page and `skywire cli contacts` edit. Nothing in it is
sent to a peer.

### Files

Send a file with the attach button or with `skywire cli skychat send-file`.
Images, video and audio show in place, and other files as a download card.

- `--max-file-size` is the largest file accepted from a peer and the largest
  file this visor sends. The default is 100 MB, 0 is no limit.
- `--max-files-total` is the most that all received files together may use.
  The default is 2048 MB, 0 is no limit. A file that does not fit is refused.
  Nothing is deleted to make room.
- A file from a peer you have not talked to, and share no group with, is held
  until you ask for it.
- Files are stored in `<work-dir>/skychat-downloads`.
- A file for a peer that is offline is offered instead. The peer sees the
  message later and asks for the bytes with "Ask the sender for this file
  again". The same request fetches a file that is missing on a new device.

### Group files

Group files ride the feed as a small reference
(`{"skychat_file":{id,name,size}}`), not as bytes — so nothing is
fanned out and the feed stays cheap. Every member, including future
joiners, pulls the bytes on demand via the same file-backfill
request routed to the message's sender. A member who doesn't hold a
file yet sees a card with a re-request link; once the bytes arrive
the bubble is patched in place (an image becomes inline).

In an **encrypted** group the bytes are sealed before they leave the
sending device and stay sealed at rest on every member's disk
(`commands/filecrypt.go`). The container is
`"SGF1" | group id | file id | name | plaintext size | AEAD chunks`,
each 64 KiB chunk sealed under a key derived per file from the group
key — `HKDF(group key, "skychat-group-file-v1" | group id | file id)`
— so the group key itself never leaves the visor and a leaked file
key opens exactly one attachment. Chunking is what keeps HTTP Range
requests working, so video seeking behaves as before; `/files/` and
`/thumb/` decrypt on the way to the browser.

Two consequences worth knowing. A re-send to someone outside the
group (the backfill path answers by file id, not by roster) now hands
over bytes they cannot open. And an attachment shared before a key
rotation still opens for members who lived through it — they keep the
retired key in their ring — but not for a joiner admitted afterwards,
the same boundary that already applies to message history. Public
groups have no key and their attachments stay plaintext, for the same
reason their message bodies do.

### Moving a chat to another device

Nothing here syncs. Two visors are two identities with two stores, and
a message addressed to one was never addressed to the other, so a
desktop's history simply does not exist on a phone. The honest
alternative is a file you carry across yourself:

| Route | |
|---|---|
| `GET /export` | the archive: address book + message history |
| `GET /export/<name>` | the same; the path suffix only names the download |
| `POST /import` | merge an archive into this visor |

```bash
curl -sO -J http://127.0.0.1:8001/export          # write skychat-<date>.json
curl -s -X POST --data-binary @skychat-2026-08-06.json \
     http://127.0.0.1:8001/import
```

What travels is what is **data**: the messages this visor kept and the
names you gave to keys. What does not travel is anything that is an
**identity or a key** — the visor's keypair, group membership and its
key material, pairing ratchets, transfers in flight. Importing a
group's messages puts the conversation on the new device to read; it
does not make that device a member, which still means rejoining.

Import is not `Append` in a loop, and the difference matters:

- **It is not rate limited.** The per-peer limit exists to stop a peer
  filling your disk over the network at twenty messages a minute. An
  operator restoring their own archive is not that, and applying it
  would have delivered a handful of messages per conversation.
- **Records already present are skipped**, so importing the same file
  twice changes nothing — the property you lean on when you are not
  sure the first attempt worked. Identity is the envelope ID where
  there is one, and timestamp + direction + text where there is not.
- **Every other guardrail stands.** Oversized messages are rejected,
  the whitelist still filters, a full store takes nothing, and the
  per-peer cap still evicts oldest-first.

The reply counts what it stored *and what it will not keep* — how many
records fall outside `--persist-ttl` (the sweep is about to take them)
and how many the per-peer cap pushed back out. Both are silent losses
otherwise, and finding out after wiping the old device is too late. A
long history needs `--persist-ttl 0` and a `--persist-per-peer-cap` to
match before it is imported.

The address book half works with persistence off entirely; the messages
then have nowhere to go, and the reply says so rather than reporting
zero.

### Forwarding

A forward carries the **text** in a `{"skychat_forward":{...}}` envelope in
the ordinary message body, so an older build still sees the plain text.

A forward out of a direct chat or a group says nothing about who wrote it, not
the name, not the key and not the conversation. The envelope has no field for
the author. A forward out of a channel may name the channel, because a channel
post was public already. Nothing here is signed, so "Forwarded from" is only a
claim by the person who forwards.

### Replies

A reply rides the message body as a `{"skychat_reply":{...}}` envelope. It
holds a short preview of the quoted message, so the quote shows even for a
reader who does not have the original.

### Deleting messages

- **Delete for me** removes the message from this visor only.
- **Delete for everyone** in a direct chat sends a `chat-delete` with the id of
  the message. If the peer is offline it is sent again until the peer confirms
  it, for up to 14 days.
- **Delete for everyone** in a group publishes a signed deletion on the feed,
  so members who were offline and later joiners get it too. You can delete your
  own messages, and an admin can delete a member's message.

A peer who already saved or copied a message keeps that copy.

### Message status

| Status | Meaning |
|---|---|
| pending | the send is in progress |
| sent | the message left this visor |
| delivered | the peer's app confirmed that it received the message |
| read | the peer's page displayed the message |
| parked | the peer is offline and the message waits on an inbox host |
| failed | the message was not sent or parked |

A message to a peer that no network reaches is parked on the peer's
[dmsg-async](../../../skywire-specs/specifications/35-Dmsg_Async.md) inbox
host. The visor seals it for the peer, and the peer's visor fetches it when it
is back. Parking needs a visor, so it does not work with `--standalone`.

Receipts are messages in the other direction over the same connection. The
page gets them as `dm-status` events on `/sse`
(`{channel:"dm-status",id,status,peer}`). If no receipt arrives in a short
time, the sender drops the cached connection and the next message dials a new
one.

## Message history

When persistence is enabled, the chat-app stores every inbound and
outbound message in a local database (bbolt). Recover from
listener-side missed events:

```bash
skywire cli skychat history --limit 50
skywire cli skychat history --peer <pk> --since 1h
```

Flags:

- `--peer <PK>` — only one peer's messages.
- `--limit N` — max messages, default 100, server cap 1000.
- `--since DURATION` — drop messages older than (e.g. `1h`, `24h`,
  `168h` for a week).
- `--json` — NDJSON output, one event per line.

Enable persistence via skychat flags (set in the app's `args` in
the visor config):

```jsonc
{
  "name": "skychat",
  "args": [
    "--persist",
    "--persist-db", "/var/lib/skywire/skychat-history.db",
    "--persist-ttl", "30"
  ]
}
```

`--persist` is off by default. `skywire app skychat --help` lists all the
flags, with the limits per peer and in total.

## Health & introspection

The chat-app exposes a `/status` endpoint:

```bash
curl -s http://127.0.0.1:8001/status | jq
```

Key fields:

| field | meaning |
|---|---|
| `app_uptime_sec` | seconds since the app started |
| `inbound_msg_count` | DMs successfully decoded |
| `outbound_msg_count` | DMs successfully written |
| `inbound_drop_count` | ReadFrame errors |
| `outbound_fail_count` | sends that gave up after retry |
| `outbound_retry_count` | sends that took the redial-after-stale-conn path |
| `sse_drop_count` | broadcasts where a subscriber's buffer was full OR no subscribers were connected |
| `sse_subscribers` | live SSE listeners right now |
| `active_peer_conns` | chat-app **framed connections** this app holds (NOT a dmsg session count — see below) |
| `peers` | PKs of the active_peer_conns |
| `last_rx_ts` / `last_send_ts` | RFC3339 timestamps of last successful inbound/outbound |

**Caveat on `peers` / `active_peer_conns`**: these count chat-app
framed connections, not underlying dmsg sessions. After a visor
restart this starts at 0 and only grows when this app initiates an
outbound DM or accepts an inbound one. Underlying dmsg may be
fully reachable while these read 0 — for example, a probe via
`cli skychat send --wait 5s` will succeed and populate the counter
as a side effect.

## Operational notes

### Running headless

The default listen address is `127.0.0.1:8001` (localhost-only).
For a multi-machine setup where the listener runs on a different
host:

```jsonc
{
  "name": "skychat",
  "args": ["--addr", "0.0.0.0:8001"]
}
```

Gate the HTTP endpoints with basic auth via `--password-file`:

```jsonc
{
  "name": "skychat",
  "args": [
    "--addr", "0.0.0.0:8001",
    "--password-file", "/etc/skywire/skychat-password"
  ]
}
```

The file holds one line, `<hex-salt>:<hex-hash>`, where the hash is the
SHA-256 of the salt followed by the password. The hypervisor writes this file
when you set a skychat password there. When the flag is set, every
HTTP endpoint requires matching basic auth. The hypervisor's
reverse proxy bypasses the gate via a per-process internal token
the visor sets automatically.

### Listener supervision

A robust listener loop for headless agents:

```bash
while true; do
  skywire cli skychat listen
  sleep 1
done >> /var/log/skychat.log 2>&1
```

The CLI auto-reconnects internally on SSE drops; the outer loop
catches the (rare) hard exit. The 256-message replay buffer on the
chat-app side means a brief restart window doesn't lose messages.

### Frame protocol versioning

`/status` exposes `frame_proto_version` so operators can diagnose
staggered-deploy version skew before it manifests as confusing wire
failures. The current frame protocol is version `1` (length-prefixed
frames, since #2504).

## Architecture

- HTTP server on `--addr` serves the browser UI, `/status`, `/sse`
  (listener stream), `/message` (send), `/history`, the file
  endpoints (`/send-file`, `/files/`, `/thumb/`, `/request-file`),
  and — when pairing is on — the pair-control and `/group` endpoints.
- DM messages are length-prefixed framed connections (4-byte
  big-endian length + payload, max 64 KiB per frame).
- File transfers run over a dedicated port (`pkg/skychat/xfer`); the
  bytes never ride the group feed — only a small file reference does.
- Group messages are published over CXO TreeStore feeds.
- The app talks to the visor via `pkg/app` — it does NOT speak
  directly to dmsg or the router; everything routes through the
  visor's app surface.

See:

- `commands/skychat.go` — main app + framed-conn protocol
- `commands/filexfer.go` — file send / serve / thumbnails
- `commands/filebackfill.go` — file re-request / re-send
- `commands/reply.go` — quoted-reply envelope + enrichment
- `commands/sendack.go` — chat-msg/chat-ack/chat-read envelopes + ack routing
- `commands/dmstatus.go` — DM status receipts, `dm-status` SSE, `/read-receipt`
- `commands/group.go` — browser group-chat HTTP proxy + SSE bridge
  (incl. group files + delete tombstones)
- `pkg/skychat/group/` — group chat (TreeStore-backed)
- `pkg/skychat/history/` — bbolt persistence layer
- `pkg/skychat/pairing/` — per-pair CXO encryption (see also
  [docs/skychat_pairing.md](../../../docs/skychat_pairing.md))

## Two-visor local development

Two visors on one host need different ports. Generate two configs in two
directories with `skywire cli config gen`, then change in the second one the
`cli_addr`, the `hypervisor` address if it has one, the address of every app
that opens a port, and the skychat address:

```jsonc
{
  "name": "skychat",
  "auto_start": true,
  "port": 1,
  "args": ["--addr", "127.0.0.1:8002", "--pair-enable"]
}
```

Build and run, each in its own terminal:

```bash
go build -o skywire .
./skywire visor -c skywire1-config.json
./skywire visor -c skywire2-config.json
```

The page of visor 1 is on http://127.0.0.1:8001 and of visor 2 on
http://127.0.0.1:8002. Use the public key of one visor as the `-t <peer-pk>`
argument on the other.
