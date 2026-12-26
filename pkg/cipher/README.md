# cipher

Public keys, secret keys, signatures and hashes for Skywire. The elliptic curve
code is the pure Go secp256k1 of Skycoin. Build tags do not change it, and no C
library is needed.

Signature checks are expensive, and dmsg handshakes check the same signatures
again and again. So the package keeps the results of recent checks in a cache.

```bash
go test ./pkg/cipher
```
