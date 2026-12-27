//go:build !js

// Package cliwisp cmd/skywire-cli/commands/wisp/serve_http.go c4-vis-cli
//
// Serves Wisp over an HTTP WebSocket listener. The js twin uses virtual loopback, since
// websocket.Accept is //go:build !js.
package cliwisp

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/0magnet/wisp"
	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
)

// serveWisp mounts the server on an HTTP listener and blocks.
func serveWisp(cmd *cobra.Command, srv *wisp.Server, egress wisp.Egress) {
	path := wispPath
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	origins, err := originSetParse(wispOrigins)
	if err != nil {
		internal.PrintFatalError(cmd.Flags(), err)
	}
	handler := originCheck(origins, srv, func(origin string) {
		allow := origin
		if allow == "null" { // a file or a sandboxed page
			allow = "*"
		}
		fmt.Fprintf(os.Stderr, "refused the website %q, allow it with --origin %q\n", origin, allow) //nolint:errcheck,gosec
	})

	mux := http.NewServeMux()
	// Serve both spellings, since LinuxOnTab uses /wisp and wisp-js requires a trailing
	// slash.
	mux.Handle(path, handler)
	mux.Handle(path+"/", handler)
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprintln(w, "ok") //nolint:errcheck,gosec // health probe
	})

	if (wispTLSCert == "") != (wispTLSKey == "") {
		internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--tls-cert and --tls-key must be given together"))
	}
	l, err := net.Listen("tcp", wispAddr)
	if err != nil {
		internal.PrintFatalError(cmd.Flags(), err)
	}

	scheme := "ws"
	if wispTLSCert != "" {
		scheme = "wss"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "serving wisp on %s://%s%s\n", scheme, wispAddr, path)
	fmt.Fprintf(&b, "  egress: %s\n", egress.Describe())
	fmt.Fprintf(&b, "  buffer: %d packets per stream\n", wispBuffer)
	internal.PrintOutput(cmd.Flags(), b.String(), b.String())

	httpSrv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	if wispTLSCert != "" {
		err = httpSrv.ServeTLS(l, wispTLSCert, wispTLSKey)
	} else {
		err = httpSrv.Serve(l)
	}
	if err != nil {
		internal.PrintFatalError(cmd.Flags(), err)
	}
}
