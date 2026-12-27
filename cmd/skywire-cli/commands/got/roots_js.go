//go:build js && wasm

// Package cligot cmd/skywire-cli/commands/got/roots_js.go c4-vis-cli
package cligot

import "github.com/skycoin/skywire/pkg/wasmhv/cabundle"

// useBundledRoots gives got's TLS a root store in a browser tab, which has no system pool.
func useBundledRoots() { cabundle.InstallFallback() }
