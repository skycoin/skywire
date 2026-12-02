// Package main cmd/util/gojq/gojq.go c4-vis-cli
package main

import (
	"github.com/skycoin/skywire/pkg/cmdutil"

	cc "github.com/ivanpirog/coloredcobra"

	clijq "github.com/skycoin/skywire/cmd/skywire-cli/commands/jq"
)

func main() {
	clijq.RootCmd.Hidden = false
	cc.Init(&cc.Config{
		RootCmd:         clijq.RootCmd,
		Headings:        cc.HiBlue + cc.Bold,
		Commands:        cc.HiBlue + cc.Bold,
		CmdShortDescr:   cc.HiBlue,
		ExecName:        cc.HiBlue + cc.Bold,
		Flags:           cc.HiBlue + cc.Bold,
		FlagsDescr:      cc.HiBlue,
		NoExtraNewlines: true,
		NoBottomNewline: true,
	})
	if err := clijq.RootCmd.Execute(); err != nil {
		cmdutil.Fatal(err)
	}
}
