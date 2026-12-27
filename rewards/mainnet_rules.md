![skywire logo](https://user-images.githubusercontent.com/26845312/32426764-3495e3d8-c282-11e7-8fe8-8e60e90cb906.png)

# Skywire Reward Eligibility Rules

**We have transitioned to a new system with daily reward distribution**


* The rules in this article may change at any time, depending on if there are problems
* We will attempt to address any issues reported via [@skywire](https://t.me/skywire) Telegram channel
* Reward corrections are not possible after the rewards for a day have been distributed.

The required minimum Skywire version will be incremented periodically.

## Introduction

<div align="center"><em> Updates to this article will be followed by a notification via the <a href="https://t.me/SkywirePSA">official Skywire PSA channel</a> on Telegram.</em>
</div>
<br>

All information about rewards will be published here. Please ask for clarification in the [@skywire](https://t.me/skywire) Telegram channel if some things appear to not be covered.

Please join [@SkywirePSA](https://t.me/SkywirePSA) for public service announcements (PSA) regarding the skywire network, update notices, changes to this article, etc.

Reward distribution notifications are on telegram [@skywire_reward](https://t.me/skywire_reward).

Information about reward distribution as well as other metrics for the skywire network can be found at [reward.skywire.dev](https://reward.skywire.dev)

# Reward Pools

816000 Skycoin are distributed annually to those visors which meet the minimum uptime and the other requirements listed below, in two equally sized reward pools.

A total of up to ~1117.808 Skycoin __per pool__ are distributed daily in non leap-years.

A total of up to ~1114.754  Skycoin __per pool__ are distributed daily in leap-years.

## Pool 1: Presence

The presence pool reward for a day is evenly divided among all eligible visors on the basis of having met uptime and other requirements for the previous day, with IP and MAC address deduplication applied. All architectures are eligible for the presence pool.

Regional saturation scaling is applied to the presence pool to promote geographic diversity. See [Regional Saturation Scaling](#regional-saturation-scaling) for details.

## Pool 2: Bandwidth

The bandwidth pool reward for a day is distributed based on the amount of transport bandwidth each visor **sent** during the previous day — sender-pays. A visor accrues bandwidth credit for the bytes it transmitted on each transport, with its per-edge sent counter capped by the counterparty's reported recv so a one-sided inflation cannot pump credit. Only visors whose sender-side total exceeds a minimum threshold are eligible for the bandwidth pool.

The pool is divided using a **per-IP** scaling of sent bytes. Each IP's total sent bandwidth is first aggregated across all visors at that IP; the IP then contributes `ip_total ^ exponent` to the network weight; each visor at the IP receives a slice of that contribution proportional to its share of the IP's bytes:

```
ip_total        = sum(sent_bytes_of_each_visor_at_ip)
visor_weight    = (visor.sent_bytes / ip_total) * (ip_total ^ bandwidth_exponent)
                = visor.sent_bytes * (ip_total ^ (bandwidth_exponent - 1))
visor_share     = visor_weight / sum(all visor_weights)
visor_reward    = visor_share * pool_2_budget
```

With the default exponent of `0.5`, a 100× bandwidth lead by one IP over another produces only a ~10× share advantage — preventing any single high-throughput IP from dominating the pool while still rewarding heavier senders more than lighter ones. Setting the exponent to `1.0` reverts to strict bytes-proportional distribution; `0` gives every contributing IP equal total weight (divided proportionally among its senders).

**Why per-IP?** Splitting one visor's traffic across many PKs at the same IP — or pointing those PKs at different skycoin addresses — does not change the IP's `ip_total`, so it does not change the IP's contribution to the pool. PK / address multiplication at a single IP is therefore neutral; the only way to earn more pool 2 is to actually send more bandwidth, or to send from more distinct IPs.

Each transport edge is evaluated independently: a visor earns bandwidth credit for what it sent regardless of whether the counterparty is also reward-eligible. Credit only flows to the sender, so an ineligible peer was never going to receive a share — its eligibility is not checked.

Visors which do not meet the minimum bandwidth threshold will still receive rewards from the presence pool, but will not receive any share of the bandwidth pool. In practice the effective floor is also bounded by Skycoin's 6-decimal precision: any visor whose share of the day's bandwidth pool would round to less than `0.000001` SKY receives nothing for the day, even if its sent bytes cleared the configured minimum threshold.

The bandwidth considered for this pool excludes same-LAN transports (where both edges share the same external IP address).

## Rules & Requirements

To receive Skycoin rewards for running skywire, the following requirements must be met:


* [1)](#1-version) **Minimum skywire [version](#1-version)** — the newest release published at least two weeks ago, see the [Version](#1-version) section

* [2)](#uptime) **75% [uptime](#uptime) per day** minimum is required to be eligible to receive rewards

* [3)](#deployment) Visors must be running on **[the skywire production deployment](#deployment)** with a config that is updated on every version. No default keys or addresses of this configuration may be removed - but you can add keys where applicable.

* [4)](#per-machine-limit) **Only 1 (one) visor per machine** - virtual machines are ineligible

* [5)](#per-ip-limit) **Up to 8 (eight) visors may each receive 1 (one) reward share per location (ip address)** - with 8 shares divided between all visors at that ip address which achieved the minimum uptime.

* [6)](#skycoin-address) **A valid [reward account xpub](#skycoin-address)** must be set for the visor. A single address is accepted only with an explicit opt-in, and from November 15, 2026 only while it has never sent coins

* [7)](#connection-to-dmsg-network) The visor must be **[connected to the DMSG network](#connection-to-dmsg-network)**

* [8)](#transportable) **[Transports](#transportable) can be established to the visor**

* [9)](#transports) **The visor has at least 2 [Transports](#transports)** observed at some point during the same period as uptime (checked hourly)

* [10)](#transport-setup-node) **The visor responds to [Transport Setup-Node requests](#transport-setup-node)**

* [11)](#routability-and-ping-latency) **The visor can have routes established to it & responds to [pings](#routability-and-ping-latency) over routes**

* [12)](#transport-bandwidth-and-metrics) **The visor reports [transport bandwidth](#transport-bandwidth-and-metrics) to the transport discovery** on transport re-registration - the basis for bandwidth-based rewards

* [13)](#survey) **The visor produces a [survey](#survey)** when queried over dmsg by any keys in the survey_whitelist array by default


### Deployment Changes and the dmsghttp-config

The dmsghttp-config is the default — and currently the only supported — visor config. It is generated automatically via:
```
skywire cli config gen
```

In order to bootstrap the visor's connection to the dmsg network (via TCP connection to an individual dmsg server), the dmsghttp-config.json is provided with the skywire binary release. All production deployment services are then reached by the visor over the dmsg network.

In the instance that the skywire production deployment changes — specifically the dmsg servers:
* it will be necessary to update to the next version or package release which ships an updated dmsghttp-config.json,

  OR

* it will be necessary to manually update the dmsghttp-config.json provided by your skywire installation.

Currently, **there is no mechanism for updating the dmsghttp-config.json which does not require an http request** — a request which may be blocked depending on region.

If the visor cannot reach any of the dmsg servers listed in its dmsghttp-config.json, it will not connect to the dmsg network. The reward system will then be unable to collect the visor's survey, and the visor will not accumulate uptime — both prerequisites for reward eligibility.

As a consequence: visors in regions where http requests are blocked (e.g. China) may need the **latest release of the package** rather than only the latest binary, unless the dmsghttp-config.json is updated manually within the installation.

## Verifying Requirements & Eligibility

### 1) Version

View the version of skywire you are running with:
```
skywire cli version --local
```

NOTE: the uptime tracker and other services consider the visor's config version - not the actual binary version.

It is expected that the visor's config is re-generated on every update in order to include any config changes which may have been introduced

The minimum version is the newest release that was published at least two weeks ago. Each new release becomes required two weeks after it is published, so there is no separate announcement of an update deadline. The [releases page](https://github.com/skycoin/skywire/releases) shows the publish dates.

The dated deadlines below were used before the two week rule and are kept for reference only:


**Reward eligibility after 02-01-2026 requires Skywire v1.3.33**

Requirement established 01-04-2026

Rewards Cutoff date for updating 02-01-2026

**Reward eligibility after 02-25-2026 requires Skywire v1.3.34**

Requirement established 02-10-2026

Rewards Cutoff date for updating 02-25-2026

**Reward eligibility after 03-20-2026 requires Skywire v1.3.36**

Requirement established 03-06-2026

Rewards Cutoff date for updating 03-20-2026

**Reward eligibility after 04-18-2026 requires Skywire v1.3.40**

Requirement established 04-04-2026

Rewards Cutoff date for updating 04-18-2026

**Reward eligibility after 04-19-2026 requires Skywire v1.3.41**

Requirement established 04-05-2026

Rewards Cutoff date for updating 04-19-2026

**Reward eligibility after 04-23-2026 requires Skywire v1.3.42**

Requirement established 04-09-2026

Rewards Cutoff date for updating 04-23-2026

**Reward eligibility after 04-23-2026 requires Skywire v1.3.43**

Requirement established 04-09-2026

Rewards Cutoff date for updating 04-23-2026

**Reward eligibility after 05-09-2026 requires Skywire v1.3.47**

Requirement established 04-25-2026

Rewards Cutoff date for updating 05-09-2026

**Reward eligibility after 05-22-2026 requires Skywire v1.3.50**

Requirement established 05-08-2026

Rewards Cutoff date for updating 05-22-2026

**Reward eligibility after 06-10-2026 requires Skywire v1.3.59**

Requirement established 05-27-2026

Rewards Cutoff date for updating 06-10-2026

### Uptime

The day (UTC) is divided into 288 slots of 5 minutes. A slot counts when the visor reported at least once in it, and the uptime of the day is the share of its slots that count. 75% is 216 slots, or 18 hours. Reporting more often does not raise it.

The rewards system reads from the **transport-discovery integrated uptime tracker**. The same data shape is served by three deployment services:

| Service | Host |
|---|---|
| Transport-discovery (used by rewards) | `tpd.skywire.skycoin.com` |
| DMSG-discovery | `dmsgd.skywire.skycoin.com` |
| Service-discovery | `sd.skycoin.com` |

**Querying these endpoints directly over plain HTTP is discouraged and will be deprecated.** Use the `skywire cli ut` subcommands, which fetch over the deployment's DMSG path and cache the response locally:

```
skywire cli ut tpd     # transport-discovery (rewards source)
skywire cli ut mdisc   # dmsg-discovery
skywire cli ut sd      # service-discovery
```

Check uptime for a specific visor (any subcommand works the same way):

```
skywire cli ut tpd -k <public-key>
```

For your locally-running visor:

```
skywire cli ut tpd -k $(skywire cli visor pk)
```

Pass `--v v2` for the short response (`{ pk, on, version, daily: {YYYY-MM-DD: "pct"} }`). The default is v3, which adds a per-5-minute bitmap. `skywire cli ut tpd graph` renders it as 24 hourly blocks.

Additional useful flags (run `skywire cli ut tpd --help` for the full list):

- `-n / --min-daily N` — only visors whose worst daily uptime is ≥ N percent
- `--min-version vX.Y.Z` — only visors at that version or newer
- `-d / --days N` — include the N most-recent days (default: latest only)
- `--date YYYY-MM-DD` — only include data for a specific day
- `-l / --list-versions` — show the PK→version distribution

Example v2 output for two visors:

```
[
  {
    "pk": "02001319d25a66609b64cc389bd0dcee6d5b4ab93bd139186c47d1d6cbe955e7e1",
    "on": false,
    "version": "v1.3.30",
    "daily": {
      "2025-01-03": "86.11",
      "2025-01-05": "88.89",
      "2025-01-06": "100.00",
      "2025-01-07": "100.00",
      "2025-01-08": "87.15"
    }
  },
  {
    "pk": "02006214d489aee383dc14dea22d1c308a547520f545b914c1e476a7a87064e77b",
    "on": true,
    "version": "v1.3.30",
    "daily": {
      "2025-01-03": "100.00",
      "2025-01-04": "100.00",
      "2025-01-05": "100.00",
      "2025-01-06": "100.00",
      "2025-01-07": "95.14",
      "2025-01-08": "99.65",
      "2025-01-09": "71.18"
    }
  }
]
```

### Architecture

All computer hardware and architectures are eligible for both reward pools.

### Deployment

The deployment your visor is running on can be verified by comparing the services configured in the visor's .json config against [deployment/services-config.json](https://github.com/skycoin/skywire/blob/develop/deployment/services-config.json) in the skywire repository

```
cat /opt/skywire/skywire.json
```

The visor reports its services in the survey. A visor whose dmsg discovery, transport discovery, address resolver, route finder or service discovery is not the production one gets no reward. The same applies when all production keys were removed from the route setup nodes, the transport setup nodes or the survey whitelist.

The service configuration will be automatically updated any time a config is generated or regenerated.

Compare the dmsghttp-config of your current installation with the dmsghttp-config on the develop branch of [github.com/skycoin/skywire](https://github.com/skycoin/skywire) — the dmsghttp-config is the default config and is used by every visor on the production deployment.

The same data in a different format is listed by `skywire cli svc dmsgd all-servers`, which queries the dmsg discovery over dmsg. Ensure that the dmsghttp-config.json in your installation has the same ip addresses and ports for the dmsg server keys.

The data from the dmsg discovery should be considered authoritative or current.

### Per Machine Limit

Virtual machines are not eligible for rewards, as there is no way to limit the number of instances of skywire running on the same machine if they are running in virtual machines.

The visor is determined to be running on a virtual machine if a `hypervisor` is listed in it's survey such as `kvm`, `xenhvm`, or `hyperv` - (not to be confused with a skywire hypervisor). Besides the CPU, the survey checks the DMI strings and the device tree, which also find virtual machines on arm.

Multiple instances of skywire which are otherwise determined to be running on the same machine will have one reward share divided between all the skycoin reward addresses which are set for those visors. Visors are on the same machine when they share a mac address, or the kernel boot id in their survey. Containers on one machine share its kernel, so they share one reward share. Android visors at the same ip address that report the same model, memory and storage are counted as one phone.

### Per IP Limit

A maximum of 8 reward shares per ip address is divided between all visors which made uptime at a given ip address.

For example, if 9 visors at a given ip address meet the minimum uptime requirement, the reward share for each visor will be 8/9ths of a share (~0.8888) which sum to a total of ~7.99999 shares.

For calc dates in June 2026 only, the cap was temporarily 12 shares.

The ip address is the one a deployment dmsg server saw the visor connect from. The server signs it, and the visor puts the signed answer in its survey as `ip_proof`. A visor running a release after v1.3.113 is not eligible unless its survey has a valid `ip_proof`. The proof must be for the visor's own key, from a dmsg server in the deployment, and no more than 48 hours older than the reward day. For v1.3.113 and earlier, which do not send a proof, the ip address in the survey is used, until the minimum version passes v1.3.113.

### Regional Saturation Scaling

To incentivize geographic diversity of the skywire network, a regional saturation scaling factor is applied to each visor's presence share. The factor is a per-visor multiplier (not a country-pot allocation) and depends only on the number of unique IP addresses in the visor's country.

For each qualifying visor:

```
visor.share *= unique_ips_in_country ^ (exponent - 1)
```

The default exponent is 0.5, so each visor's per-country scale is `1/sqrt(unique_ips_in_country)`. After scaling, all per-visor shares are renormalized to the daily presence pool.

This means:
- A country's **total** reward grows linearly with the number of qualifying visors (subject to the per-IP cap), so adding visors 2..cap at an existing IP does not dilute the rewards of existing visors at that IP
- The **per-visor** reward in a country shrinks as that country accumulates more unique IPs — single-IP countries see the highest per-visor reward, providing a growth incentive in under-represented regions
- No country is excluded from rewards — all eligible visors receive rewards regardless of location

**Example:** If Country A has 100 unique IPs and Country B has 1 unique IP, at the default exponent 0.5:
- Country A's per-visor scale: `100^(0.5-1) = 100^(-0.5) = 0.1`
- Country B's per-visor scale: `1^(0.5-1) = 1.0`
- Country B's single visor is worth approximately 10× more (per-visor) than each visor in Country A

The geographic location of each visor is determined by GeoIP lookup of the visor's IP address using the embedded MaxMind GeoLite2-City database at the country level.

The exponent can be adjusted via the `--sat-exp` flag (default 0.5):
- `1.0` disables regional saturation scaling entirely (all visors have the same per-country scale of 1)
- `0.5` (default) gives `1/sqrt(N)` scaling — balances the diversity incentive against runaway per-visor extremes
- Lower exponents (e.g. 0.4) strengthen the discount on dense-IP countries; higher exponents (e.g. 0.7) soften it

### Skycoin Address

Rewards are paid to an account xpub. This is the default and the recommended choice. The reward system derives a fresh address from the xpub for each payment, so the rewards a visor earns are not all visible on one address and are not linked when they are spent. Each payment goes to the next address of the xpub that has never received coins, after the last one paid. A wallet shows a payment only once it has scanned past its last address. `skywire skycoin daemon` and `skywire skycoin web --wallet-dir` scan on their own. In any other wallet, or when a payment shows on the explorer but not in the wallet, use **Scan addresses** in the wallet's options or `skywire skycoin cli walletScanAddresses <wallet-file> -n 20`.

A single skycoin address can be set only with an explicit opt-in, `skywire cli reward <address> --accept-risk` or the risk checkbox in the hypervisor UI. The visor refuses an address that has already sent coins, and refuses to set one when it cannot ask a skycoin node. From the reward day of November 15, 2026, a single address earns rewards only while it has never sent coins. From then on, a visor whose single address has sent coins is ineligible ("Reward address has sent coins") and its share is divided among the other eligible visors, so send from it only after switching to an xpub. Rewards are never sent to a single address that has sent coins. This is checked again when a day's rewards are sent, which can be days after they were calculated, and a payout to an address that has sent coins in between is skipped.

The single address opt-in is temporary. It is there until hardware wallet firmware can export an account xpub. After that only xpubs will be accepted.

Use the **account** xpub of a BIP44 wallet (depth 3). The [reward xpub guide](https://github.com/skycoin/skywire/blob/develop/docs/guides/reward-xpub.md) shows how to make the wallet and which xpub to copy. The hypervisor UI has a Wallet page (`http://127.0.0.1:8000/#/wallet`) that makes the wallet in the browser. In the Skycoin desktop wallet, skycoin-web or the Wallet page it is shown for the wallet as "Account xPub", next to the two chain xpubs. `skywire skycoin cli verifyXpub <xpub>` prints the depth. A chain xpub (depth 4) is not accepted, because the addresses derived from it are not ones its wallet shows. `skywire cli reward` and the hypervisor UI list the first addresses of the xpub that is set, which should match the first addresses of the wallet.

Set it from the cli:

```
skywire cli reward <account-xpub>
```

or in the hypervisor UI.

On a linux package install, setting it this way on a running visor also saves it as `REWARDSKYADDR` in `/etc/skywire.conf`, so a config regeneration on restart or update keeps it. There is no need to edit that file by hand.

When the visor is not running, set it with

```
sudo skywire autoconfig --rewardaddr <account-xpub>
```

This writes `REWARDSKYADDR` to `/etc/skywire.conf`, creating the file if it does not exist, and starts the visor. You can also edit that line yourself and then run `sudo skywire autoconfig`.

### Connection To DMSG Network

For any given visor, the system hardware survey and transport setup-node survey are collected **hourly** by the reward system over dmsg.

This can be verified by examining the visor's logging:

![image](https://github.com/skycoin/skywire/assets/36607567/eb66bca1-fc9e-4c80-a38a-e00a73f675d0)

```
[DMSGHTTP] 2024/10/09 - 22:31:45 | 200 |        47.2µs |                 | 03714c8bdaee0fb48f47babbc47c33e1880752b6620317c9d56b30f3b0ff58a9c3:51405 | GET      /health
[DMSGHTTP] 2024/10/09 - 22:31:46 | 200 |     193.325µs |                 | 03714c8bdaee0fb48f47babbc47c33e1880752b6620317c9d56b30f3b0ff58a9c3:51457 | GET      /node-info
```

Bandwidth data is reported separately by each visor to the transport discovery on transport re-registration — it is no longer collected from the visor over dmsg as a per-day CSV. See [Transport Bandwidth and Metrics](#transport-bandwidth-and-metrics).

The collected surveys should be visible in the survey index here:

[reward.skywire.dev/log-collection/tree](https://reward.skywire.dev/log-collection/tree)

An example of one such entry:
```
├─┬025e3e4e324a3ac2771e32b798ca3d8859e585ac36938b15a31d20982de6aa31fc
│ ├──health.json     Age: 13m5s {"build_info":{"version":"v1.3.21","commit":"5131943","date":"2024-04-13T15:03:26Z"},"started_at":"2024-05-07T08:52:09.895919222Z"}
│ ├──node-info.json          "v1.3.21"
│ └──tp.json         Age: 6m56s []
```

Note: the system survey (node-info.json) will only exist if the reward address is set.

If your visor is not generating such logging or errors are indicated, please reach out to us on telegram [@skywire](https://t.me/skywire) for assistance

### Transportable

It is not required that a visor run any service, such as a vpn or socks5 proxy server, which permits direct access to the internet from your ip address.
However, it is required that the visor is able to act as a hop along a route.
A module is active at runtime which checks that transports may be established to that visor - the visor creates a dmsg transport to itself every few minutes to ensure transportability.
If it's not possible to create a dmsg transport to the same visor after three attempts,the visor will shut down automatically.
**It is expected that the visor will be restarted by a process control mechanism if the visor shuts down for any reason.**
In the officially supported linux packages, systemd will restart the visor if it stops; regardless of the exit status of the process.

### Transports

To be useful for routing traffic, a visor must have a minimum of 2 transports, observed at some point during which the uptime is being considered. Two of the visor's transports must also be confirmed that day: not dmsg transports, with the visor at the other end on a different IP or machine, and with that visor reporting traffic on the transport to the transport discovery. A transport only the visor itself reports does not count.

Note that this requirement depends on at least 2 public visors being online on the network at all times, and that your visor is running with public autoconnect logic enabled (which is the default).

in the instance that the visor does not have transports, it is recommended to manually create transports to the two public visors with the most transports, which can be observed with:

```
skywire cli pv -t
```

### Transport Setup Node

The visor must respond to transport setup-node requests. The transport setup-nodes configured for the visor are included in the survey and verified as an eligibility requirement for rewards.

Routes are established through the network via setup-nodes. When a setup-node contacts your visor to establish a route, the visor must accept and process the request. Visors which do not have the correct setup-nodes configured, or which are unable to respond to setup-node requests, are not eligible for rewards.

### Routability and Ping Latency

The visor must be route-able over existing transports and respond to pings. There is no minimum latency requirement, as the measurement is relative to where it is being measured from.

Transport latency is measured automatically when transports are established. If the initial measurement fails (e.g., due to a busy remote visor), the visor will retry with exponential backoff until a measurement succeeds or the transport is closed. Latency data is reported to the transport discovery service on transport re-registration.

### Transport Bandwidth and Metrics

Transport bandwidth and latency metrics are collected by the transport discovery service. Each visor maintains per-transport bandwidth counters in a local bbolt-backed stats store and reports them when transports are re-registered with the transport discovery. (The on-disk `YYYY-MM-DD.csv` per-day log store the visor used to keep — and the reward system used to fetch over dmsg — has been retired; historical data is served from the same bbolt store via the visor's RPC.) These metrics can be viewed with:

```
skywire cli tp metrics
skywire cli tp metrics -t
skywire cli tp metrics --tree
```

The bandwidth data from the transport discovery is used for the bandwidth pool reward distribution under a sender-pays model: each visor is credited only for the bytes it sent on each transport, and each side's sent counter is capped by the counterparty's reported recv (verified bandwidth). This sender-side cap prevents any single visor from unilaterally inflating its own bandwidth figures.

### Survey

On setting the skycoin reward address, the visor will generate and serve a system survey over dmsg.

Only keys which are whitelisted in the survey_whitelist array of the visor's config will have access to collect the survey.

To print the survey (approximately) as it would be served, one can use:
```
skywire cli survey -p
```

**The purpose of the survey is strictly for checking [eligibility requirements](#rules--requirements) numbers 3 through 7.**

**Setting a skycoin address is considered as consent for collecting the survey ; the survey is not generated unless you set a skycoin address**

We respect your privacy.

### Verifying Other Requirements

If the visor is not able to meet the [eligibility requirements](#rules--requirements) numbers 8 through 13, that is usually not the fault of the user
nor is it something the user is expected to troubleshoot on their own at this time. Please ask for assistance on telegram [@skywire](https://t.me/skywire)

## Reward System Overview

The skycoin reward address may be set for each visor.

The skycoin reward address is in a text file contained in the "local" folder (local_path in the skywire config file) i.e `local/reward.txt`.

The skycoin reward address is also included with the [system hardware survey](#survey) and served via dmsghttp.

The system survey ('local/node-info.json') is fetched hourly by the reward system via
```
skywire cli log
```

The index of the collected files may be viewed at [reward.skywire.dev/log-collection/tree](https://reward.skywire.dev/log-collection/tree)

Once collected from the nodes, the surveys for those visors which met uptime are checked to verify hardware and other requirements, etc.

The system survey is only made available to those keys which are whitelisted for survey collection, but is additionally available to any `hypervisor` or `dmsgpty_whitelist` keys set in the config for a given visor.

**Setting a skycoin address is considered as consent for collecting the survey.**

The public keys which require to be whitelisted in order to collect the surveys, for the purpose of reward eligibility verification, should populate in the visor's config automatically when the config is generated.

## Reward System Funding & Distributions

The reward system is funded on a monthly basis. **Sometimes there are unexpected or unavoidable delays in the funding.** In these instances, rewards will be distributed based on the data generated when the system is funded.
In some instances, it's necessary to discard previous reward data and do multiple distributions to handle backlog of reward system funds.

**We do our best to ensure fair reward distribution** - but the system itself is not infinitely flexible.
If there is no good way to rectify historical or undistributed rewards backlog, it will be distributed going forward as multiple distributions on the same day to those current active participants in the network.

## Deployment Outages

While we do our best to maintain the skywire production deployment, there have been instances of issues or outages in the past. We attempt to correct these outages as soon as possible and avoid recurrent disruptions.

The policy for handling rewards in the instance of a deployment outage is to repeat the distribution for the last day where uptime was unaffected by the outage; for the duration of the outage.

## Hardware

Skywire rewards are open to all computer hardware and architectures.

If there is not a release for your desired architecture, we can attempt to add it, on request.
