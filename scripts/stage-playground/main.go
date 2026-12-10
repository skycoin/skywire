// Command stage-playground writes the playground's embedded page assets —
// bundle.js (the browseui desk bundle)
// inflated) — into the directory given as the first argument. The wasm
// modules themselves (skywire.wasm.gz, wasm_exec.js) are
// staged by the `make playground` target that runs this; together they make
// build/playground a fully static page for the docs site.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/skycoin/skywire/pkg/wasmhv/browseui"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: stage-playground <outdir>")
		os.Exit(2)
	}
	out := os.Args[1]
	if err := os.MkdirAll(out, 0o750); err != nil { //nolint:gosec // outdir is the operator-supplied argument of a dev/build script
		fmt.Fprintln(os.Stderr, "stage-playground:", err)
		os.Exit(1)
	}
	files := map[string][]byte{
		"bundle.js":    browseui.BrowseJS,
		"desk-boot.js": browseui.DeskBootJS(),
		"vnet-sw.js":   browseui.VNetSWJS(),
		// The worker every skywire command runs in — the playground's terminal
		// starts real visors, and a Go runtime on the page main thread makes
		// the whole desk stutter.
		"skywire-worker.js": browseui.ExecWorkerJS,
		// Loaded by a program the desk shell runs in a Worker.
		"fsbridge.js": browseui.FSBridgeJS(),
		// Cross-origin isolation, the pair of them. The docs site is GitHub
		// Pages: it cannot send COOP/COEP, so without these the page is not
		// isolated, SharedArrayBuffer is absent and every skywire command the
		// terminal runs lands on the page main thread instead of a worker.
		"coi-sw.js":       browseui.COISWJS(),
		"coi-register.js": browseui.COIRegisterJS(),
	}
	for name, data := range files {
		p := filepath.Join(out, name)
		if err := os.WriteFile(p, data, 0o644); err != nil { //nolint:gosec
			fmt.Fprintln(os.Stderr, "stage-playground:", err)
			os.Exit(1)
		}
		fmt.Printf("wrote %s (%d bytes)\n", p, len(data))
	}
}
