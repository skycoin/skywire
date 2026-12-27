// Package cliwisp cmd/skywire-cli/commands/wisp/wisp.go c4-vis-cli
//
// `cli wisp` is both ends of Wisp, TCP and UDP multiplexed over one WebSocket (serve and
// client). `client --proxy` reaches a backend over skywire.
package cliwisp

import (
	"github.com/spf13/cobra"
)

func init() {
	RootCmd.AddCommand(
		serveCmd,
		clientCmd,
	)
}

// RootCmd is the `wisp` subcommand.
var RootCmd = &cobra.Command{
	Use:   "wisp",
	Short: "Serve or consume the Wisp protocol over skywire",
	Long: `Both ends of the Wisp protocol.

Wisp multiplexes many TCP and UDP sockets over a single WebSocket. It is what
browser Linux emulators use to give a guest kernel a network: the page runs the
guest's TCP/IP stack and asks its backend to open connections by name.

  serve    provide a Wisp backend, carrying its streams over skywire
  client   consume someone else's Wisp backend, as a local SOCKS5 proxy

The two compose. A visor serving wisp on a port it forwards over the mesh is
reachable by another visor's client via --proxy, so the WebSocket itself rides a
skywire route rather than the clearnet.`,
}
