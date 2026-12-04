// Package main cmd/cx-skywire/skywire.go c4-vis-cli
/*
skywire + cx
*/
package main

import (
	cx "github.com/skycoin/skywire/cmd/cx/commands"
	"github.com/skycoin/skywire/cmd/skywire/commands"
	"github.com/skycoin/skywire/pkg/flags"
)

func init() {
	flags.InitFlags(commands.RootCmd, false)
	cx.AppRegister()
	commands.RootCmd.AddCommand(
		cx.RootCmd,
	)
}

func main() {
	commands.Execute()
}
