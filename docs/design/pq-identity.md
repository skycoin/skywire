# Post-Quantum Identity

## Status

Phase 1 was implemented (#6567, #6571, #6574) and removed on 2026-12-11.
No handshake used the bound keys before Phase 2, so the binding protected
nothing yet. Embedding it in every dmsg discovery entry grew an entry from
178 B to 9,206 B, and it was resent on every entry update. A future attempt
keeps the binding out of the entry, on a dedicated discovery endpoint where
it is sent once, and lands together with Phase 2.

The Phase 1 section below describes the removed implementation. None of it,
including `pq_seeds`, the `pq-binding` endpoints and `skywire cli visor pq`,
is in the code. A `pq_seeds` block left in a config is kept and ignored.

The whole document is a proposal. Companion to
[pq-hybrid-noise-handshake.md](pq-hybrid-noise-handshake.md), which protects
the secrecy of traffic, and [pq-signatures-mldsa.md](pq-signatures-mldsa.md),
which covers signatures.

## 1. Problem

A skywire node is identified by its secp256k1 public key. The key is the
address in `<pk>.dmsg` and `<pk>.skynet` names, in whitelists, in discovery
and in routing. Every handshake proves identity with that key alone.

The ML-KEM hybrid handshake already protects recorded traffic from a future
quantum computer. It does not protect identity. Someone with a quantum
computer can recover a secp256k1 private key from the public key and then
impersonate the node in real time: a visor, a dmsg server, a deployment
service, or the host behind a whitelist.

Measured on develop (2026-12-10, excluding vendor and tests):

| What | Count |
|---|---|
| uses of `cipher.PubKey` | 5154 in 786 files |
| files that run a Noise handshake | 12 |
| places that make or check a secp256k1 signature | about 20 |

## 2. Why the key cannot simply become a PQ key

The address has to fit in one DNS label, which is at most 63 characters. Today
the key is 33 bytes, which is 53 characters in base32.

| Key | Public key | base32 | Signature |
|---|---|---|---|
| secp256k1 (today) | 33 B | 53 | 65 B |
| ML-DSA-44 | 1312 B | 2100 | 2420 B |
| ML-DSA-65 | 1952 B | 3124 | 3309 B |
| Falcon-512 (FN-DSA, not final) | 897 B | 1436 | about 666 B |
| SLH-DSA-128s | 32 B | 52 | 7856 B |
| SHA-256 of the keys | 32 B | 52 | none |

The secp256k1 signature is `cipher.Sig`, a 64-byte compact signature plus one
recovery byte.

SLH-DSA fits, but its signatures are large and slow to make. The lattice
schemes cannot be an address.

## 3. Design: the address is a hash of the keys

A node holds its secp256k1 key and two post-quantum keys: an ML-KEM-768 key
for handshakes (§4) and an ML-DSA-65 key for signed records (Phase 3), bound
to the secp256k1 key in a binding (§5). Its ID is the hash of its first binding

```
ID = SHA-256( "skywire-id-v2" || key type || signed content of the first binding )
```

which is 32 bytes: 52 base32 characters or 64 hex characters. The binding holds
all three keys and the commitment to a recovery key, so the ID covers them, and
as in KERI a rebind to new keys keeps it (§5). A Skycoin address
is built the same way, as a hash of a public key.

The label and the key type byte come from libp2p and Tor (§8). Key type 1 is
the set above. A later key set gets a new type byte and keeps the same address
form. Every field has a fixed length for its type, so the input is unambiguous.

- The chain of bindings (§5) travels with the ID: in the handshake, in
  discovery, or from a local cache. A receiver hashes the first binding,
  checks each rebind, and refuses the keys if the hash does not match.
- Impersonating an ID needs keys that hash to it, a second preimage. Even with
  Grover's algorithm that is about 2^128 work.
- An old key (66 hex characters, starting `02` or `03`) and a new ID (64 hex
  characters) are told apart by length, so both forms can be accepted during a
  migration.

### The PQ key must be independent

The PQ keys must come from their own random seeds. They must **not** be derived
from the secp256k1 secret key. [pq-signatures-mldsa.md](pq-signatures-mldsa.md) §7
proposes `HKDF(existing SK, "skywire-mldsa-v1")`. That is fine for signatures
alone, but it gives no identity protection: anyone who recovers the secp256k1
secret key with a quantum computer can derive the PQ key as well. The cost is a
second secret to back up, kept in the config next to `sk` (§5).

Each node keeps the ML-KEM key as its 64-byte seed and never imports an
expanded key. ML-KEM is not binding against a maliciously built private key
(§8, KEM binding), and a key a node makes from its own seed avoids that case.

## 4. Example: the standalone pty host

Today a client dials `<pk>@<ip>:<port>`. The host uses Noise XK
(`pkg/pty/cli_tcp.go`, `dialNoiseTCP`), which needs the host's key before the
first message. Nothing on the wire gives out that key, so the user brings it.

With IDs the user brings `<id>@<ip>:<port>` instead.

1. The host sends its full keys inside the encrypted handshake.
2. The client hashes them, refuses the session unless the hash equals `<id>`,
   and caches the keys.
3. The host proves it holds both keys. The secp256k1 proof stays as it is. The
   post-quantum proof is the host's static ML-KEM-768 key, which the client
   encapsulates to, as in KEMTLS and PQ-Noise. The handshake hashes the
   encapsulation key and the ciphertext into its transcript.
4. The client sends its own keys the same way. The host hashes them and checks
   the result against its whitelist of IDs.

A client cannot encapsulate to a key it does not have yet. So the first contact
with a standalone host needs one extra message, as in pqXX, in which the host
sends its keys before the client encapsulates. The other choice is an ML-DSA
signature over the transcript for that first connection only. Once the client
has cached the keys, later connections use the pqXK shape, and the pqKK shape
when both sides know each other's keys. Visors that learn keys from discovery
start at pqKK and add no round trip.

If the client sends the ID it wants before the handshake, one `ip:port` can
serve several identities, as TLS SNI does. That is left for later.

## 5. Phases

### Phase 1: bind a PQ key to each existing key

This was implemented and then removed on 2026-12-11 (see Status). It is
kept as a record of that design, not a description of current code.

Each node generates its PQ keys from fresh random seeds and signs a binding
with its secp256k1 key. The binding (label `skywire-pq-binding-v3`) holds

- the label
- the secp256k1 public key
- the ML-KEM-768 encapsulation key
- the ML-DSA-65 public key
- the recovery algorithm, one byte, 1 for SLH-DSA-SHA2-192s
- the recovery digest, SHA-256 of the algorithm byte followed by the recovery
  public key

and two signatures over exactly those fields, concatenated in that order:
one by the secp256k1 key and one by the bound ML-DSA-65 key. The binding goes
in the node's dmsg discovery entry as the optional field `pq_binding`, and in
the handshake for hosts that have no discovery. In JSON the algorithm is the
new field `recovery_algorithm`. A parser that predates it ignores the field
and still reads the rest, so old and new visors and discoveries keep
exchanging entries.

The content has no timestamp and no counter. Everything in it is derived from
the seeds, so a node rebuilds the same content from the same config on every
start. A timestamp made every restart look like a different binding, and a
counter would be state the node has to keep, which a restored config backup
would get wrong. The ML-DSA signature is deterministic (`SignDeterministic`),
so that part is byte-identical too.

Discovery and peers keep the **first binding seen** for a key and refuse to
replace it, except through a rebind (below). A binding published before a
quantum computer exists cannot be overwritten later, even by someone who has
recovered the secp256k1 secret key.

Bindings labelled `skywire-pq-binding-v2`, from develop builds before this
format, are ignored entirely. Discovery stores v3 under the redis keys
`pqbinding3:<pk>` and `pqbinding3-history:<pk>`. It never reads the v2 keys
`pqbinding:<pk>`, and drops a v2 binding from an entry it is posted with, so
such a visor's entry is still published, without a binding.

#### The recovery key

The recovery key is SLH-DSA-SHA2-192s (FIPS 205), a hash-based signature.
Its security rests on SHA-2 alone, not on the lattice problems ML-DSA and
ML-KEM share, so a break of those still leaves a way to move a binding to
new keys. Its public key is 48 B and a signature is 16224 B. Signing takes a
few seconds, which is fine for a step that runs once in a node's life.

The algorithm byte is part of the digest, so a recovery key of one algorithm
can never stand in for the digest of another. A rebind signed by an ML-DSA
recovery key is refused.

#### The ID and the chain

The node ID is the hash of its **first** binding, the inception binding, as
in KERI: SHA-256 of `skywire-id-v2`, the key type and the signed content of
that binding. It covers the recovery commitment, so the ID names the key
that may rebind it. A rebind does not change the ID.

The chain is the inception binding followed by each rebind in order.
Discovery serves it at `GET /dmsg-discovery/pq-binding/{pk}/chain`. To check
a chain against an ID, hash the inception binding and compare, then check
that each rebind is signed by the recovery key the binding before it commits
to, and that every binding verifies. `skywire cli visor pq check <pk> --id
<id>` and `pq history <pk> --id <id>` do this. Without `--id` they print the
chain's own ID, which is only as good as discovery's word.

The chain has a compact binary form for the Phase 2 handshake: a format byte
(1), the inception binding as its signed content, 65-byte secp256k1 signature
and ML-DSA signature, a varint count, then for each rebind its binding, the
algorithm byte, the 48-byte recovery key and the SLH-DSA signature. The hash
each rebind replaces is left out and rebuilt from the binding before it. A
chain with no rebinds is 6599 B, and each rebind adds 22870 B.

#### Proof of possession

The ML-DSA self-signature proves the node holds the ML-DSA key it binds, so
nobody can bind a key they do not hold. Discovery and `skywire cli visor pq
check` verify both signatures. Possession of the ML-KEM key is proven in
Phase 2, where the peer encapsulates to it during the handshake.

#### Where the seeds live

The seeds sit in the visor config next to `sk`, as `pq_seeds`:

- `mlkem768_seed`, 64 bytes, and `mldsa65_seed`, 32 bytes
- `recovery_algorithm` and `recovery_digest`, the commitment
- `recovery_seed`, the 72-byte SLH-DSA seed the digest commits to
- `recovery_seeds_older`, recovery seeds the node held before, each with its
  algorithm and digest, at most eight

The public keys are derived and not stored. The fields are optional, so
older configs still parse.

- `config gen -r`, `config update`, `skywire autoconfig` and the package
  post-install scripts (which run autoconfig) keep `pq_seeds` whenever they
  keep `sk`. A config regenerated under a different key starts without seeds.
  `config gen -r` and `config update` also keep config keys they do not know.
- `pq_seeds` is hidden wherever `sk` is: the runtime config the hypervisor UI
  and `config show` read, the file fallback of `config show`, and the config
  `config update` logs. `config identity export` prints it with the key,
  since it belongs to it.
- A config with no seeds gets fresh ones on the visor's next start, written
  into the config. A `pq-identity.json` left by a develop build is moved into
  the config once and deleted.
- Seeds a develop build wrote, with an ML-DSA recovery digest and no
  algorithm, keep their ML-KEM and ML-DSA seeds and get a fresh SLH-DSA
  recovery seed. The `pq-recovery.json` and `pq-recovery-<digest>.json` files
  those builds wrote beside the config move into `recovery_seeds_older` once
  and are deleted after the config is written. They cannot sign a v3 rebind,
  but nothing that was meant to be kept is thrown away.
- A config that cannot be written, or that came from stdin, keeps fresh seeds
  in memory and the visor logs one warning. Its binding then changes on every
  start, and discovery refuses every one after the first, which only means
  the entry is published without it. A stdin config that carries seeds uses
  them.
- The browser visor keeps its config in the tab's virtual filesystem, which
  is saved to IndexedDB, so it publishes a binding too and keeps its seeds
  across reloads.

The recovery seed sits in the config with the rest. Keeping it apart from
`sk` would only help against an attacker who reads the config, and that case
is answered differently (below).

#### Rebind

The recovery key answers the case of a lost PQ secret, as KERI pre-rotation
does. Only its digest is published. A quantum attacker cannot use it, because
the digest hides the key until it is used.

Rebind exists for two cases only: the ML-KEM and ML-DSA seeds are lost while
`sk` survives, and moving to new algorithms after a break. **A stolen config
is not answered by a rebind.** Whoever holds the config holds `sk` and the
recovery seed too, so the owner generates a new identity, with a new `sk`,
and stops using the old one.

A rebind carries

- the new binding, with both of its signatures, committing to a fresh
  recovery digest
- the recovery algorithm and the revealed recovery public key
- an SLH-DSA signature by that key, with context `skywire-pq-rebind-v3`,
  over `"skywire-pq-rebind-v3" || SHA-256(content of the replaced binding) ||
  content of the new binding`

and goes to `POST /dmsg-discovery/pq-binding/{pk}/rebind`. Discovery accepts it
only if the replaced hash is that of the binding it holds now, the algorithm
matches the one that binding commits to, the revealed key hashes to its
digest, the new binding commits to a different digest, and every signature
holds. It then swaps the stored binding in a redis script that checks the
stored value first, so of two rebinds of the same binding exactly one wins and
the other is refused as stale. Each rebind names the binding it replaces, so
the bindings form the chain above. A replay names a binding that is no longer
stored, and its recovery key matches no current digest, so it changes nothing.

Discovery keeps every rebind, with the binding it replaced, in an append-only
list, served at `GET /dmsg-discovery/pq-binding/{pk}/history` and as the chain.

#### Automatic rebind

The visor reads the chain discovery holds for its key shortly after start,
every 30 minutes after that, and at once when discovery refuses the binding in
its entry. When discovery holds a different binding and a recovery seed in
the config, current or older, matches the digest that binding commits to, the
visor rebinds by itself:

1. if that seed is the current one, it moves to `recovery_seeds_older` and a
   fresh recovery seed takes its place, since the new binding must commit to
   a different key
2. the visor writes the new seeds into its config, then signs and sends the
   rebind
3. once discovery accepts, the spent recovery seed is dropped from the config
   and the new binding is published. If discovery refuses, the previous seeds
   go back

Writing the seeds first means the recovery seed the new binding commits to is
never only in memory once discovery holds it.

The common case is a config whose ML-KEM or ML-DSA seed was lost or edited
away while the recovery seed survived. The visor makes fresh ML-KEM and
ML-DSA seeds, keeps its recovery seeds, and the check above moves the binding.

When no recovery seed in the config matches, the visor does not rebind, and
its status says so. The operator then runs

```
skywire cli visor pq rebind --recovery /path/to/config-backup.json
```

on a machine that can reach the visor's RPC, with a visor config, or a backup
of one, whose `pq_seeds` hold the matching recovery seed. The command makes
new seeds and a new recovery seed, signs the rebind locally and hands both to
the visor, which writes the seeds into its config and sends the rebind as
above. The backup's recovery seed never reaches the visor.

#### Status

The visor reports the state of its binding as `pq_binding` in its health,
which `skywire cli visor state` (`--select health`), `visor pq binding` and
the hypervisor UI overview show. The overview raises an alert when the
binding is refused.

- `pending`, the binding is published and discovery has not confirmed it
- `bound`, discovery holds this visor's binding. The status carries the ID
  and the number of rebinds
- `rebinding`, discovery holds another binding and the visor is replacing it
- `refused`, discovery holds another binding and the visor cannot replace it
  by itself. The reason says what to do
- `none`, the visor publishes no binding. The reason says why

#### Lost config

If the config is lost but `sk` survives (from `config identity export` or
another backup), the new config has no seeds. The visor makes fresh ones and
discovery refuses the new binding, so the entry is published without it, and
the status is `refused`. Run `pq rebind` with a config backup that holds the
recovery seed to move the binding to the new keys. Without one the key keeps
its first binding for good, which is the point of the first-binding rule.

#### Not yet done

A binding is only as good as the service that keeps it. So bindings also go in
an append-only log whose checkpoints are cosigned by transport discovery and
other witnesses, and visors compare checkpoints. Then dmsg discovery cannot
show different first bindings to different peers. TODO: the log is a follow-up
and Phase 1 ships without it. Discoveries that share one redis share one chain.
A discovery with its own store that learns entries over the CXO feed keeps
its own first binding, and drops the binding of an entry that differs from it.

This is the only time-sensitive step. A binding published after a quantum
computer exists cannot be trusted. Every binding published before then can be.
It costs a few seeds in the config, one field in the discovery entry and a few
CLI commands.

### Phase 2: a post-quantum proof in every handshake

Add the static ML-KEM-768 proof of §4 to the 12 handshake files, next to the
secp256k1 proof. A peer must prove both the secp256k1 key and the ML-KEM key
bound to it in Phase 1. Where both keys are known from discovery this is pqKK
and adds no round trip.

Roll it out as the ML-KEM hybrid was: offer it first, then require it from a
cutoff version gated on the fleet census (`skywire cli svc tpd versions`).

Addresses, names, whitelists and configs do not change. This gives most of the
protection. Its limit is that it rests on the bindings recorded in Phase 1, so
a node that never published one is not covered.

### Phase 3: hybrid signatures on signed records

Records that control the network are signed with both keys. Use the tiers in
[pq-signatures-mldsa.md](pq-signatures-mldsa.md) §4 and start with `httpauth`,
dmsg discovery and transport discovery. An ML-DSA-65 signature is 3309 B
against 65 B today, so these records grow to a few KB each.

### Phase 4, optional: the hash ID as the address

Add the ID type next to `cipher.PubKey` and accept both forms in names and
whitelists, retiring the key form over time. Addresses become self-certifying,
so they need no discovery and no first-binding rule, and a node created after a
quantum computer exists is still protected.

This is the large phase. It touches the 5154 uses and every wire format that
carries a 33-byte key, such as route setup packets and transport IDs derived
from two keys. It is only worth doing if Phases 1 to 3 are not enough, for
example if the first-binding rule in discovery becomes the weak point.

## 6. Out of scope

The Skycoin chain. Its addresses and spend signatures are secp256k1 consensus
rules, and changing them needs a hard fork.

## 7. Open questions

- Which first-contact shape for the standalone host, the extra message or an
  ML-DSA signature (§4).
- Whether routing ever addresses a node by its ID rather than its key (Phase 4).
- Who the log witnesses are besides transport discovery, and how visors
  compare checkpoints (§5).

The handshake proof, the recovery question and the witness question are now
answered in §4 and §5. The discovery entry carries the binding as the optional
field `pq_binding`. The entry signature leaves the field out, so an older
parser that drops it still verifies the entry, and the binding carries its own
secp256k1 and ML-DSA signatures.

## 8. Prior art

Checked December 2026. Sizes are quoted from the cited source.

### Hash-of-key addresses

- **libp2p.** A peer ID is a multihash of the protobuf-encoded key, which
  includes the key type. Keys of at most 42 bytes are inlined with the identity
  multihash and longer keys are hashed with SHA-256
  ([spec](https://github.com/libp2p/specs/blob/master/peer-ids/peer-ids.md)).
  An ML-DSA key type is proposed but still open, and its reviewers ask the same
  question we do, hybrid identity or a clean move
  ([specs#710](https://github.com/libp2p/specs/pull/710)). For us, hash a key
  type and version byte into the ID, not the bare keys.
- **cjdns.** The IPv6 address is the first 16 bytes of SHA-512(SHA-512(key)),
  and keys are generated until the result starts with `0xFC`. A node learns the
  key for an address from handshakes and from find-node replies that carry
  full keys ([whitepaper](https://github.com/cjdelisle/cjdns/blob/master/doc/Whitepaper.md)).
  This is our Phase 4 shape, and it shows that every lookup must return the
  full keys.
- **Yggdrasil.** The address is not a hash. It holds 112 bits of the bitwise
  inverted ed25519 key, and the router searches the DHT by that partial key
  ([address.go](https://github.com/yggdrasil-network/yggdrasil-go/blob/develop/src/address/address.go)).
  A truncated key is weaker than the key, which our full 32-byte hash avoids.
- **Tor onion v3.** The address is the 32-byte ed25519 key, a 2-byte checksum
  and a version byte, 56 base32 characters
  ([spec](https://spec.torproject.org/rend-spec/encoding-onion-addresses.html)).
  Tor has no proposal yet for PQ onion addresses. Proposal 355 says next
  generation security "will require relays to have PQ identity keys" and leaves
  that design for later
  ([prop 355](https://spec.torproject.org/proposals/355-revisiting-pq.html)).
  The version byte is the part worth copying.

### PQ authentication in the handshake

- **PQ-Noise** (Angel, Dowling, Hülsing, Schwabe, Weber, CCS 2022). It
  replaces each DH in Noise with a KEM and proves the patterns with an
  IND-CCA KEM ([paper](https://eprint.iacr.org/2022/539),
  [PDF](https://www.cryptojedi.org/papers/pqnoise-20220519.pdf)). pqKK keeps
  the round trips of KK. pqXK sends the initiator's static key in a third
  message and needs a fourth for the responder's `skem`, so it is one message
  longer than XK. The benchmark used Kyber-768, and the paper gives no wire
  sizes. A KEM can only authenticate a party whose public key the peer already
  holds.
- **KEMTLS** (Schwabe, Stebila, Wiggers, CCS 2020). The server authenticates by
  decapsulating to a static KEM key in its certificate instead of signing. The
  authors report under half the bandwidth of size-optimized PQ TLS 1.3
  ([paper](https://eprint.iacr.org/2020/534)). Its IETF form is AuthKEM
  ([draft](https://datatracker.ietf.org/doc/html/draft-celi-wiggers-tls-authkem-07)).
- **Rosenpass.** It runs beside WireGuard and feeds its output into the
  WireGuard pre-shared key. Static keys are Classic McEliece 460896 with a
  524160-byte public key and a 188-byte ciphertext, and they are exchanged out
  of band, never on the wire. Ephemeral keys are Kyber-512, 800-byte key and
  768-byte ciphertext
  ([whitepaper](https://rosenpass.eu/whitepaper.pdf)). Static KEM
  authentication works in practice, but only where peers already hold each
  other's keys.
- **WireGuard.** The protocol offers an optional 32-byte pre-shared key "for,
  say, post-quantum resistance"
  ([protocol](https://www.wireguard.com/protocol/)). On 2026-12-02 Donenfeld
  said a v2 is being investigated, with no algorithm or timeline, and that the
  advice today is to fill the PSK offline or from PQ exchanges run inside the
  tunnel ([list](https://lists.zx2c4.com/pipermail/wireguard/2026-December/009817.html)).
  The identity stays the classical static key. A PSK from an in-tunnel
  exchange protects secrecy only, which our ML-KEM hybrid already does.
- **OpenSSH.** `mlkem768x25519-sha256` has been the default key exchange since
  10.0 in April 2025. Host keys are still classical, and OpenSSH says it "will
  add support for post-quantum signature algorithms in the future"
  ([pq.html](https://www.openssh.org/pq.html)). Its `known_hosts` is the same
  first-binding rule as our Phase 1.

### Hybrid signatures and KEMs

- **LAMPS composite ML-DSA.** Published as RFC 10073 in November 2026. The
  message is prehashed and prefixed with a fixed string, an algorithm label and
  the context. The two signatures and the two public keys are concatenated.
  secp256k1 is not among the pairings
  ([datatracker](https://datatracker.ietf.org/doc/draft-ietf-lamps-pq-composite-sigs/)).
  We can copy the construction with our own label.
- **X-Wing** pairs ML-KEM-768 with X25519, with a 1216-byte public key and a
  1120-byte ciphertext. It is still an individual draft, and it is not an
  authenticated KEM
  ([draft](https://datatracker.ietf.org/doc/draft-connolly-cfrg-xwing-kem/)).
  The CFRG hybrid KEM draft defines generic combiners and is waiting on a
  revised draft
  ([draft](https://datatracker.ietf.org/doc/draft-irtf-cfrg-hybrid-kems/)).
- **KEM binding.** Cremers, Dax and Medinger define binding properties that
  rule out re-encapsulation attacks
  ([paper](https://eprint.iacr.org/2023/1933)). ML-KEM meets the LEAK-BIND
  properties, but Schmieg showed it lacks MAL-BIND-K-CT and MAL-BIND-K-PK when
  an attacker can craft the private key
  ([paper](https://eprint.iacr.org/2024/523)). The X-Wing draft repeats this
  and warns against moving expanded decapsulation keys between
  implementations. So ML-KEM is fine for static authentication when each node
  makes its own key from a seed and the handshake hashes the public key and
  ciphertext into the transcript, as Noise does. Go's `crypto/mlkem` stores
  the key as a 64-byte seed
  ([docs](https://pkg.go.dev/crypto/mlkem)).

### Where the first binding lives

- **CONIKS** lets users monitor their own bindings and lets clients and
  providers detect a provider that shows different views to different users
  ([paper](https://www.cs.princeton.edu/~mfreed/docs/coniks-sec15.pdf)).
- **Apple Contact Key Verification** uses a log-backed map. Devices check
  consistency proofs and gossip log hashes inside a small share of messages to
  catch split views
  ([Apple](https://security.apple.com/blog/imessage-contact-key-verification/)).
  We could not confirm a current Google key transparency log for user keys.
  Google's 2017 project is the older reference
  ([Google](https://security.googleblog.com/2017/01/security-through-transparency.html)).
- **IETF KEYTRANS** is a working group draft with an append-only log and
  versioned labels. Users detect a fork by comparing roots over a channel the
  log cannot partition
  ([draft](https://datatracker.ietf.org/doc/draft-ietf-keytrans-protocol/)).
- **Certificate Transparency witnesses** cosign a log checkpoint only after
  checking a consistency proof against what they saw before
  ([C2SP tlog-witness](https://github.com/C2SP/C2SP/blob/main/tlog-witness.md),
  [RFC 9162](https://www.rfc-editor.org/rfc/rfc9162)).

A log does not remove the first-binding rule. It makes the rule checkable, so
dmsg discovery cannot quietly show a different first binding to different
peers.

### Migration and recovery

- **BIP-360** is now Pay-to-Merkle-Root, still a draft. It removes the key path
  spend to stop long-exposure attacks and adds no PQ signature scheme
  ([BIP](https://github.com/bitcoin/bips/blob/master/bip-0360.mediawiki)).
  Like our Phase 1, it hides the key behind a hash before the attack exists.
- **Ethereum.** Buterin's emergency fork would let a user prove with a STARK
  that they know the hash preimage their key was derived from, then move to PQ
  validation code
  ([ethresear.ch](https://ethresear.ch/t/how-to-hard-fork-to-save-most-users-funds-in-a-quantum-emergency/18901)).
  It works only for keys derived from a secret that was never published.
  Skywire keys are random, so this does not apply as is.
- **KERI pre-rotation.** Each key event commits to the digest of the next key,
  which is revealed only when used, so the commitment stays safe after a
  quantum computer exists ([paper](https://arxiv.org/abs/1907.02143),
  [spec](https://trustoverip.org/wp-content/uploads/KERI-V1.1-2026-01-21.pdf)).
  This is the closest answer to recovering a lost PQ key under a first-binding
  rule.

### Identity keys still classical

- **Signal PQXDH** says plainly that "authentication in PQXDH is not
  quantum-secure" and that PQ deniable mutual authentication is open research
  ([spec](https://signal.org/docs/specifications/pqxdh/)). SPQR, announced
  2025-10-02, adds a PQ ratchet to secrecy and does not discuss identity keys
  ([blog](https://signal.org/blog/spqr/)).
- **Apple iMessage PQ3** keeps sender authentication on ECDSA P-256 because it
  "can't be attacked retroactively", and Apple will "continue to assess the
  need" for PQ authentication
  ([blog](https://security.apple.com/blog/imessage-pq3/)).

Both chose to wait on identity. Our case differs because the key is the address
and cannot be changed later, which is why Phase 1 is time sensitive.

### Urgency

On 2026-12-02 the NSA told national security system owners to "immediately
accelerate" the move to PQ cryptography, after "Frontier SI companies" disclosed
"recent discoveries that impact the security of some cryptographic systems
currently in use"
([reprint](https://soldiersystems.net/2026/12/04/nsa-advises-immediate-transition-to-post-quantum-cryptography-to-protect-national-security-systems/),
[NSA](https://www.nsa.gov/Press-Room/Press-Releases-Statements/Press-Release-View/Article/4662430/nsa-advises-immediate-transition-to-post-quantum-cryptography-to-protect-nation/)).
A joint statement said the advances "do not present an immediate and
widespread threat", and no algorithm was named
([Breaking Defense](https://breakingdefense.com/2026/12/nsa-urges-immediate-shift-to-post-quantum-encryption-for-national-security-systems/)).
This shortens the window for Phase 1. It also argues for keeping every step
hybrid, since nothing says which family the findings touch.

## 9. Recommendations from prior art

1. **Ship Phase 1 soon.** The NSA advisory shortens the time in which a
   binding can still be trusted.
2. **Phase 2 proof: static ML-KEM-768.** In the design, §4 and §5. PQ-Noise, KEMTLS and Rosenpass all
   authenticate with a static KEM. In transports where both keys are known from
   discovery this is pqKK and adds no round trip. Generate the key from a seed,
   never import an expanded key, and hash the encapsulation key and ciphertext
   into the transcript.
3. **Standalone host first contact.** In the design, §4. A client that holds only the ID cannot
   encapsulate to the host until it receives the host's keys, so the first
   connection needs one extra message (as in pqXX) or an ML-DSA transcript
   signature. Later connections use the cached keys.
4. **Commit to a recovery key in the Phase 1 binding.** In the design, §5. Include the digest of an
   SLH-DSA public key, as KERI pre-rotation does. Its seed lives in the config,
   so a node that loses its PQ seeds but keeps that seed rebinds by itself.
   A hash-based key also survives a break of the lattice schemes. This answers
   the recovery question in §7 for 33 bytes per binding.
5. **Witness bindings.** In the design, §5, as a follow-up to Phase 1. Put first bindings in an append-only log with a
   checkpoint cosigned by transport discovery and other witnesses, and have
   visors compare checkpoints. This answers the "only witness" question in §7.
6. **Version the ID.** In the design, §3. Hash a domain label and a key type byte with the keys,
   as libp2p and Tor do, so a later key type does not need a new address form.
7. **Phase 3 format.** Copy the RFC 10073 construction with a skywire label,
   since secp256k1 has no registered pairing. Tor's proposal 355 assumes
   ML-DSA-65 and notes ML-DSA-44 may be enough when a key's lifetime is short.
   That suggests ML-DSA-65 for long-lived bindings and ML-DSA-44 for records
   re-signed every few minutes.
8. **No PSK layer.** WireGuard's PSK advice covers secrecy, which the ML-KEM
   hybrid already gives us, and a static PSK per pair does not scale to an
   open mesh. It does not change Phase 2.
