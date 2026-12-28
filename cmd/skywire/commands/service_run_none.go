//go:build !js && !android && !darwin && (!windows || tinygo)

// Package commands cmd/skywire/commands/service_run_none.go c4-vis-cli
package commands

import "github.com/spf13/cobra"

func serviceRunCmdAdd(*cobra.Command) {}
