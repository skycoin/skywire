# Skychat pairing: private messaging over CXO

A pair is a private conversation between two visors. Each side publishes its
messages on a CXO feed that only the other side may read, and seals every
message with a key that the two visors share. Keys are short-lived and are
replaced about once a day.

Compared with a plain direct message:

- A direct message opens a stream to the peer. The stream is encrypted between
  the two visors, and a message that cannot be delivered is parked in the
  peer's dmsg inbox. A pair message stays on the sender's feed instead, so an
  offline peer reads everything it missed when it comes back.
- A pair message is also sealed on the feed itself, not only while it travels.
- A pair needs the consent of both sides.

This document covers the design, the security model, the HTTP and SSE
interface, the configuration and the failure modes. The code lives in
`pkg/skychat/pairing/` (feeds, keys and storage), `pkg/visor/pairing.go` and
`pkg/visor/init_pairing.go` (visor RPC) and
`cmd/apps/skychat/commands/pairing.go` (HTTP and the handshake).

## Quick start

```bash
skywire cli skychat pair add -t <peer-pk>        # invite
skywire cli skychat pair accept --from <peer-pk> # on the other side
skywire cli skychat pair send -t <peer-pk> -m "hello"
skywire cli skychat pair list
```

## Architecture at a glance

```
Alice's visor                        Bob's visor
─────────────                        ───────────
 ┌──────────────┐                    ┌──────────────┐
 │ pairing.Mgr  │                    │ pairing.Mgr  │
 │  ┌────────┐  │                    │  ┌────────┐  │
 │  │ Pair   │  │                    │  │ Pair   │  │
 │  │ ┌────┐ │◄─┼──── DMSG :PORT ───►│  │ ┌────┐ │  │
 │  │ │CXO │ │  │   (deterministic    │  │ │CXO │ │  │
 │  │ │node│ │  │    pair port)       │  │ │node│ │  │
 │  │ └────┘ │  │                    │  │ └────┘ │  │
 │  └────────┘  │                    │  └────────┘  │
 └──────────────┘                    └──────────────┘
        ▲                                    ▲
        │ visor RPC                          │ visor RPC
        │                                    │
 ┌──────┴───────┐                    ┌───────┴──────┐
 │  skychat     │                    │  skychat     │
 │  (HTTP+UI)   │                    │  (HTTP+UI)   │
 └──────────────┘                    └──────────────┘
```

Each side runs **one CXO node per pair**. The node listens on a
deterministic DMSG port computed from
`SHA256(min(pkA,pkB) || max(pkA,pkB)) mod 50000 + 10000`. Both ends
compute the same port from public information alone, so no
out-of-band port negotiation is needed.

The CXO node hosts **two roles** on the same node:

- **Publisher** — shares this side's outbox feed (feed PK = own
  visor PK), with an allowlist of exactly the peer's PK.
- **Subscriber** — connected to the peer's outbox feed (feed PK =
  peer's visor PK).

