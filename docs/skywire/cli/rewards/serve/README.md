# skywire cli rewards serve

[← skywire cli rewards](../README.md)

Runs the reward system UI server ('rewards ui') and the hourly reward
cycle ('rewards run') in one process, in place of the systemd timer.

The unpaid day (yesterday UTC) is calculated at start, then again when an
input may have changed: a pushed survey that differs where the calculation
reads it (after --debounce, so a burst gives one run), a single payout
address that sent coins (looked for on each new block of --skycoin-node,
polled every --watch-interval), each collection (--collect-interval: survey
cleanup and today's bandwidth), and --day-close-delay after midnight UTC.
Every --cycle-interval a check runs too. Each run hashes the inputs first
and writes nothing when they did not change, and a paid day is never
recalculated. Runs never overlap. A run that fails is logged and tried
again at the next trigger or check, and the server keeps serving. /health
reports the cycle under reward_cycle.

The flags are those of 'rewards ui' and 'rewards run', without --date and
--utfile. Paths of the cycle (--lpath, --hist) are relative to --wd.

When TG_BOT_TOKEN and TG_CHAT_ID are set, the telegram bot ('rewards bot')
runs here too, watching <wd>/transactions0.txt.

  ExecStart=/usr/bin/skywire cli rewards serve

## Usage

```
skywire cli rewards serve
```

## Flags

```
      --bind string                  listen address host:port to serve on
                                     (empty host = all interfaces; 127.0.0.1:80 = localhost only) (default ":80")
      --canonical string             canonical domain for SEO, a host that serves these pages directly (e.g. https://haltingstate.net) (default "https://haltingstate.net")
  -D, --dmsg-disc string             dmsg discovery url (default "dmsg://022e607e0914d6e7ccda7587f95790c09e126bbd506cc476a1eda852325aadd1aa:80")
  -d, --dport uint16                 dmsg port to serve (default 80)
  -e, --dsess int                    dmsg sessions (default 1)
      --health-only                  serve only /health endpoint for testing
      --login-chain-flags string     override flags for login chain skycoin daemon subprocess
                                     (default: --block-publisher --localhost-only --download-peerlist=false
                                     --disable-default-peers --disable-csrf --host-whitelist=fiber.skywire.dev)
      --login-node string            login chain node: empty=disabled, 'auto'=auto-setup on localhost:6421,
                                     or URL of external node (e.g. http://localhost:6421)
      --metrics-interval duration    how often the stats pages rebuild their digest of TPD's metrics feed
                                     (each rebuild is a full fill of the feed) (default 3h0m0s)
  -p, --port uint                    port to serve (deprecated: use --bind) (default 80)
  -s, --sk cipher.SecKey             a random key is generated if unspecified
                                      (default 0000000000000000000000000000000000000000000000000000000000000000)
      --skycoin-node string          Skycoin mainnet node URL for reward transaction broadcasts (default "http://127.0.0.1:6420")
      --survey-min-version string    min skywire version a PUSHed survey may report to be stored/eligible
                                     (empty = accept any parseable version; the getlogs.sh prune over log_backups
                                     remains the authoritative floor). Set to the current reward floor to give
                                     visors an accurate eligible/ineligible signal for the hypervisor UI.
  -W, --wd string                    location of dir containing 'log_collection' & reward 'hist' dirs (default "<working-dir>")
  -w, --wl string                    add whitelist keys, comma separated to permit POST of reward transaction to be broadcast
      --loglvl string                [ debug | warn | error | fatal | panic | trace ] (default "info")
  -n, --noarch strings               disallowed architectures, comma separated (default [null,wasm])
      --a1 strings                   allowed arch, comma separated (with --a2, the architectures that qualify) (default [arm64,arm,ppc64,riscv64,loong64,mips,mips64,mips64le,mipsle,ppc64le,s390x])
  -x, --a2 strings                   more allowed arch, comma separated (with --a1, the architectures that qualify) (default [amd64,386])
  -y, --year int                     yearly total rewards per pool (default 408000)
      --lpath string                 path to the surveys (default "log_backups")
  -t, --require-tp                   require minimum transports from hist/YYYY-MM-DD_transports.txt (deprecated — TPD-integrated UT data now gates >= 2 transports inherently; this flag is kept only for historical re-runs of dates before the migration)
  -b, --require-bw                   pay pool 2 by bandwidth from the day's bandwidth file; without it pool 2 repeats pool 1 (default true)
      --no-bw-pool                   recovery mode: skip the bandwidth pool and fold its budget into a doubled presence pool, so pool 2 repeats pool 1
  -B, --min-bw uint                  minimum bandwidth in bytes to qualify (used with --require-bw)
  -S, --sat-exp float                regional saturation exponent (1.0=no derating, 0.5=sqrt, 0=all countries equal) (default 0.5)
      --bw-sat-exp float             bandwidth saturation exponent applied to pool 2 (1.0=strict bytes-proportional, 0.5=sqrt, 0=all senders equal) (default 0.5)
  -H, --hist string                  history directory, read for bandwidth and written with every output (default "hist")
      --skip-collect                 skip the survey cleanup and bandwidth collection (use data already on disk)
      --prune-below-version string   remove surveys whose skywire_version is below this ("auto" = the 14-day reward floor, "" = keep) (default "auto")
      --fetch                        fetch surveys from visors (cli log --survey) instead of only cleaning the surveys visors push
      --minv string                  with --fetch, minimum skywire version to fetch from
      --proxy string                 with --fetch, collect surveys via a dmsgweb SOCKS5 resolving proxy (host:port, e.g. 127.0.0.1:4443)
      --day-close-delay duration     how long after midnight UTC a day's uptimes and bandwidth are final and fetched once more (default 15m0s)
      --rpc string                   RPC server address (env: SKYWIRE_RPC) (default "localhost:3435")
      --no-cxo                       skip CXO subscriber-cache step
      --no-rpc                       skip visor RPC (DmsgHTTP) step
      --no-dmsg                      skip direct DMSG HTTP step
      --config string                path to a JSON file with the CLI's dmsg identity + bootstrap (see clirpc.FetchConfig)
      --cycle-interval duration      fallback check: hash the inputs and recalculate when they changed (default 1h0m0s)
      --collect-interval duration    how often to clean the surveys and collect today's bandwidth (default 3h0m0s)
      --debounce duration            how long a changed survey waits before the recalculation, so a burst gives one (default 1m0s)
      --watch-interval duration      how often to look for a new block and re-check the unpaid day's single payout addresses (default 30s)
```

## Global Flags

```
  -h, --help              show help menu
      --jq string         filter JSON output through a jq/gojq expression (implies --json)
      --json              print output as JSON
      --shape             print the output schema skeleton (zero values, all fields) instead of data
      --timeout int       RPC timeout in seconds (0 = unlimited) (default 30)
      --tui               browse commands and help interactively
      --via auto://<pk>   remote visor target — auto://<pk> (skynet, then dmsg after 5s), `dmsg://<pk>`, `skynet://<pk>` or `hv://<pk>` (a visor attached to the local hypervisor)
```

---
_Generated by `skywire doc` — do not edit by hand._
