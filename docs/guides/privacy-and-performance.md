# Tuning Skywire for privacy or performance

Skywire is built on cryptographic identity: every visor is a public key, and
every connection between visors is an encrypted transport to that key — there is
no plaintext traffic. On top of transports, the **routing layer** carries your
application traffic as source-routed, per-hop-forwarded packets. That routing
layer is where you choose *where on the privacy ↔ performance spectrum you want
to sit* — and it is almost entirely a matter of configuration.

This guide explains the levers and gives concrete recipes for three points on
that spectrum: **maximum performance** (the default), **balanced**, and
**maximum privacy**.

!!! note "Defaults favor performance"
    Out of the box a visor is tuned for throughput and low latency, and to be a
    useful, rewards-eligible member of the network. Everything below is opt-in
    hardening for operators who want to trade some performance for privacy.

## The three kinds of privacy

It helps to separate what you are actually trying to protect:

| Dimension | The concern | Where it's addressed |
|---|---|---|
| **Data privacy** | Can anyone read my traffic? | Always encrypted (Noise, post-quantum-hardened); some transport types are double-encrypted. Nothing to configure. |
| **IP privacy** | Which keys learn my machine's IP address? | Which visors you make transports to / accept transports from, and whether you register in the address resolver. |
| **Metadata privacy** | Can an observer correlate *who is talking to whom / traffic patterns*? | Hop count, multiplexed & rotating routes, exit-node choice. |

Most operators only care about **performance**. IP and metadata privacy are
niche but real use cases, and Skywire supports pushing them hard.

## Data privacy — already handled

Every transport carries a Noise-XK session (mutually authenticated by public
key) with an **ML-KEM post-quantum hybrid** handshake. Several transport types
are additionally **double-encrypted** — the Noise session rides on top of an
already-encrypted transport (QUIC/TLS bound to the static key, WebTransport, or
WebRTC/DTLS):

| Encryption | Transport types |
|---|---|
| Single (Noise over plaintext base) | `stcpr`, `sudph`, `stcp`, `swsr` (native ws) |
| Double (Noise + transport TLS/DTLS) | `squicr`, `swtr` (WebTransport), `webrtc`, `swsr` from a browser (wss) |
| Relay (end-to-end Noise via a dmsg server) | `dmsg` |

You do not configure this — it is on for all traffic. You *can* prefer
double-encrypted carriers with `transport_preference` (below).

## The levers

All of these live in the visor config. Set one with `sudo skywire autoconfig` and
its flag, or edit `/etc/skywire.conf` and run `sudo skywire autoconfig`, or with `skywire cli config set <path>=<value>` on a
running visor, which also saves it to skywire.conf where it has a variable. Do
not edit the generated json by hand: the next autoconfig rebuilds it.

### Being reachable — `public_autoconnect`, `--public`, `ar_transport_limit`

- **`--public`** registers the visor in the public-visor service discovery so
  others autoconnect *to* it. A public visor advertises reachability.
- **`public_autoconnect`** (default `true`) runs the periodic loop that builds
  transports to public visors — the mesh backbone. Disabling it (`autoconfig
  --disable-public-autoconn`) makes the visor connect only to peers *you* set up.
- **`ar_transport_limit`** controls the **address-resolver (AR) entry** — the
  record that lets an arbitrary visor resolve your PK to an address and dial you:
    - `0` or any positive value (default `0`): stay registered, reachable inbound.
      Only the sign matters; a positive value does not deregister after N transports.
    - `N < 0`: **never register with the AR at all** — no one can look up your
      address, so no one can initiate a transport to you (and thus learn your IP)
      unless *you* dialed them first.

!!! warning "Rewards"
    A visor with public autoconnect disabled is **not rewards-eligible**. Max-privacy
    setups are deliberately outside the rewards model.

### What transports the visor will create — `no_direct_transports`, `transport_create_deny`, `persistent_transports`

- **`persistent_transports`** — a list of `{pk, type}` the visor always maintains
  (recreated across restarts). This is how you say *"only ever connect to these
  specific, trusted visors."*
- **`no_direct_transports`** (bool) — never create a **direct peer-to-peer**
  transport (`stcpr`/`sudph`/`squicr`/`swsr`/`swtr`/`webrtc`); dmsg (a relay, not
  direct p2p) is still allowed. A direct transport reveals your IP to the peer;
  disabling direct creation means you reach others only over the mesh / dmsg.
- **With `no_direct_transports: true` and `ar_transport_limit` below 0 together**,
  the visor hides its address. It also refuses direct transports that others
  open, does not answer WebRTC offers, and does not ask STUN servers for its
  address.
- **`transport_create_deny`** — advanced per-type deny list (may include `dmsg`),
  for forcing a pure-direct or fully-offline posture (mainly for testing).

