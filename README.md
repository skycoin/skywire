[![Test](https://github.com/skycoin/skywire/actions/workflows/test.yml/badge.svg?branch=develop&event=push)](https://github.com/skycoin/skywire/actions/workflows/test.yml?query=branch%3Adevelop+event%3Apush)
[![Deploy](https://github.com/skycoin/skywire/actions/workflows/deploy.yml/badge.svg?branch=develop&event=push)](https://github.com/skycoin/skywire/actions/workflows/deploy.yml?query=branch%3Adevelop)
[![GitHub release](https://img.shields.io/github/release/skycoin/skywire.svg)](https://github.com/skycoin/skywire/releases/)
[![skywire](https://img.shields.io/aur/version/skywire?color=1793d1&label=skywire&logo=arch-linux)](https://aur.archlinux.org/packages/skywire/)
[![skywire-bin](https://img.shields.io/aur/version/skywire-bin?color=1793d1&label=skywire-bin&logo=arch-linux)](https://aur.archlinux.org/packages/skywire-bin/)
[![OpenSSF Scorecard](https://api.securityscorecards.dev/projects/github.com/skycoin/skywire/badge)](https://api.securityscorecards.dev/projects/github.com/skycoin/skywire)
[![go.mod](https://img.shields.io/github/go-mod/go-version/skycoin/skywire.svg)](https://github.com/skycoin/skywire)
[![Telegram](https://img.shields.io/badge/Join-Telegram-blue?&logo=data:image/svg%2bxml;base64,PHN2ZyBlbmFibGUtYmFja2dyb3VuZD0ibmV3IDAgMCAyNCAyNCIgaGVpZ2h0PSI1MTIiIHZpZXdCb3g9IjAgMCAyNCAyNCIgd2lkdGg9IjUxMiIgeG1sbnM9Imh0dHA6Ly93d3cudzMub3JnLzIwMDAvc3ZnIj48cGF0aCBkPSJtOS40MTcgMTUuMTgxLS4zOTcgNS41ODRjLjU2OCAwIC44MTQtLjI0NCAxLjEwOS0uNTM3bDIuNjYzLTIuNTQ1IDUuNTE4IDQuMDQxYzEuMDEyLjU2NCAxLjcyNS4yNjcgMS45OTgtLjkzMWwzLjYyMi0xNi45NzIuMDAxLS4wMDFjLjMyMS0xLjQ5Ni0uNTQxLTIuMDgxLTEuNTI3LTEuNzE0bC0yMS4yOSA4LjE1MWMtMS40NTMuNTY0LTEuNDMxIDEuMzc0LS4yNDcgMS43NDFsNS40NDMgMS42OTMgMTIuNjQzLTcuOTExYy41OTUtLjM5NCAxLjEzNi0uMTc2LjY5MS4yMTh6IiBmaWxsPSIjMDM5YmU1Ii8+PC9zdmc+)](https://t.me/skywire)

**PLEASE ALWAYS USE THE [DEVELOP BRANCH](https://github.com/skycoin/skywire/tree/develop)**

# Skywire

Skywire is a fully open-source, privacy-focused suite of networking
tools developed by Skycoin. Every peer is addressed by its public key,
and all traffic between visors is end-to-end encrypted. The public
Skywire Network lets this software be developed and tested in
real-world conditions, with
[daily rewards in Skycoin](rewards/mainnet_rules.md) ($SKY) distributed
to eligible participants.

Contents:
[Quick start](#quick-start) ·
[Which Skywire](#which-skywire-to-run) ·
[Features](#features) ·
[Why Skywire](#why-skywire) ·
[Comparison](#how-skywire-compares) ·
[Borrowed ideas](#ideas-borrowed-and-adapted) ·
[Architecture](#architecture) ·
[Rewards](#skywire-rewards) ·
[Documentation](#documentation) ·
[Resource usage](#resource-usage) ·
[Dependencies](#dependencies)

## Quick start

| System | How |
|---|---|
| Debian, Ubuntu, Raspberry Pi OS | the [apt repository](https://deb.skywire.skycoin.com/) |
| Arch Linux | `yay -S skywire-bin` |
| macOS | the `.pkg` from the [releases](https://github.com/skycoin/skywire/releases/latest) |
| Windows | the `.msi` from the [releases](https://github.com/skycoin/skywire/releases/latest) |
| Android | the `.apk` from the [releases](https://github.com/skycoin/skywire/releases/latest) |
| Any browser, nothing to install | [skywire.dev](https://skywire.dev) |

[install.md](docs/guides/install.md) has the details, and also covers
Docker, Nix, plain binaries and source builds. The
[install command generator](docs/guides/install-generator.md) writes the
command for your system and settings.

The packages for Linux, macOS and Windows run `skywire autoconfig`, which
writes the config from the settings in `skywire.conf`. An update keeps the
visor's key and those settings.

With Go installed, a visor also runs straight from source. The bundled apps
(vpn, skysocks, skychat and others) run inside the visor process.

```
go run github.com/skycoin/skywire@develop cli config gen -r
go run github.com/skycoin/skywire@develop visor
```

Set the reward account and read the state of the running visor:

```
skywire cli reward <account-xpub>
skywire cli visor state
```

Next steps are [visor.md](docs/guides/visor.md) and
[configuration.md](docs/guides/configuration.md).

## Which Skywire to run

The same visor runs as a native program, [in a browser tab](https://skywire.dev)
with nothing to install, and in [Skywire Mobile](android/README.md) on Android. They share
one network but not every capability. A browser visor can borrow its
computer's sockets through the [host bridge](docs/guides/host-bridge.md), a small
program it hands out itself. The bridge is only for the browser (wasm) visor.
Native and Android visors already have their computer's sockets.

| | Native | Browser tab | Browser tab + host bridge | Android |
|---|:-:|:-:|:-:|:-:|
| Dial out | every transport | WebSocket, WebTransport, WebRTC, dmsg ¹ | adds stcpr and sudph | every transport |
| Accept inbound links (public visor) | ✓ | WebRTC only | stcpr and sudph on the computer's ports ² | partial ³ |
| Exit for others (VPN, SOCKS5) | ✓ | ✗ | ✗ | ✗ |
| VPN client | system wide | the tab only ⁴ | the tab only | system wide |
| SOCKS5 proxy client | ✓ | in the tab | also for programs on the computer | ✓ |
| Open `.dmsg` and `.skynet` names | every program ⁵ | in the desk browser | also for programs on the computer | every app ⁶ |
| Host a site, forward a port | ✓ | on the tab's virtual loopback | also on the computer's ports | ✗ |
| Chat, voice calls, mail | ✓ | ✓ | ✓ | ✓ |
| Remote shell and file mount (pty) | ✓ | ✓ ⁷ | ✓ ⁷ | ✗ |
| Dashboard | ✓ | ✓ | ✓ | native screens |
| Desk (browser desktop) | ✓ | ✓ | ✓ | ✗ |
| Skycoin wallet | ✓ | ✓ | ✓ | ✓ |
| Runs in the background | ✓ | while the tab is open | while the tab is open | ✓ |
| Rewards | ✓ | ✗ ⁸ | ✗ ⁸ | not yet ⁹ |

¹ A browser cannot open raw TCP or UDP sockets.

² Behind a home router, inbound links also need the port forwarded on the router.

³ Carrier NAT blocks most inbound links, and public autoconnect is off by default to save battery and data.

⁴ A network stack inside the tab, for the tab's own pages.

⁵ Through the [resolving proxy](docs/guides/resolving-proxy.md), or with
[SkyDNS](docs/guides/resolving-proxy.md#skydns-no-proxy-at-all) for every program with no proxy setting. SkyDNS is on by default on Linux with systemd-resolved.

⁶ SkyDNS resolves them, inside the VPN tunnel or on its own.

⁷ The tab hosts a websh shell and its own files, not the computer's.

⁸ The reward calculation leaves out the `wasm` architecture.

⁹ The app does not generate the survey or set a reward address yet.

The Android column is Skywire Mobile, the app in the releases. A second app
puts the whole `skywire` command, with its terminal and visor, in one window
on Android. It is built from source with `make android-sh-apk`.

### Try it

The project's own status page is served by a visor, over the mesh only. With
the [resolving proxy](docs/guides/resolving-proxy.md) or SkyDNS set up, open

- `http://status.skywire.dev.aka2cawifaqoqejwrsgqfdhrdmnjqucdw4tldpg3r7hitmttqszmw.skynet/`, a site behind that visor's Caddy
- `http://aka2cawifaqoqejwrsgqfdhrdmnjqucdw4tldpg3r7hitmttqszmw.skynet:8092/`, the same page on a forwarded port
- `http://rewards.dmsg/`, the reward system by its alias, through the proxy only

The long label is the visor's public key in base32 (`skywire cli pk dnslabel
<pk>`). The hex key works too over the proxy, but SkyDNS and HTTPS in a
browser need the base32 form. `.dmsg` in place of `.skynet` reaches the same
visor over dmsg. [mesh-addresses.md](docs/guides/mesh-addresses.md) explains
every form, and [publish-a-site.md](docs/guides/publish-a-site.md) covers the
other side.

The browser visor opens the same addresses from a link, such as
[skywire.dev/?skynet=status.skywire.dev.aka2cawifaqoqejwrsgqfdhrdmnjqucdw4tldpg3r7hitmttqszmw.skynet&kiosk=1](https://skywire.dev/?skynet=status.skywire.dev.aka2cawifaqoqejwrsgqfdhrdmnjqucdw4tldpg3r7hitmttqszmw.skynet&kiosk=1)
or [skywire.dev/?dmsg=rewards.dmsg](https://skywire.dev/?dmsg=rewards.dmsg). `&kiosk=1` maximizes the window.

## Features

* **Skywire is encrypted UDP and TCP.** The Noise Protocol
  (ChaCha20-Poly1305) encrypts every byte between visors. There is no
  plaintext mode, no opt-in TLS layer and no certificate authority.
  Encryption is a property of the network, not a feature to turn on.
  TCP services and UDP datagrams both travel end to end over the
  encrypted overlay.

* **The public key is the address.** A peer dials a 33-byte public
  key, and the Noise handshake proves that the remote side holds the
  matching private key. Because the name *is* the key, a visor needs
  no naming authority and no certificate to authenticate a peer. This
  holds for every operation, including transports, routes, app
  connections, the CLI and the hypervisor.

* **DMSG is the anonymous relay layer.** Both clients connect *out*
  to a DMSG server. Neither side needs an open port, and neither
  client learns the other's IP address. The server passes the
  encrypted stream between them and cannot read it. DMSG is always
  on, so any public key can reach any other, and Skywire's discovery
  and control services run on top of it.

* **Skynet routes traffic peer to peer, over one hop or many.**
  Routes carry Noise-encrypted packets end to end across one or more
  direct transports. A visor in the middle of a route sees only its
  two neighbors, never the route's source or destination. A visor
  gets its paths from the route finder service or computes them from
  the transport discovery graph. For a two-hop route it can also use
  the destination's own transport list, which the destination returns
  to a query that a route setup node signed. Multi-route mux is
  optional. It runs several whole routes at once, reorders and
  retransmits packets across them, and sends each packet on the route
  that should deliver it first.

* **Skynet and DMSG port forwarding and reverse proxy.** A visor can
  publish a local TCP service at its public key, or forward a remote
  `pubkey:port` to a local port. Both directions work over Skynet
  routes or a DMSG relay. A whitelist of public keys controls access,
  and a visor can run several named instances.

* **A resolving SOCKS5 proxy and a mail bridge connect existing
  software to the overlay.** The embedded `skynetweb` and `dmsgweb`
  SOCKS5 resolvers let a browser open `<pk>.skynet` and `<pk>.dmsg`
  URLs. `skymail-bridge` lets a standard SMTP sender deliver mail to
  a Skywire mailbox.

* **Remote monitoring and management run over the same
  key-authenticated transport.**
  - `skywire cli pty` opens an interactive shell (`shell`, `start`)
    or runs one command (`exec`) on a remote visor, like SSH.
  - `skywire cli scp` and `skywire cli rsync` copy files and folders
    to and from a remote visor, and `skywire cli pty fs mount` mounts its
    files.
  - `skywire cli gotop --remote <pk>` shows a remote visor's CPU,
    memory and temperature in the terminal over DMSG.
  - The hypervisor browser UI manages a group of visors from a
    browser. `skywire cli visor --via dmsg://<pk>` does the same from a
    terminal.

  The remote visor needs no public IP address, no SSH keys and no
  jump host.

* **The visor runs and manages its applications.** The bundled
  applications are a VPN client and server, a SOCKS5 proxy client and
  server (skysocks and skysocks-client), and skychat, a messenger
  with stored history (CXO and bbolt) and groups. The visor starts
  and stops them and registers them in service discovery.

* **Custom, private, and multi-deployment networks.** The whole
  service stack (transport discovery, route finder, service
  discovery, address resolver, DMSG discovery) is reproducible by a
  third party via
  [skywire-deployment](https://github.com/skycoin/skywire-deployment).
  Private Skywire networks can run on independent infrastructure,
  or additional deployments can layer on top of the public one for
  segmented or air-gapped environments. A hypervisor-embedded DMSG
  server keeps a private network running with no public deployment
  dependency after bootstrap. Visors follow their deployment's
  service keys from its config service's signed feed, so a
  deployment can change them without a release.

## Why Skywire

The Internet's security stack is a thirty-year pile of patches over a
network that was designed without any. TCP/IP assumed a trusted
backbone. SMTP, DNS and HTTP sent everything in plaintext. Each later
fix adds confidentiality, identity or authenticity to a layer that
lacks it, through one more layer that knows little about the layers
above and below. These fixes include TLS, X.509, certificate
authorities, DNSSEC, DKIM, SPF, DMARC, HSTS and Certificate
Transparency logs. Attackers compromise certificate authorities. DNS
hijacks break TLS, and BGP hijacks break DNS. The address, the
identity and the name live in three separate systems, and the browser
reconciles them on every page load.

Skywire starts from a different premise. **The address is the
cryptographic identity.** Almost everything else follows from that
one decision.

## How Skywire compares

Each column is defined in the legend under the tables. The first table
is about reaching peers and the second is about what you do with the
network. Footnotes apply to both.

### Reach

| | Key | No port | Hole punch | Multi-hop | Multi-path | IP |
|---|:-:|:-:|:-:|:-:|:-:|:-:|
| **Skywire** | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| [Tor](https://www.torproject.org/) | ✓ | ✓ | ✗ | ✓ | ✓ ² | ✗ |
| [I2P](https://geti2p.net/) | ✓ | ✓ | ✓ | ✓ | ✓ | ✗ |
| [Lokinet](https://lokinet.org/) | ✓ | ✓ | ✗ | ✓ | ✗ | ✓ |
| [cjdns](https://github.com/cjdelisle/cjdns) | ✓ | ✓ | ✗ | ✓ | ✗ | ✓ |
| [Yggdrasil](https://yggdrasil-network.github.io/) | ✓ | ✓ | ✗ | ✓ | ✗ | ✓ |
| [Reticulum](https://reticulum.network/) | ✓ | ✓ | ✗ | ✓ | ✗ | ✗ |
| [iroh](https://www.iroh.computer/) | ✓ | ✓ | ✓ | ✗ | ✗ ³ | ✗ |
| [libp2p](https://libp2p.io/) | ✓ | ✓ | ✓ | ✗ | ✗ | ✗ |
| [Tailscale](https://tailscale.com/) | ✗ | ✓ | ✓ | ✗ | ✗ | ✓ |
| [ZeroTier](https://www.zerotier.com/) | ✗ | ✓ | ✓ | ✗ | ✓ ⁶ | ✓ |
| [Nebula](https://github.com/slackhq/nebula) | ✗ | ✓ | ✓ | ✗ | ✗ | ✓ |
| [WireGuard](https://www.wireguard.com/) | ✗ | ✗ | ✗ | ✗ | ✗ | ✓ |

### Use

| | Exit | Serve | Browser | Private | No central | Rewards |
|---|:-:|:-:|:-:|:-:|:-:|:-:|
| **Skywire** | ✓ | ✓ | ✓ | ✓ | ✗ ¹ | ✓ |
| [Tor](https://www.torproject.org/) | ✓ | ✓ | ✗ | ✗ | ✗ | ✗ |
| [I2P](https://geti2p.net/) | ✓ | ✓ | ✗ | ✗ | ✓ | ✗ |
| [Lokinet](https://lokinet.org/) | ✓ | ✓ | ✗ | ✗ | ✓ | ✓ |
| [cjdns](https://github.com/cjdelisle/cjdns) | ✗ | ✓ | ✗ | ✓ | ✓ | ✗ |
| [Yggdrasil](https://yggdrasil-network.github.io/) | ✗ | ✓ | ✗ | ✓ | ✓ | ✗ |
| [Reticulum](https://reticulum.network/) | ✗ | ✓ | ✗ | ✓ | ✓ | ✗ |
| [iroh](https://www.iroh.computer/) | ✗ | ✓ | ✓ ⁴ | ✓ | ✓ | ✗ |
| [libp2p](https://libp2p.io/) | ✗ | ✓ | ✓ | ✓ | ✓ | ✗ |
| [Tailscale](https://tailscale.com/) | ✓ | ✗ | ✓ | ✓ ⁵ | ✗ | ✗ |
| [ZeroTier](https://www.zerotier.com/) | ✗ | ✗ | ✗ | ✓ | ✗ | ✗ |
| [Nebula](https://github.com/slackhq/nebula) | ✗ | ✗ | ✗ | ✓ | ✗ | ✗ |
| [WireGuard](https://www.wireguard.com/) | ✗ | ✗ | ✗ | ✓ | ✓ | ✗ |

- **Key** means that a node dials a peer by its public key, or by an address derived
  from it, not by an IP address that an operator assigned.
- **No port** means that a node behind NAT with no inbound port is still reachable.
- **Hole punch** means that two nodes behind NAT can open a direct link to each
  other, so no relay carries their traffic.
- **Multi-hop** means that other peers can forward traffic, so two nodes with no
  direct link still connect.
- **Multi-path** means that one connection's traffic travels over several paths at
  the same time.
- **IP** means that the network carries any IP traffic, as a VPN or a virtual
  interface.
- **Exit** means that a node can carry other nodes' traffic out to the internet as
  a built-in feature, with no hand-configured routing.
- **Serve** means that a node can publish a local service at its own key.
- **Browser** means that a node or client runs inside a web browser.
- **Private** means that you can run a fully separate network on your own
  infrastructure.
- **No central** means that the network runs with no discovery or coordination
  server that an operator runs.
- **Rewards** means that the network pays the people who run nodes.

¹ Each deployment runs discovery, route-finding and relay services,
but anyone can run a deployment.

² Conflux splits one stream over two circuits to the same exit.

³ iroh keeps standby paths behind a single active one.

⁴ iroh reaches a browser only through a relay, because browsers cannot send raw UDP.

⁵ This needs Headscale, a third-party coordination server.

⁶ ZeroTier bonds across a node's own network interfaces.

### Carriers

These tables show what each network's links run over. They count
relayed links (iroh's relays, Tailscale's DERP and ZeroTier's TCP
fallback) and Tor's bridge transports. **UDP** means a protocol of its
own over UDP, and **QUIC** has its own column. The second table covers
media other than IP.

| | TCP | UDP | QUIC | WebSocket | WebTransport | WebRTC |
|---|:-:|:-:|:-:|:-:|:-:|:-:|
| **Skywire** | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| [Tor](https://www.torproject.org/) | ✓ | ✗ | ✗ | ✓ | ✗ | ✓ |
| [I2P](https://geti2p.net/) | ✓ | ✓ | ✗ | ✗ | ✗ | ✗ |
| [Lokinet](https://lokinet.org/) | ✗ | ✓ | ✗ | ✗ | ✗ | ✗ |
| [cjdns](https://github.com/cjdelisle/cjdns) | ✗ | ✓ | ✗ | ✗ | ✗ | ✗ |
| [Yggdrasil](https://yggdrasil-network.github.io/) | ✓ | ✗ | ✓ | ✓ | ✗ | ✗ |
| [Reticulum](https://reticulum.network/) | ✓ | ✓ | ✗ | ✗ | ✗ | ✗ |
| [iroh](https://www.iroh.computer/) | ✗ | ✗ | ✓ | ✓ | ✗ | ✗ |
| [libp2p](https://libp2p.io/) | ✓ | ✗ | ✓ | ✓ | ✓ | ✓ |
| [Tailscale](https://tailscale.com/) | ✓ | ✓ | ✗ | ✓ | ✗ | ✗ |
| [ZeroTier](https://www.zerotier.com/) | ✓ | ✓ | ✗ | ✗ | ✗ | ✗ |
| [Nebula](https://github.com/slackhq/nebula) | ✗ | ✓ | ✗ | ✗ | ✗ | ✗ |
| [WireGuard](https://www.wireguard.com/) | ✗ | ✓ | ✗ | ✗ | ✗ | ✗ |

| | Raw Ethernet | Serial | Packet radio / LoRa |
|---|:-:|:-:|:-:|
| **Skywire** | ✗ | ✗ | ✗ |
| [Tor](https://www.torproject.org/) | ✗ | ✗ | ✗ |
| [I2P](https://geti2p.net/) | ✗ | ✗ | ✗ |
| [Lokinet](https://lokinet.org/) | ✗ | ✗ | ✗ |
| [cjdns](https://github.com/cjdelisle/cjdns) | ✓ | ✗ | ✗ |
| [Yggdrasil](https://yggdrasil-network.github.io/) | ✗ | ✗ | ✗ |
| [Reticulum](https://reticulum.network/) | ✗ | ✓ | ✓ |
| [iroh](https://www.iroh.computer/) | ✗ | ✗ | ✗ |
| [libp2p](https://libp2p.io/) | ✗ | ✗ | ✗ |
| [Tailscale](https://tailscale.com/) | ✗ | ✗ | ✗ |
| [ZeroTier](https://www.zerotier.com/) | ✗ | ✗ | ✗ |
| [Nebula](https://github.com/slackhq/nebula) | ✗ | ✗ | ✗ |
| [WireGuard](https://www.wireguard.com/) | ✗ | ✗ | ✗ |

## Ideas borrowed and adapted

Much of Skywire's route multiplexing reuses ideas that proved themselves
elsewhere. Each one below is named as the source in the code or design docs,
and each had to change to fit Skywire, where a "path" is a multi-hop route
through other visors rather than a network interface. Read the linked files
for the detail.

### Multiplexing one download or upload over several tunnels (skysocks)

These come from BitTorrent, where a client fetches pieces of one file from
many peers ([route-spread-policy.md](docs/design/route-spread-policy.md)).

- **Endgame mode.** The last chunks of an object are duplicated onto an idle
  tunnel, so one slow route does not decide when the object finishes. Skywire
  duplicates only when fewer chunks remain than tunnels, and only onto the
  fastest idle tunnel. It is off by default (`spread.endgame`).
  [spread.go](pkg/skysocks/spread.go)
- **Snubbing and optimistic unchoke.** A tunnel that stops delivering is
  benched and its chunks are fetched elsewhere, then it is retried with a
  single chunk. Skywire snubs whole tunnels rather than requests, counts any
  byte or ack as progress, and waits at least twice the tunnel's smoothed RTT
  so a far route is not mistaken for a dead one.
  [tunnel_snub.go](pkg/skysocks/tunnel_snub.go)
- **Request pipelining.** Each tunnel keeps as many chunks outstanding as its
  own measured rate times RTT can hold. That is one chunk on a near tunnel and
  several on a far one. A chunk is outstanding from its request until it
  arrives. It is off by default (`chunk.depth_dynamic`, `upload.depth_dynamic`).
  [tunnel_depth.go](pkg/skysocks/tunnel_depth.go)
- **Per-peer limits.** BitTorrent's per-peer caps became `spread.max_share`
  (no route carries more than a set share of an object) and
  `spread.min_routes`. The privacy reason for them, an even split so no single
  route sees most of the traffic, is Skywire's own and has no BitTorrent
  equivalent.
- **HTTP range requests (RFC 7233).** One download is split into parallel
  ranged requests over separate routes and reassembled by offset, so no
  reorder buffer is needed. [rangesplit.go](pkg/skysocks/rangesplit.go)

### Striping one stream over several route legs (router)

These come from multipath TCP, QUIC and TCP congestion control research
([mux_aggregation_rfc.md](docs/mux_aggregation_rfc.md)).

- **ECF scheduling** (Lim et al., CoNEXT 2017), the default leg scheduler.
  It sends on the fastest leg unless waiting would cost more than using a
  slower one. Skywire has no congestion window, so each leg's capacity is its
  measured rate times RTT, plus an estimate of the data sent on it and not
  yet acknowledged.
  [transport_selector.go](pkg/router/transport_selector.go)
- **OTIAS** (Yang et al.), an alternative scheduler built on the same per-leg
  estimates. [mux_scheduler.go](pkg/router/mux_scheduler.go)
- **RACK-TLP loss detection (RFC 8985).** The retransmit threshold follows
  the slowest active leg's ack delay, and a tail-loss probe resends the end
  of a burst after about twice the slowest leg's RTT.
  [rack_tlp.go](pkg/router/rack_tlp.go), [sack.go](pkg/router/sack.go)
- **Karn's rule.** The RTT estimate never uses a retransmitted packet.
- **Shared-bottleneck detection (RFC 8382).** Legs whose one-way delays move
  together share an uplink further out, so they are not counted as separate
  capacity. [bottleneck.go](pkg/router/bottleneck.go)
- **BBR's minimum RTT and application-limited rule.** Each leg keeps a
  sliding minimum RTT, and a goodput check stops the scheduler from treating
  queueing delay as a bad leg.
  [leg_rtt_window.go](pkg/router/leg_rtt_window.go)
- **MPTCP's receive-buffer rule** (twice the sum of bandwidths times the
  largest RTT) sizes the reorder window. [route_mux.go](pkg/router/route_mux.go)
- **Forward error correction.** Reed-Solomon repair symbols sent across legs
  let the receiver rebuild a frame stuck on a slow leg instead of waiting for
  it. [fec.go](pkg/router/fec.go)
- **Coupled congestion control and LEDBAT.** The `coupled` routing-policy
  preset is modeled on MPTCP's LIA and OLIA, and `ledbat` on RFC 6817. They
  run as policy scripts that grow or shrink the number of legs.
  [preset.go](pkg/router/policy/preset/preset.go)

### Elsewhere

- **libp2p circuit relays.** dmsg servers cap relayed sessions per peer as
  well as globally, and count refusals by reason.
  [entity_common.go](pkg/dmsg/dmsg/entity_common.go)
- **WireGuard.** Datagram routes use ChaCha20-Poly1305 with an RFC 6479
  anti-replay window and WireGuard's two-minute rekey.
  [datagram_crypto.go](pkg/router/datagram_crypto.go)
- **Noise with ML-KEM.** The dmsg handshake is Noise KK combined with
  post-quantum ML-KEM-768. [pq-hybrid-noise-handshake.md](docs/design/pq-hybrid-noise-handshake.md)
- **Happy Eyeballs** (RFC 8305) for racing dial attempts to a dmsg server.

## Architecture

### Skywire Control and Data Planes

[dmsg](cmd/dmsg/README.md) (read "D-message") is the
**control plane**. It is the always-on relay layer that visors use to
reach the discovery services of the public
[Skywire Network](https://conf.skywire.skycoin.com), or a self-hosted
equivalent. Skynet is the **data plane**. It is made of the direct
peer-to-peer transports between visors and the routes built across
them.

### Skywire Network and Transports

The main direct transport types between visors are **STCPR** (Skywire
TCP with the address resolver) and **SUDPH** (Skywire UDP with hole
punching). [Public autoconnect](pkg/visor/autoconnect.go) is on by
default. It creates STCPR transports to
public visors (`skywire cli pv`, which reads service discovery at `dmsg://0204890f9def4f9a5448c2e824c6a4afc85fd1f877322320898fafdf407cc6fef7:80/api/services?type=visor`)
and SUDPH transports to visors connected to those public visors,
populating each visor with enough transports for multi-hop
routing. Routes are set up by trusted route-setup nodes that
consult the route finder service over
[transports registered in the transport discovery](https://tpd.skywire.skycoin.com/all-transports).

### Skywire Routing

A route is a chain of one or more transports between visors. A route
never passes through the same public key twice, so data cannot loop.
When one transport carries data for many unrelated pairs of source and
destination, an observer finds it harder to match traffic going in to
traffic coming out. This adds to the limit the routing model already
sets, where each hop sees only its neighbors. Route multiplexing
between the same two endpoints resembles BitTorrent's parallel
download of pieces.

### Skywire Visor

Skywire calls its running process a "visor" because "node" is
ambiguous. In this project "node" usually means the hardware that runs
Skywire. A visor takes part in transports and gives applications
access to routes. A visor can also serve the hypervisor web UI, which
manages a group of visors remotely. Such a group is often called a
[skyminer](https://www.skycoin.com/skyminer/).

[docs/guides/visor.md](docs/guides/visor.md) and
[docs/guides/configuration.md](docs/guides/configuration.md) explain how
to run and configure a visor.

### Skywire CLI

`skywire cli` is the main interface to a running visor. It generates
the visor's JSON config file, controls the visor's applications, and
reads data from the Skywire services.
[docs/skywire/cli/](docs/skywire/cli/README.md) holds the full
reference.

### Skywire CX

`skywire cx` is the `cx` command of
[skycoin-cx](https://github.com/skycoin/skycoin-cx), the CX language
compiler and runtime. `skywire cx hello.cx` runs a program. Before
`skywire cx build` can write an executable, run `skywire cx cores` once.
It builds the cores of the linked skycoin-cx version into the user cache
and needs Go on `PATH`. The browser build leaves cx out.
See [cmd/cx-skywire/README.md](cmd/cx-skywire/README.md) and
[docs/skywire/cx/](docs/skywire/cx/README.md).

### Skywire Apps

A proxy server or VPN server app registers itself in service discovery
when it starts. `skywire cli proxy list` and `skywire cli vpn list` show
the registered servers. Clients dial a server by its public key over a
direct or multi-hop route. The operator guides cover
[vpn](docs/guides/vpn.md), [socks5](docs/guides/socks5.md) and
[skynet](docs/guides/skynet.md).

### DmsgWeb, anonymous port forwarding over DMSG

`skywire dmsg web` (client) and `skywire dmsg web srv` (server) forward
TCP ports over DMSG. I2P inspired the resolving SOCKS5 side. A browser
that also goes through a Skywire SOCKS5 proxy gets both DMSG's relay
anonymity and Skynet's multi-hop routing.

### SkyNet, peer-to-peer port forwarding over Skywire

SkyNet forwards ports over Skynet routes, direct or multi-hop, where
DmsgWeb uses a DMSG relay. On the server side, a visor publishes local
TCP services at its public key, and a whitelist of public keys controls
access. On the client side, a visor forwards a remote `pubkey:port` to a
local port. Several servers and clients can run at once under unique
names. [docs/guides/skynet.md](docs/guides/skynet.md) explains how to
use it.

## Skywire Rewards

The [Skywire reward system](https://theskywirenetwork.net) distributes
[Skycoin](https://skycoin.com). Nobody mines Skycoin as with other
cryptocurrencies. Instead the reward system pays Skycoin ($SKY) every
day to the visors that meet the
[reward requirements](rewards/mainnet_rules.md).

Visors do not process Skycoin transactions and do not sync the Skycoin
blockchain. The reward system is the only link between Skywire and the
Skycoin cryptocurrency.

To set the visor's reward account, give it a BIP44 account xpub, so
that each reward goes to a fresh address:

```
skywire cli reward <account-xpub>
```

Up to 8 visors at one location (IP address) can each earn a reward
share. Browser visors earn no rewards. The
[rules](rewards/mainnet_rules.md) list every requirement, including
uptime, the minimum version and the limit of one visor per machine.

## Documentation

Every document in the repository is linked below. Long lists are folded.

`skywire doc` generates the command-line reference from the live cobra tree.

* [docs/skywire/](docs/skywire/README.md) — every command's `--help`,
  one markdown page per command, mirroring the subcommand hierarchy.
  Run `skywire doc` (or `make doc-gen`) from the repo root to
  regenerate after CLI changes.

Operator how-to guides ([index](docs/guides/README.md)):

* [docs/guides/cli.md](docs/guides/cli.md) — Working with the CLI
* [docs/guides/config-gen.md](docs/guides/config-gen.md) — Visor configuration — config generation
* [docs/guides/config-runtime.md](docs/guides/config-runtime.md) — Visor configuration — runtime changes
* [docs/guides/browser-visor.md](docs/guides/browser-visor.md) — The browser visor: how a visor runs in a tab
* [docs/guides/configuration.md](docs/guides/configuration.md) — `autoconfig` vs `config gen`; see also [hypervisor.md](docs/guides/hypervisor.md) and [config-gen.md](docs/guides/config-gen.md)
* [docs/guides/custom-deployment.md](docs/guides/custom-deployment.md) — Running your own deployment
* [docs/guides/cx-host.md](docs/guides/cx-host.md) — Host CX programs on a visor
* [docs/guides/deployment-health.md](docs/guides/deployment-health.md) — Deployment Services: Health, pprof, and Logs over DMSG
* [docs/guides/dmsg-lan-gateway.md](docs/guides/dmsg-lan-gateway.md) — A `.dmsg` / `.skynet` gateway for your LAN (OpenWRT / DD-WRT)
* [docs/guides/dmsg-tools.md](docs/guides/dmsg-tools.md) — DMSG Tools and Carriers
* [docs/guides/docker.md](docs/guides/docker.md) — Running a visor in Docker
* [docs/guides/host-bridge.md](docs/guides/host-bridge.md) — Host bridge
* [docs/guides/hypervisor.md](docs/guides/hypervisor.md) — The hypervisor
* [docs/guides/install-generator.md](docs/guides/install-generator.md) — Install Command Generator
* [docs/guides/install.md](docs/guides/install.md) — install via package, release binary, Docker, Nix, or `go install`
* [docs/guides/linuxontab.md](docs/guides/linuxontab.md) — LinuxOnTab over the browser visor
* [docs/guides/manual-routing.md](docs/guides/manual-routing.md) — manual route creation, multi-hop, route-finder
* [docs/guides/mesh-addresses.md](docs/guides/mesh-addresses.md) — Mesh addresses: hex and base32 keys, ports, site names, short names
* [docs/guides/multipath.md](docs/guides/multipath.md) — Multipath Routes and Routing Policies
* [docs/guides/network-visualizer.md](docs/guides/network-visualizer.md) — Network map
* [docs/guides/permissions.md](docs/guides/permissions.md) — Permissions: VPN capabilities, sudoers, system survey
* [docs/guides/privacy-and-performance.md](docs/guides/privacy-and-performance.md) — Tuning Skywire for privacy or performance
* [docs/guides/publish-a-site.md](docs/guides/publish-a-site.md) — Publish a site or a port over skynet and dmsg
* [docs/guides/public-visor.md](docs/guides/public-visor.md) — Running a Public (Reachable) Visor
* [docs/guides/release.md](docs/guides/release.md) — creating a GitHub release
* [docs/guides/remote-visor-cli.md](docs/guides/remote-visor-cli.md) — Controlling a Remote Visor from the CLI
* [docs/guides/resolving-proxy.md](docs/guides/resolving-proxy.md) — The `.dmsg` / `.skynet` resolving proxy
* [docs/guides/reward-xpub.md](docs/guides/reward-xpub.md) — Set an account xpub as the reward address
* [docs/guides/reward-xpub-gui.md](docs/guides/reward-xpub-gui.md) — Get a reward xpub from the wallet page
* [docs/guides/skychat-claude-channel.md](docs/guides/skychat-claude-channel.md) — Skychat channel for Claude Code
* [docs/guides/skycoin-wallet.md](docs/guides/skycoin-wallet.md) — Skycoin node and wallet
* [docs/guides/skymail-bridge.md](docs/guides/skymail-bridge.md) — Email over skywire — operator setup
* [docs/guides/skynet.md](docs/guides/skynet.md) — Using SkyNet port forwarding
* [docs/guides/skynet-website-auth.md](docs/guides/skynet-website-auth.md) — PK-aware websites over skynet / dmsg
* [docs/guides/socks5.md](docs/guides/socks5.md) — Using the Skywire SOCKS5 proxy client
* [docs/guides/standalone-dmsgpty-host.md](docs/guides/standalone-dmsgpty-host.md) — Remote shell without a visor: the standalone pty host
* [docs/guides/standalone-skychat.md](docs/guides/standalone-skychat.md) — Standalone skychat
* [docs/guides/testing.md](docs/guides/testing.md) — pre-PR `make format check`
* [docs/guides/transports.md](docs/guides/transports.md) — Transports: Querying and Creating
* [docs/guides/visor-alerts.md](docs/guides/visor-alerts.md) — Offline alerts
* [docs/guides/visor.md](docs/guides/visor.md) — run / supervise `skywire visor`, transports, runtime files
* [docs/guides/vpn.md](docs/guides/vpn.md) — Using the Skywire VPN

Topics:

* [docs/app_implement_guidance.md](docs/app_implement_guidance.md) — Skywire App Implementation Guide
* [docs/apps-overview.md](docs/apps-overview.md) — Apps
* [docs/code-descriptors.md](docs/code-descriptors.md) — Source-file descriptors: `c<layer>-<domain>-<system>`
* [docs/cxo_standalone.md](docs/cxo_standalone.md) — Standalone CXO node — `skywire cxo`
* [docs/dmsg-client-types.md](docs/dmsg-client-types.md) — DMSG Client Types
* [docs/glossary.md](docs/glossary.md) — Glossary
* [docs/graph/index.md](docs/graph/index.md) — Code graph
* [docs/index.md](docs/index.md) — Skywire documentation
* [docs/inverse_mux_per_frame_noise_rfc.md](docs/inverse_mux_per_frame_noise_rfc.md) — RFC: Single-stream mux aggregation via per-frame noise (inverse-multiplexing)
* [docs/mac_check.md](docs/mac_check.md) — macOS Build & Lint Requirements
* [docs/mobile-ui-boundary.md](docs/mobile-ui-boundary.md) — The mobile UI boundary
* [docs/mux_aggregation_rfc.md](docs/mux_aggregation_rfc.md) — RFC: Bandwidth aggregation over the mesh — connection-striped independent flows
* [docs/network-data.md](docs/network-data.md) — Network Data Reference
* [docs/proxy-status-and-interstitial.md](docs/proxy-status-and-interstitial.md) — Proxy status hosts + HTTPS interstitial
* [docs/pty/README.md](docs/pty/README.md) — Skywire PTY
* [docs/pty/skywire-pty.md](docs/pty/skywire-pty.md) — Mode 1 — the visor-hosted pty (`skywire cli pty`)
* [docs/pty/standalone-pty.md](docs/pty/standalone-pty.md) — Modes 2 & 3 — the standalone pty (`skywire app pty`)
* [docs/real-origin-browser.md](docs/real-origin-browser.md) — The real-origin mesh browser
* [docs/reward-system.md](docs/reward-system.md) — Skycoin Reward System
* [docs/routing_policy_rfc.md](docs/routing_policy_rfc.md) — RFC: Operator-Programmable Routing Policy (skylark)
* [docs/rsn-oracle-2hop-routes.md](docs/rsn-oracle-2hop-routes.md) — RSN-oracle 2-hop route calculation (phase 1)
* [docs/skychat_cxo_tcp_standalone.md](docs/skychat_cxo_tcp_standalone.md) — CXO-backed standalone skychat over native TCP — design
* [docs/skychat_group_gossip_rfc.md](docs/skychat_group_gossip_rfc.md) — RFC: Cross-Visor Admin/Roster Gossip for Skychat Groups
* [docs/skychat_pairing.md](docs/skychat_pairing.md) — Skychat pairing: private messaging over CXO
* [docs/skychat/README.md](docs/skychat/README.md) — Skywire Skychat
* [docs/skychat-refactor-rfc.md](docs/skychat-refactor-rfc.md) — Skychat Refactor RFC
* [docs/skychat/skychat-visor.md](docs/skychat/skychat-visor.md) — Visor-hosted skychat (`skywire cli skychat`)
* [docs/skychat/standalone-skychat.md](docs/skychat/standalone-skychat.md) — Standalone skychat — TCP-direct & CXO
* [docs/skychat-voice-rfc.md](docs/skychat-voice-rfc.md) — Skychat Voice RFC — real-time voice, all media on the encrypted mesh
* [docs/skydex-website-over-dmsg-rfc.md](docs/skydex-website-over-dmsg-rfc.md) — RFC: SkyDEX as a website over dmsg
* [docs/skynet-browser.md](docs/skynet-browser.md) — The skynet browser (wasm-visor iframe browser)
* [docs/skynet/client.md](docs/skynet/client.md) — SkyNet client
* [docs/skynet/README.md](docs/skynet/README.md) — SkyNet — port forwarding
* [docs/skynet-routing-control-rfc.md](docs/skynet-routing-control-rfc.md) — RFC: Skynet routing control & multihop route reuse
* [docs/skynet-tls.md](docs/skynet-tls.md) — Resolver TLS MITM mode
* [docs/skysocks/client.md](docs/skysocks/client.md) — SOCKS5 proxy — client (skysocks-client)
* [docs/skysocks/README.md](docs/skysocks/README.md) — SOCKS5 proxy — server (skysocks)
* [docs/skywire_forwarding.md](docs/skywire_forwarding.md) — Serving Localhost Ports Over Skywire
* [docs/sss3/README.md](docs/sss3/README.md) — SSS3 standard for Go
* [docs/tours.md](docs/tours.md) — The two tours
* [docs/tpviz-cxo-subscriber.md](docs/tpviz-cxo-subscriber.md) — Reward server (tpviz) → CXO subscriber for all deployment feeds
* [docs/ui2-parity.md](docs/ui2-parity.md) — Removing the Angular hypervisor UI (done)
* [docs/unified_service_contract_rfc.md](docs/unified_service_contract_rfc.md) — RFC: Unified Service Contract — Folding Visor Subsystems Into the App Framework
* [docs/visor-core-convergence.md](docs/visor-core-convergence.md) — Visor-core convergence: one assembly, two shells
* [docs/visor-doctor-rfc.md](docs/visor-doctor-rfc.md) — `cli visor doctor` — proactive health checks (RFC)
* [docs/visor-logging-access.md](docs/visor-logging-access.md) — Visor logs: how to read them and who may
* [docs/vpn/client.md](docs/vpn/client.md) — VPN client (vpn-client)
* [docs/vpn/README.md](docs/vpn/README.md) — VPN — server (vpn-server)
* [docs/vpn/router.md](docs/vpn/router.md) — VPN router (vpn-router)
* [docs/warm_standby_legs_rfc.md](docs/warm_standby_legs_rfc.md) — RFC: warm-standby mux legs + gated directions
* [docs/wasm-hv-spa-backend.md](docs/wasm-hv-spa-backend.md) — One Angular HV UI, two backends: a clean SkywireHttpBackend
* [docs/wasm-visor-ui-tour.md](docs/wasm-visor-ui-tour.md) — The desk — the wasm-visor UI, a visual tour

Deployment and packaging:

* [android/icon-brief.md](android/icon-brief.md) — Brief: a custom icon set for Skywire Mobile
* [android/implementation-report.md](android/implementation-report.md) — Implementation report — Skywire Android
* [android/README.md](android/README.md) — Skywire Android
* [docs/android/user-guide.md](docs/android/user-guide.md) — Skywire for Android: user guide
* [docs/deployment/DEPLOYMENT_SYSTEMD.md](docs/deployment/DEPLOYMENT_SYSTEMD.md) — Skywire Systemd Deployment
* [docs/deployment/DOCKER_DEPLOYMENT.md](docs/deployment/DOCKER_DEPLOYMENT.md) — Skywire Docker Deployment
* [docs/deployment/KUBERNETES_DEPLOYMENT.md](docs/deployment/KUBERNETES_DEPLOYMENT.md) — Skywire Kubernetes Deployment
* [docs/deploy/standalone-wasm-visor/README.md](docs/deploy/standalone-wasm-visor/README.md) — Serving the standalone wasm-visor (auto-updating)
* [docs/packaging/aur-packages.md](docs/packaging/aur-packages.md) — AUR Packages (Arch Linux)
* [docs/packaging/auto-update.md](docs/packaging/auto-update.md) — Auto-Update Mechanisms
* [docs/packaging/README.md](docs/packaging/README.md) — Packaging & Updates
* [docs/packaging/release-signing.md](docs/packaging/release-signing.md) — Release signatures
* [nix/README.md](nix/README.md) — Skywire — Nix packaging
* [scripts/load-test/README.md](scripts/load-test/README.md) — Skywire Load Test Script
* [scripts/mac_installer/README.md](scripts/mac_installer/README.md) — macOS package
* [scripts/win_installer/README.md](scripts/win_installer/README.md) — Windows installer

Visor native applications and other commands:

* [cmd/apps/skychat/README.md](cmd/apps/skychat/README.md) — Skywire Chat (skychat)
* [cmd/apps/skydex-client/README.md](cmd/apps/skydex-client/README.md) — SkyDEX client
* [cmd/apps/skydex-market/README.md](cmd/apps/skydex-market/README.md) — SkyDEX market
* [cmd/apps/skymail/README.md](cmd/apps/skymail/README.md) — Mail app
* [cmd/apps/skynet-client/README.md](cmd/apps/skynet-client/README.md) — SkyNet client
* [cmd/apps/skynet/README.md](cmd/apps/skynet/README.md) — SkyNet server
* [cmd/apps/skysocks-client/README.md](cmd/apps/skysocks-client/README.md) — SOCKS5 proxy client app
* [cmd/apps/skysocks/README.md](cmd/apps/skysocks/README.md) — SOCKS5 proxy server app
* [cmd/apps/vpn-client/README.md](cmd/apps/vpn-client/README.md) — VPN client app
* [cmd/apps/vpn-server/README.md](cmd/apps/vpn-server/README.md) — VPN server app
* [cmd/cx-skycoin-skywire/README.md](cmd/cx-skycoin-skywire/README.md) — cx-skycoin-skywire
* [cmd/cx-skywire/README.md](cmd/cx-skywire/README.md) — cx-skywire
* [cmd/dmsg/dmsgcurl/README.md](cmd/dmsg/dmsgcurl/README.md) — dmsg curl: curl over dmsg
* [cmd/dmsg/dmsg-discovery/README.md](cmd/dmsg/dmsg-discovery/README.md) — The dmsg discovery service
* [cmd/dmsg/dmsgip/README.md](cmd/dmsg/dmsgip/README.md) — dmsg ip: this host's public IP, asked over dmsg
* [cmd/dmsg/dmsg-server/README.md](cmd/dmsg/dmsg-server/README.md) — The dmsg server
* [cmd/dmsg/dmsg-socks5/README.md](cmd/dmsg/dmsg-socks5/README.md) — dmsg socks: SOCKS5 proxy over dmsg
* [cmd/dmsg/dmsgweb/README.md](cmd/dmsg/dmsgweb/README.md) — dmsg web: resolving SOCKS5 proxy for .dmsg
* [cmd/dmsg/README.md](cmd/dmsg/README.md) — skywire dmsg
* [cmd/geopatch/README.md](cmd/geopatch/README.md) — geopatch: GeoIP database patches
* [cmd/hvinspect/README.md](cmd/hvinspect/README.md) — hvinspect
* [cmd/skycoin-skywire/README.md](cmd/skycoin-skywire/README.md) — skycoin-skywire
* [cmd/skywire-cli/commands/skynet/README.md](cmd/skywire-cli/commands/skynet/README.md) — skywire cli skynet
* [cmd/skywire-cli/README.md](cmd/skywire-cli/README.md) — skywire cli
* [cmd/skywire/README.md](cmd/skywire/README.md) — skywire
* [cmd/smb/README.md](cmd/smb/README.md) — smb — standalone SMTP→dmsg bridge
* [cmd/sub/README.md](cmd/sub/README.md) — sub — standalone UDP→dmsg bridge (sky UDP bridge)
* [cmd/svc/address-resolver/README.md](cmd/svc/address-resolver/README.md) — Address Resolver
* [cmd/svc/config-bootstrapper/README.md](cmd/svc/config-bootstrapper/README.md) — Config Bootstrapper
* [cmd/svc/geoip/README.md](cmd/svc/geoip/README.md) — GeoIP Service
* [cmd/svc/README.md](cmd/svc/README.md) — skywire svc
* [cmd/svc/route-finder/README.md](cmd/svc/route-finder/README.md) — Route finder
* [cmd/svc/sw-env/README.md](cmd/svc/sw-env/README.md) — sw-env: environment generator
* [cmd/svc/transport-discovery/README.md](cmd/svc/transport-discovery/README.md) — Transport Discovery
* [cmd/version/README.md](cmd/version/README.md) — Version command

Examples:

* [docs/examples/pk-aware-website/README.md](docs/examples/pk-aware-website/README.md) — PK-aware website example
* [docs/examples/routing-policies/README.md](docs/examples/routing-policies/README.md) — Routing-policy examples
* [docs/examples/routing-policies/telemetry/README.md](docs/examples/routing-policies/telemetry/README.md) — Per-leg mux telemetry harness
* [docs/examples/routing-policies/wasm/README.md](docs/examples/routing-policies/wasm/README.md) — WASM routing policies
* [example/example-client-app/README.md](example/example-client-app/README.md) — Example client app
* [example/example-server-app/README.md](example/example-server-app/README.md) — Example server app
* [example/http-server/README.md](example/http-server/README.md) — HTTP server over skynet

<details>
<summary>Design notes</summary>

* [docs/design/batched-route-setup.md](docs/design/batched-route-setup.md) — Batched route setup
* [docs/design/chunked-upload.md](docs/design/chunked-upload.md) — Chunked, resumable, striped uploads — design (read-only study at 6745065a5)
* [docs/design/cxo-one-feed-per-visor.md](docs/design/cxo-one-feed-per-visor.md) — One CXO feed per visor
* [docs/design/cxo-shared-connections.md](docs/design/cxo-shared-connections.md) — Shared CXO connections for co-hosted services
* [docs/design/dmsg-async.md](docs/design/dmsg-async.md) — dmsg-async: store and forward for offline keys
* [docs/design/dmsg-bootstrap-floor.md](docs/design/dmsg-bootstrap-floor.md) — RFC: dmsg as a bootstrap-only floor — visor-relayed dmsg + deployment services off dmsg-server dependence
* [docs/design/dmsg-forward-proxy.md](docs/design/dmsg-forward-proxy.md) — Clearnet HTTP forward-proxy over dmsg
* [docs/design/dmsg-server-protocol-unification.md](docs/design/dmsg-server-protocol-unification.md) — dmsg server: all protocols on the one advertised ip:port
* [docs/design/emulated-testbed.md](docs/design/emulated-testbed.md) — Emulated multipath testbed
* [docs/design/gui-app-serving-modes.md](docs/design/gui-app-serving-modes.md) — GUI visor-app serving modes (skychat, skycoin-web)
* [docs/design/gui-embedding-standardization.md](docs/design/gui-embedding-standardization.md) — GUI embedding standardization — mount vs iframe
* [docs/design/leg-rehome.md](docs/design/leg-rehome.md) — Leg re-home: adopting a standby tunnel's chain as a mux leg
* [docs/design/mux-leg-model.md](docs/design/mux-leg-model.md) — Mux leg model
* [docs/design/mux-shape-axis.md](docs/design/mux-shape-axis.md) — The mux shape axis: moving a session between stream level and packet level
* [docs/design/pq-hybrid-noise-handshake.md](docs/design/pq-hybrid-noise-handshake.md) — Post-Quantum Hybrid Noise Handshake (design sketch)
* [docs/design/pq-identity.md](docs/design/pq-identity.md) — Post-Quantum Identity
* [docs/design/pq-signatures-mldsa.md](docs/design/pq-signatures-mldsa.md) — Post-Quantum Signatures (ML-DSA) — capability negotiation and rollout
* [docs/design/route-multiplexing-test-plan.md](docs/design/route-multiplexing-test-plan.md) — Route multiplexing: the live campaign to finish it
* [docs/design/route-spread-policy.md](docs/design/route-spread-policy.md) — The spread policy
* [docs/design/route-visualizer.md](docs/design/route-visualizer.md) — Route Visualizer + Route-Selection UI
* [docs/design/shared-warm-route-pool.md](docs/design/shared-warm-route-pool.md) — Shared warm-route pool for multiplexed routing
* [docs/design/skycoin-web-multicoin-wallets.md](docs/design/skycoin-web-multicoin-wallets.md) — skycoin-web multicoin over the visor — the `/coin/<index>` server-proxy model
* [docs/design/skycoin-web-wallet-architecture.md](docs/design/skycoin-web-wallet-architecture.md) — skycoin-web wallet architecture — serving, custody, multicoin
* [docs/design/standby-tunnel-pool.md](docs/design/standby-tunnel-pool.md) — Standby tunnel pool — design + implementation plan
* [docs/design/tinygo-dmsg-client.md](docs/design/tinygo-dmsg-client.md) — TinyGo dmsg client (IoT / embedded)
* [docs/design/transport-port-unification.md](docs/design/transport-port-unification.md) — Transport port unification + AR-integrated discovery
* [docs/design/vpn-router-app.md](docs/design/vpn-router-app.md) — vpn-router — Skywire VPN gateway / WiFi-AP role
* [docs/design/wasm-public-autoconnect.md](docs/design/wasm-public-autoconnect.md) — Wasm-visor public autoconnect (WS/WT)
* [docs/design/wasm-visor-discovery-registration.md](docs/design/wasm-visor-discovery-registration.md) — wasm-visor route setup blocker: the tab isn't registered in dmsg discovery
* [docs/design/wasm-visor-distribution.md](docs/design/wasm-visor-distribution.md) — wasm-visor binary: embedded by default, blob updated intentionally
* [docs/design/wasm-visor-p2p.md](docs/design/wasm-visor-p2p.md) — Browser p2p transports and the wasm visor

</details>

<details>
<summary>Specifications (skywire-specs)</summary>

* [skywire-specs/Drafts.md](skywire-specs/Drafts.md) — Drafts
* [skywire-specs/CONVENTIONS.md](skywire-specs/CONVENTIONS.md) — Specification Conventions
* [skywire-specs/README.md](skywire-specs/README.md) — Skywire Specifications
* [skywire-specs/specifications/01-Overview.md](skywire-specs/specifications/01-Overview.md) — Overview
* [skywire-specs/specifications/02-HTTP_Authorization_Middleware.md](skywire-specs/specifications/02-HTTP_Authorization_Middleware.md) — HTTP Authorization Middleware
* [skywire-specs/specifications/03-Transport.md](skywire-specs/specifications/03-Transport.md) — Transport
* [skywire-specs/specifications/04-Transport_Discovery.md](skywire-specs/specifications/04-Transport_Discovery.md) — Transport Discovery
* [skywire-specs/specifications/05-Messaging_System.md](skywire-specs/specifications/05-Messaging_System.md) — Dmsg
* [skywire-specs/specifications/06-Packets.md](skywire-specs/specifications/06-Packets.md) — Packets
* [skywire-specs/specifications/07-Transport_Management.md](skywire-specs/specifications/07-Transport_Management.md) — Transport Management
* [skywire-specs/specifications/08-Route_Finder.md](skywire-specs/specifications/08-Route_Finder.md) — Route Finder
* [skywire-specs/specifications/09-Route_Setup_Process.md](skywire-specs/specifications/09-Route_Setup_Process.md) — Route Setup Process
* [skywire-specs/specifications/10-Routing_Table.md](skywire-specs/specifications/10-Routing_Table.md) — Routing Table
* [skywire-specs/specifications/11-Router.md](skywire-specs/specifications/11-Router.md) — Router
* [skywire-specs/specifications/12-App_Server.md](skywire-specs/specifications/12-App_Server.md) — App Server
* [skywire-specs/specifications/13-Setup_Node.md](skywire-specs/specifications/13-Setup_Node.md) — Setup Node
* [skywire-specs/specifications/14-Skywire_Visor.md](skywire-specs/specifications/14-Skywire_Visor.md) — Skywire Visor
* [skywire-specs/specifications/15-Hypervisor.md](skywire-specs/specifications/15-Hypervisor.md) — Hypervisor
* [skywire-specs/specifications/16-Glossary.md](skywire-specs/specifications/16-Glossary.md) — Glossary
* [skywire-specs/specifications/17-App2 module.md](skywire-specs/specifications/17-App2%20module.md) — `app2`
* [skywire-specs/specifications/18-Router2 module.md](skywire-specs/specifications/18-Router2%20module.md) — `router2`
* [skywire-specs/specifications/20-Address_Resolver.md](skywire-specs/specifications/20-Address_Resolver.md) — Address Resolver
* [skywire-specs/specifications/21-Service_Discovery.md](skywire-specs/specifications/21-Service_Discovery.md) — Service Discovery
* [skywire-specs/specifications/23-Config_Bootstrapper.md](skywire-specs/specifications/23-Config_Bootstrapper.md) — Config Bootstrapper
* [skywire-specs/specifications/24-Public_Visors.md](skywire-specs/specifications/24-Public_Visors.md) — Public Visors
* [skywire-specs/specifications/25-Public_Autoconnect.md](skywire-specs/specifications/25-Public_Autoconnect.md) — Public Autoconnect
* [skywire-specs/specifications/27-Transport_Level_Ping.md](skywire-specs/specifications/27-Transport_Level_Ping.md) — Transport-Level Ping
* [skywire-specs/specifications/28-Cascading_Route_Setup.md](skywire-specs/specifications/28-Cascading_Route_Setup.md) — Cascading Route Setup
* [skywire-specs/specifications/29-Address_Resolver_Privacy.md](skywire-specs/specifications/29-Address_Resolver_Privacy.md) — Address Resolver Privacy
* [skywire-specs/specifications/30-Transport_Setup_Node.md](skywire-specs/specifications/30-Transport_Setup_Node.md) — Transport Setup Node
* [skywire-specs/specifications/31-CXO_Feeds.md](skywire-specs/specifications/31-CXO_Feeds.md) — CXO Feeds
* [skywire-specs/specifications/32-STUN.md](skywire-specs/specifications/32-STUN.md) — STUN Server
* [skywire-specs/specifications/33-Network_Graph.md](skywire-specs/specifications/33-Network_Graph.md) — Network Graph
* [skywire-specs/specifications/34-Skymail.md](skywire-specs/specifications/34-Skymail.md) — Skymail
* [skywire-specs/specifications/35-Dmsg_Async.md](skywire-specs/specifications/35-Dmsg_Async.md) — Dmsg Async
* [skywire-specs/transports/DMSG.md](skywire-specs/transports/DMSG.md) — DMSG Transport
* [skywire-specs/transports/STCP.md](skywire-specs/transports/STCP.md) — STCP - Skywire TCP (Direct)
* [skywire-specs/transports/STCPR.md](skywire-specs/transports/STCPR.md) — STCPR - Skywire TCP with Address Resolver
* [skywire-specs/transports/SUDPH.md](skywire-specs/transports/SUDPH.md) — SUDPH - Skywire UDP Hole-Punch
* [skywire-specs/VPN/Client.md](skywire-specs/VPN/Client.md) — VPN Client
* [skywire-specs/VPN/Handshake.md](skywire-specs/VPN/Handshake.md) — Client/Server Handshake
* [skywire-specs/VPN/Server.md](skywire-specs/VPN/Server.md) — VPN Server
* [skywire-specs/VPN/Specs.md](skywire-specs/VPN/Specs.md) — VPN

</details>

<details>
<summary>Package and internal notes</summary>

* [internal/dmsg-e2e/README.md](internal/dmsg-e2e/README.md) — DMSG end-to-end tests
* [internal/integration/README.md](internal/integration/README.md) — E2E Tests
* [internal/integration/TESTING.md](internal/integration/TESTING.md) — Integration Test Architecture
* [pkg/cipher/README.md](pkg/cipher/README.md) — cipher: keys, hashes and signatures
* [pkg/cxo/data/cxds/README.md](pkg/cxo/data/cxds/README.md) — CXDS: CXO content-addressed data store
* [pkg/cxo/data/idxdb/README.md](pkg/cxo/data/idxdb/README.md) — IdxDB: CXO index database
* [pkg/cxo/skyobject/CHANGELOG.md](pkg/cxo/skyobject/CHANGELOG.md) — skyobject changelog
* [pkg/cxo/skyobject/README.md](pkg/cxo/skyobject/README.md) — skyobject: CXO object tree
* [pkg/visor/ui2/static/hv-tour.md](pkg/visor/ui2/static/hv-tour.md) — Hypervisor dashboard tour
* [pkg/visor/ui2/static/hv-tour.zh.md](pkg/visor/ui2/static/hv-tour.zh.md) — Hypervisor dashboard tour, Chinese
* [pkg/wasmhv/browseui/RFC-real-origin-browser.md](pkg/wasmhv/browseui/RFC-real-origin-browser.md) — RFC: Align the skynet iframe browser with a real browser (real-origin transparent proxy)
* [pkg/wasmhv/deskhost/desk-tour.md](pkg/wasmhv/deskhost/desk-tour.md) — Desk tour

</details>

Project:

* [AGENTS.md](AGENTS.md) — guidance for AI coding agents working in this repository
* [CHANGELOG.md](CHANGELOG.md) — Changelog
* [COMMERCIAL-LICENSE.md](COMMERCIAL-LICENSE.md) — Commercial License
* [rewards/mainnet_rules.md](rewards/mainnet_rules.md) — Skywire Reward Eligibility Rules
* [rewards/operations.md](rewards/operations.md) — Skywire reward system, operations
* [SECURITY.md](SECURITY.md) — Security Policy

Further docs: [skywire wiki](https://github.com/skycoin/skywire/wiki).

## Resource usage

These are approximate memory figures. The visor figures are the live heap,
read over dmsg with pprof on 2026-12-26 from two visors running v1.3.143.
The dmsg server figure is the peak RSS of a server running
v1.3.98-103-g960cf0872, measured on 2026-10-04.

- **Visor.** The two visors held **121 MB with 1501 transports** and
  **143 MB with 1491 transports**. The process takes more than its live
  heap, because Go collects garbage only when the heap has grown. The
  network view and the metrics tab of the dashboard load the network's
  metrics history while they are open, which takes several hundred MB more.
- **dmsg server.** A server uses about **0.5 MB of RSS per connected
  client**, for that client's noise session, yamux mux and relay stream
  buffers. A server with
  1213 clients peaked at 650 MB RSS, about 0.54 MB per client including its
  base. A busy relay must be sized for its peak client load. Cap a relay's
  `max_sessions` to bound its footprint and shed excess load to other servers.

## Dependencies

### Build Deps

* The build needs `golang`, go 1.27 or newer (see `go.mod`). Most Linux
  distributions ship it as a package, or follow
  [go.dev/doc/install](https://go.dev/doc/install). The Skycoin
  [installation notes](https://github.com/skycoin/skycoin/blob/develop/INSTALLATION.md#setup-your-gopath)
  describe the basic `go` environment.
* `git` is optional.
* A static build needs `musl` and `kernel-headers-musl`, or an
  equivalent. See [docs/guides/install.md](docs/guides/install.md).

### Visor Runtime Deps

* The visor needs `glibc` or `libc6`, unless the binary is statically
  linked.

### Testing Deps

* `golangci-lint`
* `goimports` from golang.org/x/tools/cmd/goimports

## Dependency Graph

This reflects skywire v1.3.138-11-g788bc5138 (commit `788bc5138`) on 2026-12-25.

[goda](https://github.com/loov/goda) drew the graph with this command.

```
go run github.com/loov/goda@latest graph github.com/skycoin/skywire/... | dot -Tsvg -o docs/skywire-goda-graph.svg
```

![Dependency Graph](docs/skywire-goda-graph.svg "github.com/skycoin/skywire Dependency Graph")

## Lines of Code

This reflects skywire v1.3.138-11-g788bc5138 (commit `788bc5138`) on 2026-12-25.

[gocloc](https://github.com/hhatto/gocloc) counted the lines with this command, which leaves out `vendor/`, `node_modules/` and `.git/`.

```
gocloc --not-match-d='(vendor|node_modules|\.git)' .
```

```
-------------------------------------------------------------------------------
Language                     files          blank        comment           code
-------------------------------------------------------------------------------
Go                            4359          87518         160555         663662
JSON                           753              0              0         420131
Markdown                       938          15934             42          60325
Kotlin                         288           4574           8938          45397
JavaScript                      24            724           2421          15473
XML                             25            315            617           7658
TypeScript                      28           1125           1019           7261
HTML                            11            657            742           5710
Bourne Shell                    39            295           2676           5286
Plain Text                      42            198              0           3963
BASH                            46            446           1051           2151
YAML                            10             38            292           1100
CSS                              2             55             62            974
Makefile                         4            189            177            846
Protocol Buffers                 1             76            506            402
Starlark                        28             73            546            376
Nix                              3             38            160            245
Batch                            4             32              2            189
WiX                              2             36             51            156
PowerShell                       1             11              0             91
TOML                             1              2             17             57
-------------------------------------------------------------------------------
TOTAL                         6609         112336         179874        1241453
-------------------------------------------------------------------------------
```

## License

Skywire is licensed under the [GNU Affero General Public License v3.0](LICENSE)
(AGPL-3.0-only). A commercial license is also available for uses that cannot
comply with the AGPL. See [COMMERCIAL-LICENSE.md](COMMERCIAL-LICENSE.md).
Third-party code under `vendor/` keeps its own license.
