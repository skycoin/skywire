//go:build !(js && wasm)

// Package commands cmd/skycoin/commands/cipherwasm.go c4-app-wallet
package commands

import (
	skycoinweb "github.com/skycoin/skycoin/cmd/skycoin-web/commands"
	wasmtinygo "github.com/skycoin/skycoin/src/skycoin-lite/wasm-tinygo"
)

// registerCipherWasm supplies the cipher wasm that `skywire skycoin web` serves
// at /assets/scripts/: skycoin's TinyGo build of skycoin-lite, the same one the
// hypervisor serves to the dashboard's wallet (pkg/visor), so skywire carries
// one cipher. It is gzipped as embedded (1.35 MB) and skycoin-web serves it
// that way, with TinyGo's own wasm loader.
func registerCipherWasm() {
	skycoinweb.RegisterCipherWasm(wasmtinygo.WasmFileGz, wasmtinygo.WasmExecJS)
}