### Which dmsg servers it uses: `dmsg.servers_only`

Every dmsg server a visor connects to sees its IP address. By default the visor
takes its servers from the dmsg discovery, and connects to more of them when a
peer is only reachable there. `DMSGSERVERS` in skywire.conf replaces that with
your own list, and the visor then connects to no other dmsg server:

```
DMSGSERVERS=('<server-pk>@<ip:port>' '<server-pk>@<ip:port>')
```

A peer on another server is reached through the listed ones, which works while
they are linked to the rest of the dmsg servers. Config generation uses the
built-in deployment settings and fetches nothing. In the json this is
`dmsg.servers` with `dmsg.servers_only: true`.

### How routes are built — `min_hops`, multiplexing, rotation

- **`min_hops`** (visor-wide): `0` turns routing off. Apps then connect only
  over a direct transport, or over dmsg where they can use it, so it is not a
  privacy setting. `1` allows a direct 1-hop
  route when a transport exists. `2` or more **forces every route through at
  least N-1 visors in between**, so with `2` no route is direct and with `3` no
  visor in between touches both ends.
- **Multiplexed routes** (`--tunnels N` on `proxy start`, `--routes N` on `skynet start`): split a flow across
  N disjoint routes. No single route carries the whole conversation, which is
  both a **throughput** win and a **metadata** win. This is the single best
  "both worlds" setting.
- **Route rotation** (via routing policy): periodically drop and re-establish
  muxed legs across the eligible-peer set, so even the *set* of intermediates a
  flow uses changes over time — strong metadata protection.
