//go:build !js

// Package commands cmd/cx/commands/root.go c4-app-cx
//
// The `skywire cx` command group: the cx command of skycoin-cx, mounted
// under skywire's root. The browser build has a stub (root_js.go).
package commands

import (
	cx "github.com/skycoin/skycoin-cx/t11-cx-command-cx"
)

// RootCmd is the `skywire cx` command group.
var RootCmd = cx.RootCommand()
