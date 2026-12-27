// Package clivisor cmd/skywire-cli/commands/visor/zgroups.go c4-vis-cli
//
// Groups `cli visor` subcommands (file starts with z so init runs last). Each visible one
// must be in commandGroup or `visor --help` hides it.
package clivisor

import (
	"github.com/spf13/cobra"
)

// Group IDs for visor subcommands.
const (
	groupLifecycle   = "lifecycle"
	groupIdentity    = "identity"
	groupNetwork     = "network"
	groupSubsystems  = "subsystems"
	groupDiagnostics = "diagnostics"
)

// commandGroup maps a command name to its group ID. Unlisted commands
// fall through to cobra's "Additional Commands:" bucket.
var commandGroup = map[string]string{
	"start":        groupLifecycle,
	"halt":         groupLifecycle,
	"suspend":      groupLifecycle,
	"resume":       groupLifecycle,
	"suspended":    groupLifecycle,
	"reinit":       groupLifecycle,
	"ready":        groupLifecycle,
	"pk":           groupIdentity,
	"info":         groupIdentity,
	"ver":          groupIdentity,
	"user":         groupIdentity,
	"ports":        groupNetwork,
	"dmsg-servers": groupNetwork,
	"ip":           groupNetwork,
	"network":      groupNetwork,
	"app":          groupSubsystems,
	"hv":           groupSubsystems,
	"proxies":      groupSubsystems,
	"reward":       groupSubsystems,
	"cxo":          groupSubsystems,
	"pair":         groupSubsystems,
	"log":          groupDiagnostics,
	"go":           groupDiagnostics,
	"goroutines":   groupDiagnostics,
	"ping":         groupDiagnostics,
	"doctor":       groupDiagnostics,
	"whois":        groupDiagnostics,
	"uptime":       groupDiagnostics,
}

func init() {
	RootCmd.AddGroup(
		&cobra.Group{ID: groupLifecycle, Title: "Lifecycle:"},
		&cobra.Group{ID: groupIdentity, Title: "Identity & version:"},
		&cobra.Group{ID: groupNetwork, Title: "Network state:"},
		&cobra.Group{ID: groupSubsystems, Title: "Subsystems:"},
		&cobra.Group{ID: groupDiagnostics, Title: "Diagnostics:"},
	)
	for _, c := range RootCmd.Commands() {
		if g, ok := commandGroup[c.Name()]; ok {
			c.GroupID = g
		}
	}
}
