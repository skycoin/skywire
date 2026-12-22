// Package clihv cmd/skywire-cli/commands/hv/serve.go c4-vis-cli
package clihv

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/visor"
	"github.com/skycoin/skywire/pkg/wasmhv"
)

var (
	serveAddr           string
	serveHarness        bool
	serveHelpTerminal   bool
	serveDocsPort       int
	serveTLS            bool
	serveTLSCert        string
	serveTLSKey         string
	servePassword       string
	serveBrowseSuffix   string
	serveBrowseOrigin   string
	serveVOrigin        string
	serveExecWasm       string
	serveExecWasmTinyGo string
	serveExecTinyGoJS   string
	serveBootReports    string
	serveLinks          []string
	serveLinuxOnTab     string
)

var serveLinuxOnTabOpen bool

func init() {
	serveCmd.Flags().StringVarP(&serveAddr, "addr", "a", ":7999", "HTTP listen address")
	serveCmd.Flags().BoolVar(&serveHarness, "harness", false, "mount the /ctl/* operator control bridge (drive the in-tab visor from a shell); DEV ONLY — never expose publicly")
	serveCmd.Flags().BoolVar(&serveHelpTerminal, "desk-help-terminal", false, "open a desk terminal that has already run 'skywire --help' — costs a whole extra Go/wasm runtime of the full binary, and that memory is never returned")
	serveCmd.Flags().IntVar(&serveDocsPort, "desk-docs-port", 0, "run 'skywire doc serve' on this desk vnet port (0 = off) — same cost as above")
	serveCmd.Flags().BoolVar(&serveTLS, "tls", false, "serve over HTTPS with a self-signed localhost cert (a real https origin for local testing — wss works, ws:// is mixed-content-blocked exactly as in prod). Accept the browser cert warning once; the cert is persisted across restarts")
	serveCmd.Flags().StringVar(&serveTLSCert, "tls-cert", "", "PEM cert to serve TLS with instead of the self-signed localhost cert — e.g. a locally-trusted *.mesh.localhost cert (mkcert) so real-origin browse iframes load without a per-host accept. Requires --tls-key")
	serveCmd.Flags().StringVar(&serveTLSKey, "tls-key", "", "PEM key paired with --tls-cert")
	serveCmd.Flags().StringVar(&servePassword, "password", "", "gate the served PWA behind an access password (cookie login). Empty = open. Use over --tls / behind TLS so the password isn't sent in clear")
	serveCmd.Flags().StringVar(&serveBrowseSuffix, "browse-suffix", "", fmt.Sprintf("browse-origin domain suffix for the real-origin browser (leading dot). Empty = .mesh.localhost (local); when --browse-origin is set (hosted mode) and this is empty it defaults to the deployment's browse_origin_suffix (%q from services-config.json)", deployment.Prod.BrowseOriginSuffix))
	serveCmd.Flags().StringVar(&serveBrowseOrigin, "browse-origin", "", "ALSO serve the browse-origin SW bootstrap on this second addr (e.g. 127.0.0.1:7998), for the hosted real-origin browser's B origins. Caddy routes *.<browse-suffix> here; this same process serves V on --addr and B here. Empty = off (V host-routes B on --addr, local mode)")
	serveCmd.Flags().StringVar(&serveVOrigin, "v-origin", "", "the PUBLIC origin(s) of the visor app V that B's bootstrap postMessages to, e.g. https://theskywirenetwork.net. Comma-separated for several apps sharing one browse domain, or \"*\" to accept any parent. Only needed with --browse-origin behind a proxy; empty = derive from --addr (local)")
	serveCmd.Flags().StringVar(&serveExecWasm, "exec-wasm", "", "path to the full skywire CLI wasm module to serve at /skywire.wasm — the desk host, the tab's visor and the terminal's 'skywire' command (build: GOOS=js GOARCH=wasm go build -tags \"withoutsystray withoutgotop\" -o build/skywire.wasm .). Empty = the module kept beside this binary (skywire.wasm.gz), or in the user cache directory when that directory is not writable; when there is none yet, the release's is fetched the first time the desk is opened")
	serveCmd.Flags().StringVar(&serveExecWasmTinyGo, "exec-wasm-tinygo", "", "path to a TinyGo build of the skywire module, served at /skywire-tinygo.wasm. The desk loads it instead of the Go module when opened with ?wasm=tinygo. Needs --exec-js-tinygo. Empty = none")
	serveCmd.Flags().StringVar(&serveExecTinyGoJS, "exec-js-tinygo", "", "path to TinyGo's wasm_exec.js (targets/wasm_exec.js in the TinyGo tree that built --exec-wasm), served at /wasm_exec_tinygo.js. The desk picks it for a module TinyGo built and keeps Go's loader for the rest. Empty = none")
	serveCmd.Flags().StringVar(&serveBootReports, "boot-reports", defaultBootReports(), "keep the reports of desks that did not start in this file as JSON lines, moved to <file>.1 at 1 MiB (they are also logged). The default is under $STATE_DIRECTORY when systemd sets one (StateDirectory=), else the temp dir. Empty = log only")
	serveCmd.Flags().StringVar(&serveLinuxOnTab, "lot", "", "serve LinuxOnTab at /lot/ from a shell directory, or proxy it from a site that publishes it (e.g. https://next.linuxontab.com), and make the desk cross-origin isolated, so LinuxOnTab can run inside it with the tab visor as its network: /lot/wasm.html?disk=full&wisp=vnet:6001. See docs/guides/linuxontab.md")
	serveCmd.Flags().BoolVar(&serveLinuxOnTabOpen, "lot-open", false, "open LinuxOnTab when the desk starts, unless the page link asks for something else. Needs --lot")
	serveCmd.Flags().StringArrayVar(&serveLinks, "link", nil, "link another site under the boot message, as name=url (repeatable), so crawlers find it in the page, e.g. --link status=https://status.skywire.dev")
	RootCmd.AddCommand(serveCmd)
}

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Serve the standalone wasm-visor desk over HTTP (keyless; reverse-proxy with Caddy)",
	Long: `Serve the keyless standalone wasm-VISOR desk over HTTP.

Serves the desk: the tab as a Linux host, whose terminal runs the ONE skywire
command module (/skywire.wasm — the desk host, the in-tab visor and every
'skywire' command) and whose nested browser opens the hypervisor UI that visor
serves. The module is --exec-wasm, or the one kept beside this binary (skywire.wasm.gz),
or in the user cache directory when that directory is not writable. Packages
do not ship it: with none yet, the first desk open fetches the release's and
checks it against its manifest. This command has no visor to refresh it
through after that. Restart the process after an update (e.g. wire it to a
systemd service that restarts on auto-update) and put a reverse proxy (Caddy)
in front on a subdomain.

The same surface can be hosted BY the visor itself (one binary, one process):
set hypervisor.wasm_serve.addr in the visor config. This command is the
standalone equivalent, sharing the implementation (pkg/visor.ServeWasm).

Keyless: no key is baked in; each visitor's browser mints + persists its own
ephemeral key (localStorage). That is what makes serving from a domain safe — the
page never asks anyone to type a secret key.`,
	Run: func(cmd *cobra.Command, _ []string) {
		if serveLinuxOnTabOpen && serveLinuxOnTab == "" {
			cmdutil.Eprintln("--lot-open needs --lot")
			cmdutil.Exit(1)
		}
		if serveExecWasmTinyGo != "" && serveExecTinyGoJS == "" {
			cmdutil.Eprintln("--exec-wasm-tinygo needs --exec-js-tinygo")
			cmdutil.Exit(1)
		}
		if serveExecTinyGoJS != "" {
			js, err := os.ReadFile(filepath.Clean(serveExecTinyGoJS))
			if err != nil {
				cmdutil.Eprintln("read --exec-js-tinygo:", err)
				cmdutil.Exit(1)
			}
			wasmhv.WasmExecTinyGoJS = js
		}
		// Hosted mode (a browse-origin bootstrap addr is set → Caddy fronts
		// *.<suffix>) with no explicit suffix sources the browse-origin domain
		// from the embedded deployment config instead of hardcoding it, so the
		// domain lives in exactly one place (services-config.json). Local mode
		// (no --browse-origin) keeps the .mesh.localhost default.
		browseSuffix := serveBrowseSuffix
		if browseSuffix == "" && serveBrowseOrigin != "" {
			browseSuffix = deployment.Prod.BrowseOriginSuffix
		}
		var links []visor.WasmLink
		for _, l := range serveLinks {
			name, u, ok := strings.Cut(l, "=")
			if !ok || name == "" || u == "" {
				cmd.PrintErrln("serve: --link wants name=url, got", l)
				cmdutil.Exit(1)
			}
			links = append(links, visor.WasmLink{Name: name, URL: u})
		}
		if err := visor.ServeWasm(cmd.Context(), visor.WasmServeConfig{
			Addr:               serveAddr,
			TLS:                serveTLS,
			TLSCert:            serveTLSCert,
			TLSKey:             serveTLSKey,
			Harness:            serveHarness,
			DeskHelpTerminal:   serveHelpTerminal,
			DeskDocsPort:       serveDocsPort,
			Password:           servePassword,
			BrowseSuffix:       browseSuffix,
			BrowseOriginAddr:   serveBrowseOrigin,
			VOrigin:            serveVOrigin,
			ExecWasmPath:       serveExecWasm,
			ExecWasmTinyGoPath: serveExecWasmTinyGo,
			BootReportFile:     serveBootReports,
			Links:              links,
			LinuxOnTab:         serveLinuxOnTab,
			LinuxOnTabOpen:     serveLinuxOnTabOpen,
		}); err != nil {
			cmd.PrintErrln("serve:", err)
			cmdutil.Exit(1)
		}
	},
}

// defaultBootReports puts the boot report file in the unit's state directory
// when systemd gives it one, since ProtectSystem=strict leaves /tmp read-only.
func defaultBootReports() string {
	dir := cmdutil.Getenv("STATE_DIRECTORY")
	if dir == "" {
		dir = os.TempDir()
	}
	return filepath.Join(strings.Split(dir, ":")[0], "skywire-desk-boot-reports.jsonl")
}
