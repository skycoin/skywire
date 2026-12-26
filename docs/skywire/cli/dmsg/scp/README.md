# skywire cli dmsg scp

[← skywire cli dmsg](../README.md)

scp — copy files and folders between this machine and a remote
visor. Either the sources or <dst> must start with the visor, as
`<pk>:path` or `<name>:path`. A name is a contact (skywire cli contacts)
or the hostname of a visor attached to your hypervisor. Write ./ before a
local file name that has a colon.

Examples:
  skywire cli scp ./local.bin <pk>:remote.bin       (upload)
  skywire cli scp <pk>:remote.bin ./local.bin       (download)
  skywire cli scp ./local.bin prod02:remote.bin     (by name)
  skywire cli scp a.txt b.txt prod02:notes          (several files)
  skywire cli scp 'prod02:logs/*.log' .             (wildcard)
  skywire cli scp -r ./photos prod02:               (folder)

<dst> is the name of the copy. It is a folder to copy into when it exists as
one, ends with a slash, or there is more than one thing to copy, and is made
when it is missing. A source that ends with /. means what is in the folder.

Put quotes around a remote wildcard, so your own shell leaves it alone. As in a
shell, * does not match names that start with a dot. -r leaves out links to
folders and names them. Remote wildcards and remote folders need 1.3.139 or
newer on the other visor.

The remote path is interpreted relative to the host's configured
rootDir — absolute paths and `..` are rejected by the wire
parser. No size cap — large transfers stream through the underlying
transport without buffering the whole payload in memory.

Transport selection (--transport):
  - auto    (default) the local visor's VisorSCP RPC tries skynet
            first and uses dmsg when no skynet route comes up within
            5 seconds. Falls back to standalone dmsg when no visor is
            reachable on --rpc.
  - dmsg    standalone dmsg path — the CLI bootstraps its own
            dmsg.Client and dials peer:port directly. Works without
            a local visor.
  - skynet  routes the transfer over the skywire router via the
            visor's VisorSCP RPC. Requires a local visor with
            appnet TypeSkynet registered.
  - tcp     not supported yet (there is no dmsgscp TCP host); asking
            for it errors rather than silently falling back.

--standalone forces the standalone-dmsg client path (same as
--transport dmsg, but explicit) even when a local visor is reachable.

Target grammar — the PK-bearing arg may also carry a scheme, which
selects the transport (and must agree with an explicit --transport):
  skywire cli scp ./f skynet://<pk>:remote.bin   (upload over skynet)
  skywire cli scp dmsg://<pk>:remote.bin ./f     (download over dmsg)
A bare <pk>:path keeps using --transport.

Identity: --sk gives the standalone dmsg client a stable PK so the
host's whitelist can authorize it. Without --sk you get a fresh
random PK each invocation and the host will reject you unless its
whitelist has been wide-opened. Identity only matters for the
standalone dmsg path; the VisorSCP RPC uses the visor's own PK.

In a terminal, the percent, speed and time left show while it copies.

A copy replaces a file of the same name. With -i the download of a single file
asks first.

Ctrl-C stops the copy, also when the visor does the copying. An
interrupted download leaves no partial file.

## Usage

```
skywire cli dmsg scp <src>... <dst>
```

## Flags

```
  -s, --sk cipher.SecKey   secret key for the standalone dmsg client (random if unset) (default 0000000000000000000000000000000000000000000000000000000000000000)
  -p, --port uint16        remote dmsg port for the dmsgscp host (default 23)
  -t, --timeout duration   no-progress (idle) timeout: the transfer aborts only after this long with ZERO bytes moving — a progressing transfer of any size never times out (the payload is not capped by total duration) (default 1m0s)
      --transport string   transport: auto (the local visor tries skynet for 5s, then dmsg; standalone dmsg without a visor) | dmsg | skynet | tcp (not supported yet) (default "auto")
  -r, --recursive          copy folders with all that is in them
  -i, --interactive        ask before a download replaces a file
      --standalone         force the standalone-dmsg client path (skip the visor RPC); needs --sk for a stable identity
      --visor-key          via-visor transports run under the visor's own identity; standalone uses --sk (see help) (default true)
      --rpc string         local visor RPC server address (env: SKYWIRE_RPC). Used for skynet / auto transports. (default "localhost:3435")
  -l, --loglvl string      [ debug | warn | error | fatal | panic | trace | info ] (default "fatal")
```

## Global Flags

```
  -h, --help              show help menu
      --jq string         filter JSON output through a jq/gojq expression (implies --json)
      --json              print output as JSON
      --shape             print the output schema skeleton (zero values, all fields) instead of data
      --tui               browse commands and help interactively
      --via auto://<pk>   remote visor target — auto://<pk> (skynet, then dmsg after 5s), `dmsg://<pk>`, `skynet://<pk>` or `hv://<pk>` (a visor attached to the local hypervisor)
```

---
_Generated by `skywire doc` — do not edit by hand._
