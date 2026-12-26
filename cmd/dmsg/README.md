# skywire dmsg

DMSG (Direct Messaging) is Skywire's relay-based encrypted messaging
network. `skywire dmsg` holds the standalone dmsg tools: `conf`, `curl`,
`disc`, `http`, `ip`, `self-ping`, `server`, `socks` and `web`. They
need no running visor. The [guide](../../docs/guides/dmsg-tools.md)
explains which one to use.

Command-line documentation lives at
[/docs/skywire/dmsg/README.md](../../docs/skywire/dmsg/README.md) and is
generated from the live cobra tree — run `skywire doc` from the repo
root to regenerate.

Per-binary deep documentation (HTTP endpoints, protocol notes, etc.)
remains under each sub-binary's own directory, for example
[dmsg-discovery/](dmsg-discovery/README.md) or
[dmsgweb/](dmsgweb/README.md).
