//go:build (js && wasm) || tinygo

// Package commands cmd/apps/skydex-market/commands/root_stub.go c4-app-wallet
//
// js/wasm stand-in for skydex-market, whose SQLite store does not build for js. It keeps the
// same Use, Short, Long and flags, and its Run says the app cannot run here.
package commands

import (
	"fmt"

	"github.com/0magnet/calvin"
	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/skyenv"
)

var (
	dbPath string
	port   uint16
	uiAddr string
)

func init() {
	RootCmd.Flags().StringVar(&dbPath, "db", "", "path to SQLite database file (default: <work-dir>/skydex-market.db)")
	RootCmd.Flags().Uint16Var(&port, "port", 0, "routing port for communication between app and visor")
	RootCmd.Flags().StringVar(&uiAddr, "addr", skyenv.SkydexMarketAddr, "address to serve the operator UI on")
}

// RootCmd is the root command for skydex-market.
var RootCmd = &cobra.Command{
	Use:                   "skydex-market",
	Short:                 "SkyDEX - Market (Skywire decentralized exchange backend)",
	Long:                  calvin.AsciiFont("skydex-market"),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	Version:               buildinfo.Version(),
	RunE: func(_ *cobra.Command, _ []string) error {
		return fmt.Errorf("skydex-market: the market engine needs its SQLite store — not available in the browser build")
	},
}

// Execute executes root CLI command.
func Execute() {
	cmdutil.RunRoot(RootCmd)
}