One node per pair, two feeds carried on it (own + peer's), addressed
by feed PK. This is materially simpler than running separate
publisher and subscriber CXO nodes per pair on different ports.

## Security model

Three layers, in order of how aggressively they fail:

### Layer 1: Subscriber allowlist (TreeStore)

`treestore.Publisher` exposes an allowlist of permitted subscriber
PKs. The CXO node's `OnSubscribeRemote` hook rejects subscribe
requests from any peer not on the list with a generic `"subscribe
rejected"` error — indistinguishable from "feed doesn't exist," so
a probing peer can't enumerate the allowlist.

For pair feeds, the allowlist is exactly `[peer_pk]`. Even if a
random crawler discovers the visor's pair port, they can't
subscribe and read.

### Layer 2: message encryption with short-lived keys

Every message body is sealed with ChaCha20-Poly1305 and a fresh random 12-byte
nonce, which is prepended to the ciphertext. A changed leaf fails the
authentication tag and is dropped.

The key comes from a ratchet of short-lived key pairs:

1. Each side makes a ratchet key pair and publishes the public half at
   `ratchet/<generation>` on its pair feed. The announcement is signed with
   the visor's identity key. The peer checks that signature against the public
   key it paired with.
2. The two current ratchet keys give an epoch secret by ECDH. An epoch is one
   combination of the two ratchet keys. The epoch key is
   HKDF-SHA256 of that secret, with the epoch ID as salt.
3. The sender replaces its ratchet key when the key is 24 hours old or has
   covered 512 messages, once the peer has announced a key of its own. The old
   ratchet secret is then deleted.

What this gives:

- Someone who learns a visor's identity key later cannot open the epochs that
  came before, because the ratchet secrets are gone.
- Someone who learns one epoch key can read that epoch and no other. There is
  no separate key for each message inside an epoch.

Limits to know:

- An announcement is published when a side sends, not on a timer. Epoch keys
  therefore start after each side has sent at least one message. Messages
  before that use one fixed key from the ECDH of the two identity keys. A peer
  whose build has no ratchet also stays on the fixed key. Once a pair has an
  epoch, it does not go back to the fixed key.
- Each side keeps up to 256 past epoch keys, so that it can still read the
  history on the feeds. At one rotation a day this is about eight months.
  Older messages on the feed can no longer be opened.
- The pair secrets are stored in `<local_path>/pairing/pairs.db`, sealed with a
  key from the visor's secret key. This does not replace disk encryption. The
  visor config holds the secret key.

A message for an epoch that cannot be derived yet waits until the peer's
announcement arrives.

`skywire cli skychat pair list` and `GET /pair` show the state of each pair in
the fields `epoch`, `forward_secret` and `key_generation`.

### Layer 3: Transport-level metadata privacy (transport-dependent)

The pair feed runs over whatever transport the visor uses to
connect to the peer's DMSG port. The pairing layer doesn't pick
the transport; the visor's standard transport selection does. So:

- **STCPR (direct PK-to-PK TCP)** — direct visor-to-visor; no
  intermediate node observes the connection metadata.
- **DMSG via untrusted servers** — DMSG servers see "Alice's visor
  opened a stream to Bob's visor on port X at time T." This is
  inherent to public-port DMSG and not specific to chat.
- **Multihop routes** — chat traffic over a 3-hop route exposes
  only "Alice → first hop" and "last hop → Bob" to the respective
  endpoints; the middle is opaque.
- **Multiplexed transports** — when a transport carries multiple
  flows (multiple users, multiple route groups), per-flow timing/
  volume analysis becomes much harder.

So **content privacy is provided by Layers 1+2 inside the chat
layer**, while **metadata privacy depends on the transport
configuration** the visor is running. Strong-anonymity setup =
STCPR + multihop routes; chat inherits whatever level of metadata
hiding the transport gives it.

### What still leaks

Even with all three layers:

- **Path metadata** in the CXO leaf paths `msgs/<unix-nanos>/<seq>` and
  `ratchet/<generation>`.
  An observer who somehow gets read access still sees timing and
  ordering, just not content.
- **Pair-port confirmation**: anyone who already knows two PKs of
  interest can compute their pair port and confirm whether one
  visor is listening. They can't enumerate contacts from this.
- **Traffic analysis** at the transport layer: nation-state-level
  adversaries observing both endpoints' DMSG traffic can correlate
  ciphertexts. Defending against this requires constant-rate cover
  traffic, which is out of scope for chat alone.

## Pairing handshake

```
Alice                                 Bob
─────                                 ───
POST /pair {bob_pk}
  visor.PairAdd(bob)  [pending]
  send pair-invite ──────────────►   pending list
                                     SSE channel=pair-invite (received)
                                     the UI shows accept and decline

                                     Bob accepts:
                                       visor.PairAdd(alice) [pending]
                                       visor.PairMarkActive(alice) [active]
                                     ◄───── send pair-ack
  visor.PairMarkActive(bob) [active]
  SSE channel=pair-invite (accepted)

                                     Or Bob declines:
                                     ◄───── send pair-decline
  visor.PairRemove(bob)
  SSE channel=pair-invite (declined)
```

The frames `pair-invite`, `pair-ack` and `pair-decline` are small JSON objects
such as `{"type":"pair-invite","id":"…"}`. They travel on the direct message
path, over skynet first and then over dmsg. The peer acknowledges each frame. A
frame with no acknowledgement within 10 seconds is parked in the peer's dmsg
inbox and arrives when the peer is back online. A frame that arrives twice is
recognised by its ID and ignored.

An invite never attaches the peer by itself. It waits in a pending list until
the user accepts or declines it. An accepted pair also marks the peer as
accepted for ordinary messages.

## HTTP API

The endpoints exist only when the app runs with `--pair-enable`. Without it
they return `404`. They return `503 Service Unavailable` while the visor RPC is
not reachable.

### Pairs

| Method | Path                              | Body              | Effect |
|--------|-----------------------------------|-------------------|--------|
| GET    | `/pair`                           | -                 | List pairs (`[]PairInfo` JSON) |
| POST   | `/pair`                           | `{"peer_pk":"…"}` | Add the pair and send `pair-invite` |
| DELETE | `/pair/<peer_pk>`                 | -                 | Remove the pair (its status becomes revoked) |
| GET    | `/pair/inbox?since=…&limit=…`     | -                 | Read received messages. `limit` is 1 to 1000, default 100 |
| POST   | `/pair/<peer_pk>/message`         | `{"text":"…"}`    | Publish one message. Returns `{"ok":true,"id":"…"}` |
| DELETE | `/pair/<peer_pk>/message?id=<id>` | -                 | Delete your own message for both sides |

### Invites

| Method | Path                               | Effect |
|--------|------------------------------------|--------|
| GET    | `/pair/invites`                    | List pending invites |
| POST   | `/pair/invites/<peer_pk>/accept`   | Accept: add the pair, mark it active, send `pair-ack` |
| POST   | `/pair/invites/<peer_pk>/decline`  | Drop the invite and send `pair-decline` |

## Events

Events on `/sse` are JSON objects. The `channel` field tells them apart:

| `channel`       | Other fields                                         | Meaning |
|-----------------|------------------------------------------------------|---------|
| (absent)        | `sender`, `message`, `id`                            | Direct message |
| `"pair"`        | `sender`, `message`, `peer`, `ts`, `id`              | Pair message received |
| `"pair-invite"` | `event ∈ {received,accepted,declined}`, `peer`, `ts` | The state of a handshake changed |

A deletion arrives as a `dm-status` event with the status `deleted`.
`skywire cli skychat events --channel pair` prints the pair messages as NDJSON.

## Configuration

A generated config starts skychat with `--pair-enable`. Set `SKYCHATPAIR=false`
in `/etc/skywire.conf` and run `skywire autoconfig` to turn it off. The bare
`skywire app skychat` command has it off by default. Groups, voice calls,
profiles and presence need the same connection to the visor.

```
--pair-enable           bool       connect to the visor for pairs and groups (default: false)
--pair-rpc              string     visor RPC address (default: localhost:3435)
--pair-poll-interval    duration   how often the app reads the visor's inbox (default: 1s)
```

The visor keeps the state in `<local_path>/pairing/`:

```
pairing/
├── pairs.db          pairs, their status and their sealed keys
└── cxo/
    └── pair/
        └── <peer-pk-hex>/    the CXO store of one pair
```

A browser visor keeps the feeds in memory. Removing a pair marks its record as
revoked and leaves the data on disk.

The visor holds the last 1024 received pair messages for the app to read. With
`--persist` the app also stores them in its history.

## Ports

A pair port is computed from the two public keys and lies in `[10000, 60000)`.
The visor refuses to register another CXO feed on a port in this range. The
ports in `pairing.ReservedPorts()` are never used. When the hash lands on one,
both sides walk forward to the same next free port.

## CLI without the skychat app

`skywire cli visor pair` calls the visor RPC directly. It registers a pair on
this visor only and sends no invite, so run it on both sides.

```
skywire cli visor pair                         # list pairs
skywire cli visor pair add <peer-pk>           # register a pair
skywire cli visor pair rm <peer-pk>            # remove it
skywire cli visor pair send <peer-pk> "hello"
skywire cli visor pair poll [--since RFC3339]
```

## Failure modes

- **The visor RPC is not reachable.** The app keeps trying to connect. The
  `/pair` endpoints return 503 meanwhile.
- **The peer is offline.** An invite is parked in the peer's dmsg inbox.
  Messages stay on your feed. The visor retries the connection to the peer's
  feed in the background, with a pause that grows from 5 seconds to 5 minutes.
- **A message cannot be decrypted.** It is skipped and a debug line is logged.
- **Skychat restarts while an invite is pending.** Pending invites are kept in
  memory only, so the list is empty after a restart. Ask the peer to invite
  again.
