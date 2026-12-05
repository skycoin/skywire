//go:build !js && tinygo

// Package commands cmd/cx/commands/agentserverapp_tinygo.go c4-app-cx
package commands

// agentServerAppRegister registers nothing under TinyGo. agent-server uses
// os.OpenRoot, os.CopyFS and process groups, which TinyGo's os lacks.
func agentServerAppRegister() {}
