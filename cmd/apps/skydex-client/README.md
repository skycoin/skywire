# SkyDEX client

`skydex-client` serves the trading page of SkyDEX and connects it over dmsg to
a [skydex-market](../skydex-market/README.md) on another visor. There you list
SKY for sale, buy a listing and follow your orders.

This directory only holds the wrapper that runs it as a Skywire app. The program
and its web page are in the
[skycoin](https://github.com/skycoin/skycoin/tree/develop/cmd/skydex-client)
repository.

## Use

A generated visor config has the app, but it does not start by itself:

```bash
skywire cli visor app start skydex-client
```

Then open `http://127.0.0.1:8051` and enter the public key of the market.

| Flag | Meaning |
|---|---|
| `--addr` | address of the trading page, default `:8051` |
| `--market-pk` | public key that is filled in on the page, not connected by itself |
| `--market-port` | dmsg port of the market, default 8050 |
| `--password-file` | file with the login of the trading page, empty means no login |

`:8051` listens on every network interface. Use `--addr 127.0.0.1:8051` to keep
the page on this machine.
