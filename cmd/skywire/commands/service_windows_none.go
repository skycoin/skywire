//go:build !js && !android && (!windows || tinygo)

// Package commands cmd/skywire/commands/service_windows_none.go c4-vis-cli
package commands

import "github.com/spf13/cobra"

func serviceInstallerCmdAdd(*cobra.Command) {}

func serviceRestartOrPrompt(resolvedConfig) {}