- **Asymmetric forward/reverse** (`--forward-*` / `--reverse-*`, per-dial): the
  forward and reverse directions can use *different* routes — e.g. a single
  direct forward leg for the request with a 4-way multiplexed multihop reverse
  for a bulk download. Supported per-dial; not applied automatically (see
  [notes](#a-note-on-asymmetric-routing)).

### Which carriers to prefer: `transport_preference`

Order the transport types the route-finder and dialer prefer, e.g. to favor
double-encrypted `squicr`/`swtr`, or to avoid a family your network blocks. The
default is `stcpr`, `squicr`, `sudph`, `stcp`, `swtr`, `swsr`, `webrtc`, `dmsg`.

## Recipes

### Maximum performance (default)

Nothing to do. Public autoconnect is on, `min_hops` is 1 (direct where
possible), all carrier families are available, and the proxy client opens 2
tunnels. For heavy flows, use more:

```
skywire cli proxy start --pk <server-pk> --tunnels 4   # 4 independent tunnels
skywire cli vpn start   --pk <server-pk>
skywire cli proxy mux auto balanced -n vpn-client      # more routes for the VPN
```

Multiplexing gives you more throughput *and* better metadata privacy at once —
recommended for most people who want a little of both.

### Balanced

Keep autoconnect/rewards, but push metadata privacy with multihop multiplexed,
rotating routes for sensitive apps:

```
skywire cli proxy start --pk <exit-pk> --tunnels 4 --min-hops 2
```

Add a routing policy with rotation for periodic leg turnover, for example
`--routing-policy preset:rotating-bw`. [multipath.md](multipath.md#routing-policies)
shows how to choose one.

### Maximum privacy

The goal: **no one learns your IP, and no observer can correlate your traffic.**
Combine the levers:

1. **Only connect to trusted visors.** Pin them in `persistent_transports` and
   set `no_direct_transports: true` so the visor never dials a direct p2p
   transport to anyone else. The only visors that ever learn your IP are the
   trusted ones you chose.
2. **Be invisible inbound.** Do **not** run `--public`, and set
   `ar_transport_limit: -1` so you never register in the address resolver — no
   one can resolve your PK to an address, so no one can initiate a transport to
   you and learn your IP.
3. **Connect only to dmsg servers you trust.** List them in `DMSGSERVERS`. They relay to
   the deployment's other dmsg servers, so those see the address of your server and
   not yours.
4. **Route with depth + spread + rotation.** For any app traffic, use
   `--min-hops 4` (or 5) with `--tunnels 4` and a rotating routing policy, so the
   full traffic is never on one path and the path set changes over time —
   making traffic correlation much harder.
5. **Rotate exits.** When using a skysocks exit for clearnet, change the exit
   node intermittently.

!!! danger "This is deliberately off the beaten path"
    A max-privacy visor is not public, not rewards-eligible, and slower. It only
    works if the trusted peers you pin are actually up and reachable. Verify your
    connectivity (`skywire cli tp`, `skywire cli route`) after locking it
    down.

### Hosting a hidden service

A hidden service is a site or other TCP service that people reach by public key,
without learning the IP address of the machine that hosts it. The rule is that
the host connects only to machines you trust.

**Without a visor.** This is the smallest setup. One process serves a local port
under its own key, through one dmsg server that you choose:

```
skywire dmsg web srv -S <server-pk>@<ip:port> -s <secret-key> -p 8080 -d 80
```

It opens no transports and has no entry in the dmsg discovery. Visitors open
`dmsg://<service-pk>:80`. They find it while your server is linked to the dmsg
servers they use. If that server is down, so is the service. Other local users
can read the secret key from the process list, so run it on a machine of its own.

**With a visor.** Put this in skywire.conf and run `skywire autoconfig`:

```
DISABLEPUBLICAUTOCONN=true
ARTRANSPORTLIMIT=-1
NODIRECTTRANSPORTS=true
PROXYSERVER=false
VPNSERVER=false
DMSGSERVERS=('<server-pk>@<ip:port>' '<server-pk>@<ip:port>')
```

Leave `VISORISPUBLIC`, `DISPLAYNODEIP` and `REWARDSKYADDR` unset: the first two
publish the visor or its address, and the reward survey contains the IP address.
Then publish the service:

```
skywire cli serve add 80 --to 127.0.0.1:8080
```

The listed dmsg servers are the trusted ingress. Use more than one, run by
different people if you can. Anyone can see in the dmsg discovery which servers
the visor uses, and those servers know its IP address.

For either setup:

- Use a new key. An old one may already be linked to an IP address.
- Let the service listen on 127.0.0.1 only. Remove version numbers, names and
  certificates that also appear on a public address.
- Allow outgoing connections only to your dmsg servers in the firewall. Other
  programs on the machine, such as an updater or the web application itself, make
  their own connections, and Skywire does not control those.

!!! warning "No guarantee"
    This hides the IP address from visitors. It does not hide it from the dmsg
    servers you chose or from someone who can watch the network at both ends. If
    your safety depends on staying hidden, do not rely on it.

### Beyond the visor: anonymizing the dmsg client itself

The strongest posture treats even the visor's own dmsg control connection as
something to anonymize. A dmsg client can be pointed at a dmsg server *through a
visor's skysocks-client* — so the dmsg server sees the skysocks exit's IP, not
the client's. The exit can also be rotated intermittently. This is the logical
end state of the recipe above and is an active area of work.

With a deep (4 to 5 hops), multiplexed, rotating route over transports that many
users share, correlating traffic back to the origin is very hard for anyone who
sees only part of the network. The route setup node builds the route, so the
visors in the middle do not learn who asked for it. That makes the setup node a
trusted service, since it knows the full route. As with other low-latency
networks, this does not protect against someone who can watch both ends.

## A note on asymmetric routing

Skywire's route groups already support **different forward and reverse routes**
(`ForwardMinHops`/`ReverseMinHops`, `ForwardMuxRoutes`/`ReverseMuxRoutes`), and
the data plane handles the two directions having different leg counts. This is
exposed per-dial today but is **not chosen automatically** — a dial uses the same
shape both ways unless you ask otherwise. Whether the visor *should*
automatically pick an asymmetric shape (e.g. a light direct forward leg for
requests + a fat multiplexed reverse for downloads) is an open design question;
for now it is a manual/policy tuning lever.

## Feature status

Most levers here are established and shipping:

- ✅ `public_autoconnect` / `--public`, `ar_transport_limit`, `min_hops`,
  `persistent_transports`, `transport_preference`, `proxy start --tunnels` and
  `skynet start --routes`, `--min-hops`, `no_direct_transports` /
  `transport_create_deny`, routing policy with rotation.
- 🧪 **Hiding the address** (`DMSGSERVERS` with the settings above) has been tested with a
  public dmsg server, not with an unlisted one. **dmsg-client-over-skysocks**
  egress is partially implemented. Treat both as advanced and verify
  behavior before relying on them for a threat model.

!!! info "Config vs. flags"
    `min_hops`, `ar_transport_limit`, `no_direct_transports` and `servers_only` are the
    skywire.conf variables `MINHOPS`, `ARTRANSPORTLIMIT`,
    `NODIRECTTRANSPORTS` and `DMSGSERVERS`. `transport_preference` and `persistent_transports` are
    set on a running visor (`cli config set routing.transport_preference=...` and
    `persistent_transports=...`, or the dashboard) and kept when the config is regenerated.
    `transport_create_deny` has no variable. `cli config set
    transport.transport_create_deny=...` sets it, but the next regenerate drops it.

## See also

- [manual-routing.md](manual-routing.md) — building routes by hand
- [routing_policy_rfc.md](../routing_policy_rfc.md) — the per-dial routing-policy DSL (rotation, min-hops, distribution)
- [socks5.md](socks5.md) / [vpn.md](vpn.md) — the client apps whose flags carry the per-dial tuning
