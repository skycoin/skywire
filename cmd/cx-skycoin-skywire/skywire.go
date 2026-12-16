// Package main cmd/cx-skycoin-skywire/skywire.go c4-vis-cli
/*
skywire + skycoin + cx
*/
package main

import (
	cx "github.com/skycoin/skywire/cmd/cx/commands"
	skycoin "github.com/skycoin/skywire/cmd/skycoin/commands"
	"github.com/skycoin/skywire/cmd/skywire/commands"
	"github.com/skycoin/skywire/pkg/androidenv"
	"github.com/skycoin/skywire/pkg/flags"
)

func init() {
	flags.InitFlags(commands.RootCmd, true)
	cx.AppRegister()
	commands.RootCmd.AddCommand(
		skycoin.RootCmd,
		cx.RootCmd,
	)
}

func main() {
	androidenv.PidfdOff()
	androidenv.PathDefaultSet()
	commands.Execute()
}
