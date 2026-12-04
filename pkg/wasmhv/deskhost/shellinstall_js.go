//go:build js && wasm

// Package deskhost pkg/wasmhv/deskhost/shellinstall_js.go c3-vis-wasm
//
// Installed programs in the desk shell. websh's install fetches a wasm
// program into bottle's program store and links it from /usr/local/bin; the
// desk puts that directory on the PATH and sends the download through the
// proxy the shell's environment names, as curl does. With the tab's
// ALL_PROXY that is its resolving proxy, so a program installs from an https
// or http URL, or from a .dmsg or .skynet address, alike.
package deskhost

import (
	"net/http"

	"mvdan.cc/sh/v3/expand"

	"github.com/skycoin/skywire/pkg/proxyenv"
)

// deskShellPath puts installed programs on the PATH ahead of the applets.
const deskShellPath = "PATH=/usr/local/bin:/bin"

// deskShellHTTPClient is the client a shell download of rawURL uses: SOCKS5
// through the proxy env names, over the page's vnet, or nil for the
// browser's fetch when env names none. It has no overall timeout, as a
// program can take minutes to arrive over a mesh route.
func deskShellHTTPClient(rawURL string, env expand.Environ) *http.Client {
	addr := socksAddrOf(proxyenv.For(rawURL, func(name string) string { return env.Get(name).String() }))
	if addr == "" {
		return nil
	}
	c, err := socksProxyHTTPClient(addr)
	if err != nil {
		return nil
	}
	unbounded := *c
	unbounded.Timeout = 0
	return &unbounded
}
