// Package clitp cmd/skywire-cli/commands/tp/zgroups.go c4-vis-cli
//
// Groups the `cli tp` subcommands into help sections. See clivisor/zgroups.go for why the
// file name starts with z (init order).
package clitp

import (
	"github.com/spf13/cobra"
)

// Group IDs for tp subcommands.
const (
	groupLocal   = "local"
	groupNetwork = "network"
	groupConfig  = "config"
)

// commandGroup maps a command name to its group ID.
var commandGroup = map[string]string{
	"add":        groupLocal,
	"rm":         groupLocal,
	"disc":       groupNetwork,
	"all":        groupNetwork,
	"tree":       groupNetwork,
	"v":          groupNetwork,
	"net-stats":  groupNetwork,
	"tpd-stats":  groupNetwork,
	"tpd-health": groupNetwork,
	"metrics":    groupNetwork,
	"uptime":     groupNetwork,
	"auto":       groupConfig,
	"sync":       groupConfig,
	"id":         groupConfig,
}

func init() {
	RootCmd.AddGroup(
		&cobra.Group{ID: groupLocal, Title: "Local transports:"},
		&cobra.Group{ID: groupNetwork, Title: "Network queries:"},
		&cobra.Group{ID: groupConfig, Title: "Configuration:"},
	)
	for _, c := range RootCmd.Commands() {
		if g, ok := commandGroup[c.Name()]; ok {
			c.GroupID = g
		}
	}
}
