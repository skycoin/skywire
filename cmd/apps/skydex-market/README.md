# SkyDEX market

`skydex-market` runs a market where visors trade SKY and other Skycoin fiber
coins for BTC, LTC and other coins. The market holds the coins of the seller in
escrow until the payment of the buyer is confirmed. Traders connect over dmsg
with [skydex-client](../skydex-client/README.md).

This directory only holds the wrapper that runs it as a Skywire app. The program
is in the
[skycoin](https://github.com/skycoin/skycoin/tree/develop/cmd/skydex-market)
repository.

## Use

A generated visor config has the app, but it does not start by itself:

```bash
skywire cli visor app start skydex-market
```

Then open `http://127.0.0.1:8050`, log in as described below, and set the escrow
wallets, the coins and the commission. SKY is not on sale until the operator
turns it on. BTC and LTC work as payment coins from the start, and BCH, DOGE and
DASH need an explorer to be set first.

| Flag | Meaning |
|---|---|
| `--addr` | address of the operator page, default `:8050` |
| `--db` | SQLite database file, default `skydex-market.db` in the app's work directory |
| `--port` | dmsg port for the clients |

## Rules

These are defaults. The operator can change them.

- The commission is 0.5% of the coins sold and at least 0.001. The seller pays
  it on top of the amount.
- A payment needs 2 confirmations.
- A listing that is not funded, or an order that is not paid, expires after 15
  minutes.
- Three violations ban a user for 7 days.
- Finished trades are deleted after 3 days.

## Background jobs

| Job | Runs every | Does |
|---|---|---|
| expiry | 10 seconds | ends listings and orders that ran out of time |
| listing check | 30 seconds | looks for the coins of the seller |
| escrow check | 30 seconds | counts the confirmations of payments |
| return | 1 minute | sends coins back after a trade failed or was cancelled |
| ban | 1 minute | sets and ends bans |
| escrow audit | 5 minutes | compares the escrow wallets with the trades |
| cleanup | 1 hour | deletes old trades |

## Operator UI authentication

The operator panel (`--addr`, default `:8050`) is gated by a **single-use one-time
code**. The market mints the code itself and publishes it to the visor, where it
appears on the `skydex-market` row of the hypervisor's app list.

To log in:

1. Open the hypervisor and find `skydex-market` in the app list.
2. Copy the 5-digit code from the **OTP** column.
3. Enter it on the market's login screen.

Each code works exactly once. A successful login mints and publishes a
replacement, so reloading the page requires a fresh code — nothing is kept in a
cookie, local storage, or session storage.

**Any wrong entry also burns the code.** A single failed attempt mints and
publishes a replacement, so after a typo you must return to the hypervisor app
list and read the new code. This is deliberate: the code is only five digits
(100,000 combinations), and rotating on every failure denies an attacker the
ability to work through that space in order. Login attempts are additionally
rate limited per source IP and globally.

> **Operator note.** Because a five-digit space is small, the global rate limiter
> is the control that actually bounds an attacker. It allows one attempt per
> six minutes across all source addresses, with a burst of ten for typos, so
> covering the whole 100,000-code space costs roughly 417 days of uninterrupted
> guessing. Anyone able to reach the login endpoint can keep the code changing,
> so do not expose it.

### Why a one-time code rather than a password

This panel can write the seed of the escrow hot wallet. With a one-time code:

- **Nothing reusable crosses the wire.** A captured code is almost always
  already dead.
- **There is no credential at rest to crack.** The code lives in memory only.
- **The browser stores no secret.** It holds its session token in memory, so
  another page cannot make the browser replay it.

### Secrets are write-only

`sky_wallet_seed`, every `explorer_<coin>_key`, and each sell coin's
`wallet_seed` can be set through the operator API but are never returned by it.
`GET /api/config` reports only whether each is configured (`secrets_set`), and
submitting a blank value keeps the stored one rather than clearing it.

### Deployment caveats

- **The OTP inherits the hypervisor's authentication.** Anyone who can read the
  app list can log into the market. `enable_auth` is on by default; running the
  hypervisor without it makes this panel effectively public.
- **Plain HTTP is not sufficient on an untrusted network.** The session token is
  sent on every request, so anyone on the path can capture and replay it for the
  life of the session. Put a TLS-terminating proxy in front, or reach the panel
  over an SSH tunnel:

  ```bash
  ssh -L 8050:127.0.0.1:8050 user@server   # then browse http://localhost:8050
  ```

