# skywire skycoin cli

[← skywire skycoin](../README.md)

```
┌─┐┬┌─┬ ┬┌─┐┌─┐┬┌┐┌   ┌─┐┬  ┬
└─┐├┴┐└┬┘│  │ │││││───│  │  │
└─┘┴ ┴ ┴ └─┘└─┘┴┘└┘   └─┘┴─┘┴
skycoin command line interface

ENVIRONMENT VARIABLES:
  RPC_ADDR: Address of RPC node. Must be in scheme://host format. Default "http://127.0.0.1:6420"
  RPC_USER: Username for RPC API, if enabled in the RPC.
  RPC_PASS: Password for RPC API, if enabled in the RPC.
  COIN: Name of the coin. Default "skycoin"
  DATA_DIR: Directory where everything is stored. Default "$HOME/.$COIN/"
```

## Usage

```
skywire skycoin cli
```

## Subcommands

- [addPrivateKey](addPrivateKey/README.md) — Add a private key to wallet
- [addressBalance](addressBalance/README.md) — Check the balance of specific addresses
- [addressGen](addressGen/README.md) — Generate skycoin or bitcoin addresses
- [addressOutputs](addressOutputs/README.md) — Display outputs of specific addresses
- [addressSpent](addressSpent/README.md) — Check whether addresses have ever sent coins
- [addressTransactions](addressTransactions/README.md) — Show detail for transaction associated with one or more specified addresses
- [addresscount](addresscount/README.md) — Get the count of addresses with unspent outputs (coins)
- [blocks](blocks/README.md) — Lists the content of a single block or a range of blocks
- [broadcastTransaction](broadcastTransaction/README.md) — Broadcast a raw transaction to the network
- [checkDBDecoding](checkDBDecoding/README.md) — Verify the database data encoding
- [checkdb](checkdb/README.md) — Verify the database
- [createJointTransaction](createJointTransaction/README.md) — Create an unsigned transaction that spends outputs of several owners
- [createRawTransaction](createRawTransaction/README.md) — Create a raw transaction that can be broadcast to the network later
- [createRawTransactionV2](createRawTransactionV2/README.md) — Create a raw transaction that can be broadcast to the network later
- [decodeRawTransaction](decodeRawTransaction/README.md) — Decode raw transaction
- [decryptWallet](decryptWallet/README.md) — Decrypt a wallet
- [distributeGenesis](distributeGenesis/README.md) — Distributes the genesis block coins into the configured distribution addresses
- [encodeJsonTransaction](encodeJsonTransaction/README.md) — Encode JSON transaction
- [encryptWallet](encryptWallet/README.md) — Encrypt wallet
- [fiberAddressGen](fiberAddressGen/README.md) — Generate addresses and seeds for a new fiber coin
- [halt](halt/README.md) — Shut down the running node
- [lastBlocks](lastBlocks/README.md) — Displays the content of the most recently N generated blocks
- [listAddresses](listAddresses/README.md) — Lists all addresses in a given wallet
- [listWallets](listWallets/README.md) — Lists all wallets stored in the wallet directory
- [nextAddress](nextAddress/README.md) — Derive the next unused address from an xpub key
- [pendingTransactions](pendingTransactions/README.md) — Get all unconfirmed transactions
- [pqAddressGen](pqAddressGen/README.md) — Generate post-quantum (ML-DSA-44) addresses from a seed
- [pqKeyGen](pqKeyGen/README.md) — Generate a post-quantum (ML-DSA-44) block publisher key pair
- [pqSend](pqSend/README.md) — Send coins from a post-quantum address
- [richlist](richlist/README.md) — Get skycoin richlist
- [send](send/README.md) — Send skycoin from a wallet or an address to a recipient address
- [showConfig](showConfig/README.md) — Show cli configuration
- [showSeed](showSeed/README.md) — Show wallet seed and seed passphrase
- [signTransaction](signTransaction/README.md) — Sign an unsigned transaction with specific wallet
- [status](status/README.md) — Check the status of current Skycoin node
- [sweep](sweep/README.md) — Move every coin in a wallet to one new address
- [sweepLock](sweepLock/README.md) — Make the node forget the sweep password of a wallet
- [sweepRule](sweepRule/README.md) — Show or set how the node moves coins off exposed addresses of a wallet
- [sweepUnlock](sweepUnlock/README.md) — Let the node sign sweeps of an encrypted wallet
- [transaction](transaction/README.md) — Show detail info of specific transaction
- [unusedAddresses](unusedAddresses/README.md) — Find unused addresses in a wallet (zero balance, no transaction history)
- [verifyAddress](verifyAddress/README.md) — Verify a skycoin address
- [verifyTransaction](verifyTransaction/README.md) — Verify if the specific transaction is spendable
- [verifyXpub](verifyXpub/README.md) — Verify a bip32 xpub key
- [version](version/README.md) — List the current version of Skycoin components
- [walletAddAddresses](walletAddAddresses/README.md) — Generate additional addresses for a deterministic, bip44 or xpub wallet
- [walletBalance](walletBalance/README.md) — Check the balance of a wallet
- [walletCreate](walletCreate/README.md) — Create a new wallet
- [walletCreateTemp](walletCreateTemp/README.md) — Create a new temporary wallet
- [walletHistory](walletHistory/README.md) — Display the transaction history of specific wallet. Requires skycoin node rpc.
- [walletKeyExport](walletKeyExport/README.md) — Export a specific key from an HD wallet
- [walletOutputs](walletOutputs/README.md) — Display outputs of specific wallet
- [walletRename](walletRename/README.md) — Change the label of a wallet
- [walletScanAddresses](walletScanAddresses/README.md) — Scan addresses ahead for deterministic, bip44 or xpub wallet

## Flags

```
  -h, --help   show help menu
```

## Global Flags

```
      --jq string   filter JSON output through a jq/gojq expression (implies --json)
      --json        print output as JSON
      --shape       print the output schema skeleton (zero values, all fields) instead of data
      --tui         browse commands and help interactively
```

---
_Generated by `skywire doc` — do not edit by hand._
