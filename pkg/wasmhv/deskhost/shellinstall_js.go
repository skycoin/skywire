//go:build js && wasm

// Package deskhost pkg/wasmhv/deskhost/shellinstall_js.go c3-vis-wasm
//
// Installed programs in the desk shell. websh's install fetches a wasm
// program, or a package of many files from its manifest, into bottle's
// program store and links each program from /usr/bin, a package's tree being
// mounted at /usr/lib/NAME. The desk puts /usr/bin on the PATH and sends the
// download through the proxy the shell's environment names, as curl does.
// With the tab's ALL_PROXY that is its resolving proxy, so a program installs
// from an https or http URL, or from a .dmsg or .skynet address, alike. The
// store itself is mounted at /opt/wasm, as files.
package deskhost

import (
	"net/http"
	"sync"
	"syscall/js"

	"mvdan.cc/sh/v3/expand"

	"github.com/0magnet/bottle/proc"

	"github.com/skycoin/skywire/pkg/proxyenv"
)

// deskShellPath puts installed programs on the PATH ahead of the applets.
const deskShellPath = "PATH=/usr/bin:/bin"

// deskShellHTTPClient is the client a shell download of rawURL uses: SOCKS5
// through the proxy env names, over the page's vnet, or nil for the
// browser's fetch when env names none. A URL on the page's own origin is
// always the browser's fetch, as it needs no CORS and the server is right
// there, so a desk installs what its own site serves (skywire.dev/dl/...)
// without a round trip through a proxy exit. It has no overall timeout, as
// a program can take minutes to arrive over a mesh route.
func deskShellHTTPClient(rawURL string, env expand.Environ) *http.Client {
	if _, own := sameOriginSrc(pageOrigin(), rawURL); own {
		return nil
	}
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

// deskStoreMountDir shows the program store as files: the programs whose
// bytes the browser actually holds, at their real sizes. It is off the PATH,
// so links stay what a command name finds; a shell that would rather run
// what is there puts it first (export PATH=/opt/wasm:$PATH).
const deskStoreMountDir = "/opt/wasm"

var deskStoreMountOnce sync.Once

// deskStoreMount mounts the program store at deskStoreMountDir once per
// page. It waits on a promise, so it is called from a goroutine, never from
// a js.FuncOf.
func deskStoreMount() {
	deskStoreMountOnce.Do(func() {
		if err := proc.StoreMount(deskStoreMountDir); err != nil {
			js.Global().Get("console").Call("warn", "program store mount at "+deskStoreMountDir+": "+err.Error())
		}
	})
}
