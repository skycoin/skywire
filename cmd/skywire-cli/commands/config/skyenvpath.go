//go:build !js

// Package cliconfig cmd/skywire-cli/commands/config/skyenvpath.go c4-vis-cli
package cliconfig

import "github.com/skycoin/skywire/pkg/cmdutil"

// resolveSkyenvFile names the SKYENV file for flag defaults. Native callers already have the
// variable set, whether an operator or `skywire autoconfig`'s subprocess.
func resolveSkyenvFile() string { return cmdutil.Getenv("SKYENV") }
