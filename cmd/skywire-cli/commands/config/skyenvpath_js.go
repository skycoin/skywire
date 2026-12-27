//go:build js

// Package cliconfig cmd/skywire-cli/commands/config/skyenvpath_js.go c4-vis-cli
package cliconfig

import (
	"github.com/skycoin/skywire/pkg/cmdutil"
	skyenvpath "github.com/skycoin/skywire/pkg/skywireconfig/skyenvfile"
)

// resolveSkyenvFile falls back to autoconfig's default path, since in the browser SKYENV is
// set only after init. A missing file means no variables.
func resolveSkyenvFile() string {
	if p := cmdutil.Getenv("SKYENV"); p != "" {
		return p
	}
	return skyenvpath.DefaultPath()
}
