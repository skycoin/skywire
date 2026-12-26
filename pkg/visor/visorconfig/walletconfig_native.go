//go:build !wasm && !(js && wasm)

// Package visorconfig pkg/visor/visorconfig/walletconfig_native.go c3-vis-core
package visorconfig

// walletCustodyDiskCapable is true here, a build with a filesystem that can run skycoin-web
// (native and `hv serve`).
const walletCustodyDiskCapable = true
