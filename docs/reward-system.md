# Skycoin Reward System

Skycoin rewards are the primary incentive for participation in the skywire network.

This document details the administration of the reward system and distribution of rewards for the skywire network.

User-facing details of this system can be found in the [mainnet rules article](https://github.com/skycoin/skywire/blob/develop/rewards/mainnet_rules.md)

This system replaces the [skywire whitelisting interface](https://whitelist.skycoin.com), and enables the daily distribution of rewards.

### User Participation

Eligible skywire visors based on the criteria outlined in the [mainnet rules](https://github.com/skycoin/skywire/blob/develop/rewards/mainnet_rules.md) may receive rewards when the user sets a reward address; either from the hypervisor UI or from the CLI with:

```
skywire cli reward <account xpub>
```

The reward address is the account xpub (depth 3) of a BIP44 wallet, and each payout goes to a fresh address derived from it. [guides/reward-xpub.md](guides/reward-xpub.md) shows how to create the wallet and find the right xpub. [guides/reward-xpub-gui.md](guides/reward-xpub-gui.md) does it step by step with screenshots of the wallet page.

**NOTE: in order for the setting to persist updates for package-based linux installations, it is recommended to set the reward address in /etc/skywire.conf and run `skywire-autoconfig` to update the setting**

### System Survey `node-info.json`

The reward address is set in a text file called reward.txt inside the local folder specified in the visor's config.

It is possible to view the survey that would be generated with

```
skywire cli survey
```

**Setting the reward address will generate a system survey** inside the local folder called node-info.json.

It should be noted that the system survey generation requires root for many of its fields, but no essential field currently requires root


### Log & Survey Collection

The log collection and [reward processing](#reward-processing) happens hourly via [skywire-reward.service](https://github.com/skycoin/skywire/blob/develop/scripts/rewards/services/skywire-reward.service) - triggered to run hourly by [skywire-reward.timer](https://github.com/skycoin/skywire/blob/develop/scripts/rewards/services/skywire-reward.timer).

The log collection run can be viewed here:
https://theskywirenetwork.net/log-collection

The surveys and transport logs are collected with

```
skywire cli log -s <secret-key-of-survey-whitelisted-public-key>
```

The surveys are only permitted to be collected by `survey_whitelist` keys which are specified in the visor's config.

These `survey_whitelist` keys are specified by the [conf service](https://conf.skywire.skycoin.com) and are fetched / included in the visor's config when the config is generated.

The collected surveys are then checked and backed up.

The following scripts are used by the reward system:

[`getlogs.sh`](https://github.com/skycoin/skywire/blob/develop/scripts/rewards/getlogs.sh) - a wrapper script for survey and transport bandwidth log collection via `skywire cli log`
[`reward.sh`](https://github.com/skycoin/skywire/blob/develop/scripts/rewards/reward.sh) - a wrapper script for reward calculation via `skywire cli rewards`
[`gettps.sh`](https://github.com/skycoin/skywire/blob/develop/scripts/rewards/gettps.sh) - a wrapper script for collecting the transport lists that visors return to the transport setup node
[`testproxies.sh`](https://github.com/skycoin/skywire/blob/develop/scripts/rewards/testproxies.sh) - WIP - a wrapper script for testing curl response time over the skywire socks5 proxy (not used for reward calculation)

### Reward Processing

The rewards are calculated by `skywire cli rewards` with the aid of [`reward.sh`](https://github.com/skycoin/skywire/blob/develop/scripts/rewards/reward.sh) to produce the reward distribution data for the previous day's uptime.

`skywire cli rewards run` does the hourly cycle in one command, and
`skywire cli rewards serve` runs the web interface, the hourly cycle and an
optional Telegram bot in one process. `skywire cli rewards systemd` writes the
systemd units.

### Per-IP and per-machine limits

Both caps are stated once, authoritatively, in the [mainnet rules](https://github.com/skycoin/skywire/blob/develop/rewards/mainnet_rules.md#per-machine-limit)
— including the virtual-machine ineligibility rule and any temporary
exceptions in force. They are deliberately not restated here: the copy that
used to live here had drifted from the rules it was summarising.

## Automation via systemd service

Automation of the hourly log & survey collection is accomplished via systemd service and timer

/etc/systemd/system/[`skywire-reward.service`](https://github.com/skycoin/skywire/blob/develop/scripts/rewards/services/skywire-reward.service)

**Note: change the user and working directory in the above systemd service**

This service is called by a timer which triggers it to run hourly

/etc/systemd/system/[`skywire-reward.timer`](https://github.com/skycoin/skywire/blob/develop/scripts/rewards/services/skywire-reward.timer).


## theskywirenetwork.net

The 'frontend' of the reward system, is currently running at [theskywirenetwork.net](https://theskywirenetwork.net) and relies on the output of certain cli commands

[`skywire cli rewards ui`](https://github.com/skycoin/skywire/blob/develop/pkg/deployment/rewards/server/cmd.go) serves the reward system frontend or user interface - via http and dmsghttp.

The service which runs the reward system UI:
/etc/systemd/system/[`fiberreward.service`](https://github.com/skycoin/skywire/blob/develop/scripts/rewards/services/fiberreward.service)

A wrapper script [`getlogs.sh`](https://github.com/skycoin/skywire/blob/develop/scripts/rewards/getlogs.sh) is used to redirect the output of `skywire cli log` to a file, which is displayed at:

https://theskywirenetwork.net/log-collection

The above endpoint will live-update via streamed html / chunked transfer encoding when the hourly survey and log collection run is ongoing

Here shows links to the reward calculations and distribution data by day:

https://theskywirenetwork.net/skycoin-rewards

on each linked page, the distribution data is displayed with a link to the explorer for that transaction if it was broadcast. Also displayed are the public keys and their reward shares, or the reason why they were not rewarded

The frontend may be run either with flags or by using a conf file such as the following:
fr.conf
```
WEBPORT=80
#DMSGPORT=80
REWARDPKS=('02114054bc4678537e1d07b459ca334a7515315676136dcedeb1fe99eadc4a52bf' '02b390f82db10067b05828b847ddbbf267c7bfb66046e2eb9b01ad81e097da7675' '026ccef9d8c87259579bc002ce1ffcf27ddd0ab1b6c08b39ad842b25e9da321c4f' '026ccef9d8c87259579bc002ce1ffcf27ddd0ab1b6c08b39ad842b25e9da321c4f' '03362e132beb963260cc4ccc5e13b611c30b6f143d53dc3fbcd1fed2247873dcc6')
DMSGHTTP_SK=<reward-system-secret-key>

```

`REWARDPKS` are public keys permitted to access the non public data generated & collected by the reward system; these keys are permitted as well to `POST` the raw transaction to be distributed.



### Reward distribution transaction

The reward system UI is served over dmsghttp. Keys which are whitelisted by the reward system are able to view the collected system surveys and other non-public reward system data. Additionally, these whitelisted keys are permitted to `POST` a signed raw transaction to the reward system, which will be broadcast by the reward system. In this way, it is possible to avoid having funds on the same machine as is running the reward system.

This is done by `skywire cli rewards send`. It checks that the local skycoin node is up and that the reward system is not calculating, prints the day's stats and asks before sending. It builds the transaction from `GET /skycoin-rewards/payout` through the node's wallet API, with the change to an address that has never been used: a new entry for a deterministic wallet, the next unused change address for a bip44 wallet. It checks the transaction pays exactly the payout csv and that the change address has no history, then posts it to `/reward` with the `X-Reward-CSV` header. An encrypted wallet's password is asked on the terminal.

```
SKYENV=/path/to/sendrewards.conf skywire cli rewards send
```

Requests go through the local visor's resolving SOCKS5 proxy (`--proxy`, default `socks5h://127.0.0.1:4445`), so the visor's key must be whitelisted. `--http http://127.0.0.1:8081` uses a `skywire dmsg web` instead. The env file holds

```
WALLET_FILE="<wallet-filename>.wlt"
REWARD_SYS_URL="dmsg://<reward-system-public-key>:80"
```

`--wallet` and `--server` override it, `--node` names the skycoin node (default `http://127.0.0.1:6420`), and `-y/--yes` sends without asking.

### Reward Notifications

When the transaction is broadcast by the reward system, it's transaction ID is recorded by appending a file which is monitored by the reward telegram bot. The telegram bot will then generate a notification in https://t.me/skywire_reward when a change to that file is detected. **Note: this will eventually be supplemented with or replaced by a notification via skychat.**
