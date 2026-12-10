# Post-Quantum Identity

Status: **proposal.** Nothing here is implemented. Companion to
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
| secp256k1 (today) | 33 B | 53 | 64 B |
| ML-DSA-44 | 1312 B | 2100 | 2420 B |
| ML-DSA-65 | 1952 B | 3124 | 3309 B |
| Falcon-512 (FN-DSA, not final) | 897 B | 1436 | about 666 B |
| SLH-DSA-128s | 32 B | 52 | 7856 B |
| SHA-256 of the keys | 32 B | 52 | none |

SLH-DSA fits, but its signatures are large and slow to make. The lattice
schemes cannot be an address.

## 3. Design: the address is a hash of the keys

A node holds two keys, its secp256k1 key and a post-quantum key. Its ID is

```
ID = SHA-256( secp256k1 public key || PQ public key )
```

which is 32 bytes: 52 base32 characters or 64 hex characters. A Skycoin address
is built the same way, as a hash of a public key.

- The full keys travel with the ID: in the handshake, in discovery, or from a
  local cache. A receiver hashes them and refuses them if the hash does not
  match.
- Impersonating an ID needs keys that hash to it, a second preimage. Even with
  Grover's algorithm that is about 2^128 work.
- An old key (66 hex characters, starting `02` or `03`) and a new ID (64 hex
  characters) are told apart by length, so both forms can be accepted during a
  migration.

### The PQ key must be independent

The PQ key must come from its own random seed. It must **not** be derived from
the secp256k1 secret key. [pq-signatures-mldsa.md](pq-signatures-mldsa.md) §7
proposes `HKDF(existing SK, "skywire-mldsa-v1")`. That is fine for signatures
alone, but it gives no identity protection: anyone who recovers the secp256k1
secret key with a quantum computer can derive the PQ key as well. The cost is a
second secret to back up, kept next to the existing key file.

## 4. Example: the standalone pty host

Today a client dials `<pk>@<ip>:<port>`. The host uses Noise XK
(`pkg/pty/cli_tcp.go`, `dialNoiseTCP`), which needs the host's key before the
first message. Nothing on the wire gives out that key, so the user brings it.

With IDs the user brings `<id>@<ip>:<port>` instead.

1. The host sends its full keys inside the encrypted handshake.
2. The client hashes them, refuses the session unless the hash equals `<id>`,
   and caches the keys. Later connections use the cached keys and the shorter
   handshake.
3. The host proves it holds both keys. The secp256k1 proof stays as it is. The
   post-quantum proof is either a static ML-KEM key that the client
   encapsulates to (as in KEMTLS and PQ-Noise), or an ML-DSA signature over the
   handshake transcript.
4. The client sends its own keys the same way. The host hashes them and checks
   the result against its whitelist of IDs.

If the client sends the ID it wants before the handshake, one `ip:port` can
serve several identities, as TLS SNI does. That is left for later.

## 5. Phases

### Phase 1: bind a PQ key to each existing key

Each node generates a PQ key pair and signs a binding of the PQ public key
with its secp256k1 key. The binding goes in the node's dmsg discovery entry,
and in the handshake for hosts that have no discovery.

Discovery and peers keep the **first binding seen** for a key and refuse to
replace it. A binding published before a quantum computer exists cannot be
overwritten later, even by someone who has recovered the secp256k1 secret key.

This is the only time-sensitive step. A binding published after a quantum
computer exists cannot be trusted. Every binding published before then can be.
It costs one key file, one field in the discovery entry and one CLI command.

### Phase 2: a post-quantum proof in every handshake

Add the post-quantum proof of §4 step 3 to the 12 handshake files, next to
the secp256k1 proof. A peer must prove both the secp256k1 key and the PQ key
bound to it in Phase 1.

Roll it out as the ML-KEM hybrid was: offer it first, then require it from a
cutoff version gated on the fleet census (`skywire cli svc tpd versions`).

Addresses, names, whitelists and configs do not change. This gives most of the
protection. Its limit is that it rests on the bindings recorded in Phase 1, so
a node that never published one is not covered.

### Phase 3: hybrid signatures on signed records

Records that control the network are signed with both keys. Use the tiers in
[pq-signatures-mldsa.md](pq-signatures-mldsa.md) §4 and start with `httpauth`,
dmsg discovery and transport discovery. An ML-DSA-65 signature is 3309 B
against 64 B today, so these records grow to a few KB each.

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

- ML-KEM static keys or ML-DSA transcript signatures for the handshake proof.
  ML-KEM is smaller and matches the existing hybrid. ML-DSA also serves
  Phase 3.
- Where the first-binding record lives: dmsg discovery alone, or also signed
  into transport discovery so one service is not the only witness.
- Whether the discovery entry schema can carry the binding without breaking
  older parsers. [pq-signatures-mldsa.md](pq-signatures-mldsa.md) §8 asks the
  same question.
- How a node that loses its PQ secret recovers. Under the first-binding rule it
  cannot rebind, so this needs an answer before Phase 1 ships.
