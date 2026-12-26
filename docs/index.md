# Skywire documentation

Skywire is a peer-to-peer, privacy-focused networking suite developed by
Skycoin. Visors are reachable over two encrypted networks, Skywire (direct
routing) and DMSG (relay), and are addressed by 33-byte public keys.

These pages hold what an operator or developer needs to run, extend, or
understand Skywire. To install it, start with
[Installing Skywire](guides/install.md).

Everything ships in one binary. `skywire --help` is the top of the command
tree:

![skywire --help, the top-level command tree](img/skywire-help.png)

`skywire --tui` opens an interactive browser of every command and its help
text. Any command can be run straight from it:

![skywire --tui, the interactive command browser](img/skywire-tui.gif)

## Where to start

- **[Terminal](https://skycoin.github.io/skywire/)**: try skywire without
  installing anything. It is the same binary compiled to WebAssembly, behind a
  terminal in the browser. Run `skywire autoconfig` in it to boot a real visor
  in the tab. See [The browser visor](guides/browser-visor.md).
- **[Guides](guides/README.md)**: install, configure and operate a visor. All
  of them are listed below.
- **[Command reference](skywire/README.md)**: every `skywire <subcommand>`
  page with flags, usage and examples. Generated from the commands themselves.
- **[Glossary](glossary.md)**: the terms used in these pages.
- **[Specifications](https://skycoin.github.io/skywire/specs/)**: transports,
  packets, routing, setup node, hypervisor architecture, address-resolver
  privacy.
- **[Rewards](https://skycoin.github.io/skywire/rewards/)**: eligibility rules
  for the Skywire reward distribution.
- **[Code graph](graph/index.md)**: the source as a three-dimensional map.
  Every function and type is a node and every call an edge.

## Guides

Setup:

- [Installing Skywire](guides/install.md)
- [Install command generator](guides/install-generator.md)
- [Permissions](guides/permissions.md)
- [Skywire configuration](guides/configuration.md)
- [Config generation and SKYENV variables](guides/config-gen.md)
- [Runtime configuration changes](guides/config-runtime.md)
- [Running a visor in Docker](guides/docker.md)
- [Running `skywire visor`](guides/visor.md)
- [Running a public visor](guides/public-visor.md)
- [The hypervisor](guides/hypervisor.md)
- [Offline alerts](guides/visor-alerts.md)
- [The browser visor](guides/browser-visor.md)
- [Host bridge](guides/host-bridge.md)
- [Network visualization UI](guides/network-visualizer.md)
- [Set an account xpub as the reward address](guides/reward-xpub.md)
- [Get a reward xpub from the wallet page](guides/reward-xpub-gui.md)
- [Skycoin node and wallet](guides/skycoin-wallet.md)

Using the network:

- [VPN](guides/vpn.md)
- [SOCKS5 proxy client](guides/socks5.md)
- [SkyNet port forwarding](guides/skynet.md)
- [Publish a site](guides/publish-a-site.md)
- [Websites that know the visitor's public key](guides/skynet-website-auth.md)
- [Mesh addresses](guides/mesh-addresses.md)
- [The `.dmsg` / `.skynet` resolving proxy](guides/resolving-proxy.md)
- [A `.dmsg` / `.skynet` gateway for your LAN](guides/dmsg-lan-gateway.md)
- [LinuxOnTab over the browser visor](guides/linuxontab.md)
- [Host CX programs on a visor](guides/cx-host.md)
- [Email over skywire](guides/skymail-bridge.md)
- [Standalone skychat](guides/standalone-skychat.md)
- [Skychat channel for Claude Code](guides/skychat-claude-channel.md)
- [Standalone dmsgpty-host](guides/standalone-dmsgpty-host.md)

Command line and network operations:

- [Working with the CLI](guides/cli.md)
- [Controlling a remote visor](guides/remote-visor-cli.md)
- [Transports](guides/transports.md)
- [Multipath routes and routing policies](guides/multipath.md)
- [Manual routing](guides/manual-routing.md)
- [Tuning for privacy or performance](guides/privacy-and-performance.md)
- [DMSG tools and carriers](guides/dmsg-tools.md)
- [Deployment services: health, pprof and logs](guides/deployment-health.md)
- [Running your own deployment](guides/custom-deployment.md)

Maintainers:

- [Testing](guides/testing.md)
- [Creating a release](guides/release.md)

## Apps and packages

The [apps overview](apps-overview.md) lists the apps a visor hosts. These have
pages of their own: [PTY](pty/README.md), [Skychat](skychat/README.md),
[SkyNet](skynet/README.md), [SOCKS5 proxy](skysocks/README.md) and
[VPN](vpn/README.md).

[Packaging](packaging/README.md) covers the Linux packages, automatic updates
and release signatures. The source of the deployment services is under
[`cmd/svc/`](https://github.com/skycoin/skywire/tree/develop/cmd/svc).

## Other resources

- [Skycoin Blog](https://blog.skycoin.com): release notes, protocol updates
  and news
- [Source on GitHub](https://github.com/skycoin/skywire)
- [Telegram](https://t.me/skywire)
- [Skywire Wiki](https://github.com/skycoin/skywire/wiki): operator
  walkthroughs, troubleshooting, package install guides
- [skywire-deployment](https://github.com/skycoin/skywire-deployment): the
  deployment services as separate programs. To host a deployment in one visor,
  see [Running your own deployment](guides/custom-deployment.md).

## Regenerating this site

`docs/skywire/` is generated from the commands by the hidden `skywire doc`
subcommand. Regenerate it after a CLI change:

```bash
make doc-gen
```

The `Docs` GitHub Actions workflow builds the site on every push to `develop`
and deploys it to the `gh-pages` branch. For a local preview at
`http://127.0.0.1:8000`:

```bash
make docs-install-deps   # once, installs mkdocs
make docs-serve
```
