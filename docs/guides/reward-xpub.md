# Set an account xpub as the reward address

A visor's reward address is the account xpub of a Skycoin BIP44 wallet. The
reward system derives a fresh address from it for every payout and never pays
the same address twice. This page shows how to make the wallet, which xpub to
copy, and how to set it.

For a short walkthrough with screenshots of only the wallet page, see
[reward-xpub-gui.md](reward-xpub-gui.md).

An xpub is the default and the recommended reward address. A single Skycoin
address can be set only with an explicit opt-in, and it is refused if it has
already sent coins. From the reward day of November 15, 2026 a single address
stops earning from the first reward day after it sends coins. See
[A single address](#a-single-address) below.

## Why an xpub

When coins are spent from an address, its public key goes on the blockchain.
An address that is paid again after that keeps receiving coins behind a public
key anyone can see, which a future quantum computer could attack. A single
reward address also shows everyone every reward a visor earned.

With an xpub each daily payout goes to a new address of your wallet. No
address is reused, and the payouts are not all on one address.

## Which xpub

A BIP44 wallet shows three xpubs for each account. Only the account xpub is
right.

| xpub | BIP44 path | depth | use it |
|---|---|---|---|
| Account xPub | `m/44'/8000'/0'` | 3 | yes |
| Receive chain xPub | `m/44'/8000'/0'/0` | 4 | no |
| Change chain xPub | `m/44'/8000'/0'/1` | 4 | no |

All three start with `xpub`, so check the depth before you set one.
`skywire skycoin cli verifyXpub <xpub>` prints it and needs no node.

```
$ skywire skycoin cli verifyXpub <xpub>
Valid xpub key (depth=3, child=2147483648)    <- account xpub, correct
Valid xpub key (depth=4, child=0)             <- chain xpub, wrong
```

A chain xpub is refused. The payout addresses derived from it are not
addresses your wallet shows, so you would not see those rewards arrive.

## Make the wallet on the Wallet page

The hypervisor's built-in wallet at `wallet/pages/` makes the wallet in your
browser. It is skycoin's own wallet page, the one `skywire skycoin web` serves,
and needs no other process.

The browser encrypts the wallet only on a secure page: `http://127.0.0.1` or
`http://localhost` on the machine running the hypervisor, or https. Opened
from another computer at `http://<ip>:8000`, creating a wallet fails. Reach
the hypervisor through an SSH tunnel instead, then open
`http://localhost:8000`:

```
ssh -L 8000:localhost:8000 user@<hypervisor-ip>
```

The browser keeps the wallet for the address it was opened at. Opened at
another address, load it again from the seed.

1. Open `http://127.0.0.1:8000/wallet/pages/` and press **New wallet**. Give
   the wallet a **Name**. Leave **Type** on **BIP44 (recommended)**. Leave
   **Seed passphrase** empty unless you will keep it with the seed, because
   the wallet cannot be restored without it. Press **Generate seed**.

   ![name, type BIP44, generate seed](https://github.com/skycoin/skywire/raw/develop/docs/img/reward-xpub/gui-02-new-wallet.png)

2. Write the words down on paper, in order, and type them into
   **Type the seed again to confirm you saved it**. Set a **Password**, which
   encrypts the seed in this browser, and type it again under
   **Password again**. Press **Create wallet**.

   ![the seed, the confirmation and the password](https://github.com/skycoin/skywire/raw/develop/docs/img/reward-xpub/gui-03-seed.png)

3. The wallet opens. Its **Account xPub** card shows the key with the path
   `m/44'/8000'/0'`. Press **Copy Account xPub**. The first addresses under
   **Addresses** are the first ones rewards go to.

   ![the account xpub and its copy button](https://github.com/skycoin/skywire/raw/develop/docs/img/reward-xpub/gui-05-account-xpub.png)

The wallet lives in this browser's storage. The xpub and the addresses show
without the password, and sending asks for it. If a payout to an address the
wallet does not list yet is missing, open **Wallet options** and press
**Scan addresses**. In another browser press **Restore from seed**, type the seed,
and give the same seed passphrase.

## Make the wallet in the web wallet

This is the same wallet kept in a wallet directory instead of the browser.

1. Start the web wallet with a wallet directory of its own, then open
   `http://127.0.0.1:8001` in a browser.

   ```
   skywire skycoin web --wallet-dir ~/skycoin-reward-wallet
   ```

   The page exists only while this command runs, so keep the terminal open
   until you have copied the xpub. It is not the hypervisor UI, which is on
   port 8000.

2. Press **New wallet**, give the wallet a **Name**, and leave **Type** on
   **BIP44 (recommended)**. Set a **Password** so the seed is encrypted in the
   wallet directory. Press **Generate seed**, write the words down on paper,
   type them into the confirmation box, and press **Create wallet**.

3. Open the wallet in the list. Its **Account xPub** card shows the key with
   the path `m/44'/8000'/0'`. Press **Copy Account xPub**. Do not copy the
   keys under **Chain xPubs (not for rewards)**.

## Make the wallet from the command line

The skycoin CLI talks to a running wallet API. The web wallet serves one, and
`--enable-seed-api` lets the CLI read the seed it needs to export the key.

```
skywire skycoin web --wallet-dir ~/skycoin-reward-wallet --enable-seed-api
```

In a second terminal point the CLI at it.

```
export RPC_ADDR=http://127.0.0.1:8001
skywire skycoin cli walletCreate -t bip44 -m -l reward
```

`walletCreate` encrypts the wallet by default and asks for the password. It
prints the wallet, whose file name is in `meta.filename`, for example
`2026_10_30_e2cf.wlt`. It does not print the seed. Show it once and write it
down.

```
skywire skycoin cli showSeed 2026_10_30_e2cf.wlt
```

Export the account xpub with `--path=0`. The default path `0/0` gives the
external chain xpub, which is the wrong one.

```
skywire skycoin cli walletKeyExport 2026_10_30_e2cf.wlt -k xpub --path=0
skywire skycoin cli verifyXpub <the xpub it printed>
```

`verifyXpub` must say `depth=3`. Leave out `-p` on these commands so the
password is prompted for and does not end up in your shell history. Stop the
web wallet when you are done, or restart it without `--enable-seed-api`.

## Set it on the visor

From the command line, on the machine running the visor:

```
skywire cli reward <account-xpub>
```

Check what is set with no argument.

```
skywire cli reward
```

It prints the xpub and the first five addresses derived from it. Rewards go to
these in order, each day to the next one not used yet, so they should be the
first addresses your wallet lists. If they are not, the wrong xpub is set.

A wallet lists only the addresses it has made, so each payout lands on an
address past the end of that list. The wallet finds it by scanning past its
last address. `skywire skycoin daemon` does that on each new block and
`skywire skycoin web --wallet-dir` once a minute. If a payout shows on the
explorer but not in your wallet, scan by hand with **Scan addresses** in the
wallet's options, or with the CLI pointed at the wallet's API.

```
skywire skycoin cli walletScanAddresses <wallet-file> -n 20
```

In the hypervisor UI, open the visor, find **Rewards** and press
**Set address** or **Change address**. To set it on several visors at once,
use **Change rewards address** in the visor list menu. Both fields take the
account xpub. The Rewards tab lists the same five addresses under the xpub, and
under the field while you type one in. Leaving the field empty removes the
reward address.

On a package install also put it in `/etc/skywire.conf` as `REWARDSKYADDR`, so
that a config regeneration keeps it. The
[mainnet rules](https://github.com/skycoin/skywire/blob/develop/rewards/mainnet_rules.md#Skycoin-Address)
show how.

## A single address

Some wallets, such as hardware wallets, cannot export an account xpub yet. For
them a single address can be set with an explicit opt-in.

```
skywire cli reward <address> --accept-risk
```

In the hypervisor UI tick the box that accepts the risk under the field.

The visor asks a skycoin node whether the address has ever sent coins. It
refuses an address that has, and it refuses to set one when no node can be
asked. Once set, the address earns rewards only while it has never sent coins.
It stops earning from the first reward day after it sends coins, so send from
it only after switching to an xpub. `skywire cli reward` and the hypervisor UI
say so when a set address has sent coins.

Rewards are never sent to a single address that has sent coins. The reward
system checks again when it sends a day's rewards, so a payout to an address
that sent coins after the day was calculated is skipped.

This opt-in is temporary. Once hardware wallet firmware can export an account
xpub, only xpubs will be accepted.

## Common mistakes

- Copying a chain xPub (Receive or External chain), or exporting with the
  default `--path=0/0`. Its depth is 4. Use the Account xPub, depth 3.
- Setting a plain Skycoin address without the opt-in. It is refused with
  `a single skycoin address is accepted as a reward address only with an explicit opt-in`.
- Sending coins from a single reward address. It stops earning rewards from
  the next reward day. Switch to an xpub first.
- Sharing the seed, an xprv or a private key. The reward address only ever
  needs the xpub. Nobody asks for the seed to pay rewards.

An xpub can spend nothing, but it reveals every address of that account and
so its whole balance and history. Give it only to the reward system, and use
a wallet account that is just for rewards.
