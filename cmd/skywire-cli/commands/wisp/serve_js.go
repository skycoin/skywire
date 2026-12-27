//go:build js

// Package cliwisp cmd/skywire-cli/commands/wisp/serve_js.go c4-vis-cli
//
// Serves Wisp in a tab over virtual loopback (vnet.dial). --path, --origin and --tls-* are ignored,
// not rejected, so native command lines still work.
package cliwisp

import (
	"fmt"
	"strings"

	"github.com/0magnet/bottle/vnet"
	"github.com/0magnet/wisp"
	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
)

// serveWisp binds the virtual-loopback port and blocks, running one session
// per accepted conn.
func serveWisp(cmd *cobra.Command, srv *wisp.Server, egress wisp.Egress) {
	lis, err := vnet.Listen("tcp", wispAddr)
	if err != nil {
		internal.PrintFatalError(cmd.Flags(), err)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "serving wisp on vnet %s (framed, not websocket)\n", lis.Addr())
	fmt.Fprintf(&b, "  egress: %s\n", egress.Describe())
	fmt.Fprintf(&b, "  buffer: %d packets per stream\n", wispBuffer)
	internal.PrintOutput(cmd.Flags(), b.String(), b.String())

	ctx := cmd.Context()
	for {
		conn, err := lis.Accept()
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
			return
		}
		go srv.ServeConn(ctx, conn)
	}
}
