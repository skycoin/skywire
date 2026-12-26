# Skywire reward system, operations

How the daily reward system runs on the reward host. The rules are in
[mainnet_rules](mainnet_rules.md). Everything here is part of the `skywire`
binary.

`skywire cli reward` is for node operators, to set or read a reward address.
`skywire cli rewards` is for the reward host, and this page is about that one.

## The short version

```
skywire cli rewards serve
```

This runs the web pages, takes in the surveys and calculates the rewards, all in
one process. To install it as a systemd service in the reward directory:

```
skywire cli rewards systemd --serve --path <reward dir> --user <user>
```

Without `--serve` the same command writes the older set of units, which is a web
server (`rewards ui`) and a timer that runs `rewards run` every hour.

## One daily cycle

```
visors push surveys             ──► log_backups/<pk>/node-info.json
bandwidth from the TPD          ──► hist/<date>_bandwidth.json
uptime from the TPD             ──► hist/<date>_ut.txt, hist/<date>_ut.json
calculate                       ──► hist/<date>_{ineligible.csv,shares.csv,rewardtxn0.csv,stats.txt}
send the transaction            ──► hist/<date>.txt   (the day is paid)
```

`rewards run` does the first four steps once, for yesterday in UTC. `rewards
serve` does them whenever an input changed. Neither touches a day whose
`hist/<date>.txt` exists.

The uptime and the bandwidth of a day are fetched once more 15 minutes after
midnight UTC, so that they hold the whole day.

| Command | What it does |
|---|---|
| `skywire cli rewards serve` | web pages and cycle in one process |
| `skywire cli rewards run` | one full cycle |
| `skywire cli rewards` | only the calculation, from files on disk |
| `skywire cli rewards bw-collect` | only the bandwidth |
| `skywire cli rewards ui` | only the web pages and the survey intake |
| `skywire cli rewards send` | build and send the transaction of the oldest unpaid day |
| `skywire cli rewards bot` | Telegram notifications |

`rewards serve` also runs the bot when `TG_BOT_TOKEN` and `TG_CHAT_ID` are set.
Its `/health` shows the state of the cycle under `reward_cycle`.

## Surveys

### Visors push them

A visor with a reward address and a `reward_system_dmsg` in its config asks the
reward system once an hour which survey it holds
(`GET /node-info/stored-checksum`), and sends its survey (`POST /node-info`) when
that differs. A new reward address is pushed at once. The code is in
`pkg/visor/reward_push.go`.

The reward system stores a survey only under the public key that sent it, which
dmsg has checked. It answers whether the visor is eligible, and the hypervisor
page shows that. `--survey-min-version` refuses surveys of older versions.

### Fetching them

`skywire cli log` can fetch the surveys instead. `rewards run --fetch` does that
as part of the cycle. A proxy that already has dmsg sessions makes it faster and
misses fewer visors. Run one with a key that is on the survey whitelist:

```
skywire dmsg web -q 4443
skywire cli rewards run --fetch --proxy 127.0.0.1:4443
```

### The version rule

The version is checked on the surveys, not in the calculation. Each cycle deletes
the surveys below the minimum version (`--prune-below-version auto`), which is
the newest release that is at least 14 days old. Do not turn this off.

## Checking a calculation

Work on a copy of the inputs of a past day, never on the live `hist/`. The copy
must not contain `hist/<date>.txt`, or nothing is calculated.

```
skywire cli rewards run --date <YYYY-MM-DD> --skip-collect -u <copy>/hist/<date>_ut.txt -H <copy>/hist -p <copy>/log_backups
```

Then compare `hist/<date>_rewardtxn0.csv` in the copy with the live one.

## A visor was not paid

If a visor had enough uptime and was not paid, look in this order:

1. **No survey.** There is no `log_backups/<pk>/node-info.json`, and
   `hist/<date>_ineligible.csv` says `survey not found`. The visor did not push
   one, or its version is too old.
2. **Not eligible.** `hist/<date>_ineligible.csv` gives the reason.
3. **Shared address or machine.** More than 8 visors behind one IP address share
   8 shares, and visors on one machine share one. A share gets smaller, but not
   zero.
