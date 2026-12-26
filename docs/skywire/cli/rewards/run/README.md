# skywire cli rewards run

[← skywire cli rewards](../README.md)

Performs the hourly reward cycle of skywire-reward.service in one process:

  1. Clean the surveys visors push (cli log --no-fetch --prune-below-version auto)
  2. Collect today's bandwidth (cli rewards bw-collect)
  3. Stop if hist/<date>.txt shows the date's rewards were already sent
  4. Fetch the TPD uptimes for the date into hist/<date>_ut.txt, hist/<date>_ut.json
     and hist/uptimes.json (as cli ut tpd --since <date> --until <date>), unless
     the file was written after the day closed (--day-close-delay after midnight UTC).
     Once the day closed, collect its bandwidth once more so the file holds all of it.
  5. Calculate with the same code as the bare 'rewards' command
  6. Write hist/<date>_{ineligible.csv,shares.csv,rewardtxn0.csv,stats.txt}
     and the per-pool files

The date defaults to yesterday in UTC, as the service runs with TZ=UTC.
The calculation flags default to what the reward script passes (-b -B 0 -p log_backups).

  ExecStart=/usr/bin/skywire cli rewards run

## Usage

```
skywire cli rewards run
```

## Flags

```
  -s, --loglvl string                [ debug | warn | error | fatal | panic | trace ] (default "info")
  -d, --date string                  date for which to calculate reward (default "2026-12-25")
      --skycoin-node string          skycoin node API used to find unused xpub reward addresses (default "http://127.0.0.1:6420")
  -n, --noarch strings               disallowed architectures, comma separated (default [null,wasm])
  -w, --a1 strings                   allowed arch, comma separated (with --a2, the architectures that qualify) (default [arm64,arm,ppc64,riscv64,loong64,mips,mips64,mips64le,mipsle,ppc64le,s390x])
  -x, --a2 strings                   more allowed arch, comma separated (with --a1, the architectures that qualify) (default [amd64,386])
  -y, --year int                     yearly total rewards per pool (default 408000)
  -p, --lpath string                 path to the surveys (default "log_backups")
  -t, --require-tp                   require minimum transports from hist/YYYY-MM-DD_transports.txt (deprecated — TPD-integrated UT data now gates >= 2 transports inherently; this flag is kept only for historical re-runs of dates before the migration)
  -b, --require-bw                   pay pool 2 by bandwidth from the day's bandwidth file; without it pool 2 repeats pool 1 (default true)
      --no-bw-pool                   recovery mode: skip the bandwidth pool and fold its budget into a doubled presence pool, so pool 2 repeats pool 1
  -B, --min-bw uint                  minimum bandwidth in bytes to qualify (used with --require-bw)
  -S, --sat-exp float                regional saturation exponent (1.0=no derating, 0.5=sqrt, 0=all countries equal) (default 0.5)
      --bw-sat-exp float             bandwidth saturation exponent applied to pool 2 (1.0=strict bytes-proportional, 0.5=sqrt, 0=all senders equal) (default 0.5)
  -H, --hist string                  history directory, read for bandwidth and written with every output (default "hist")
  -u, --utfile string                uptime file to calculate from instead of fetching hist/<date>_ut.txt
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
      --sk cipher.SecKey             secret key for the CLI-owned dmsg client (random if unset; prefer --config to avoid shell-history leak) (default 0000000000000000000000000000000000000000000000000000000000000000)
      --config string                path to a JSON file with the CLI's dmsg identity + bootstrap (see clirpc.FetchConfig)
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
