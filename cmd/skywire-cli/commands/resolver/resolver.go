// Package cliresolver cmd/skywire-cli/commands/resolver/resolver.go c4-vis-cli
//
// `skywire cli resolver` — surface for the embedded `.dmsg` and
// `.skynet` resolving SOCKS5 proxies that live inside the visor.
// Replaces the older `skywire cli visor proxies` tree:
//
//	visor proxies set dmsg on        →  resolver up      (or: resolver up --dmsg-only)
//	visor proxies set skynet off     →  resolver down --skynet-only
//	visor proxies upstream <k> <a>   →  resolver up --upstream <a>
//	visor proxies                    →  resolver
//
// Behavior conventions:
//   - bare `resolver` prints status (same table as before).
//   - `up` and `down` are subcommands, not "on/off" arguments.
//   - by default both .dmsg and .skynet are toggled together; the
//     auto-chain (dmsgweb → skynetweb → upstream) is wired up
//     client-side from the single `--upstream` flag.
//   - --dmsg-only / --skynet-only narrow the scope when needed.
package cliresolver

import (
	"fmt"
	"net"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// Listener ports of the embedded resolvers. Match
// pkg/visor/embedded_dmsgweb.go and embedded_skynetweb.go defaults.
const (
	dmsgwebSOCKSPort   = 4445
	skynetwebSOCKSPort = 4446
)

var (
	resolverDmsgOnly   bool
	resolverSkynetOnly bool
	resolverUpstream   string
	resolverNoChain    bool
	resolverBind       string
)

func init() {
	upCmd.Flags().BoolVar(&resolverDmsgOnly, "dmsg-only", false, "only enable the .dmsg resolver")
	upCmd.Flags().BoolVar(&resolverSkynetOnly, "skynet-only", false, "only enable the .skynet resolver")
	upCmd.Flags().StringVar(&resolverUpstream, "upstream", "", "upstream SOCKS5 for non-matching traffic (e.g. 127.0.0.1:1080)")
	upCmd.Flags().StringVar(&resolverBind, "bind", "", "SOCKS5 bind host, written to the config (e.g. 0.0.0.0 or a LAN IP to serve the LAN; empty = loopback). Also saved as DMSGWEBADDR/SKYNETWEBADDR when the config was made from skywire.conf")
	upCmd.Flags().BoolVar(&resolverNoChain, "no-chain", false, "skip the dmsgweb→skynetweb auto-chain even when both resolvers are up")
	upCmd.MarkFlagsMutuallyExclusive("dmsg-only", "skynet-only")

	downCmd.Flags().BoolVar(&resolverDmsgOnly, "dmsg-only", false, "only disable the .dmsg resolver")
	downCmd.Flags().BoolVar(&resolverSkynetOnly, "skynet-only", false, "only disable the .skynet resolver")
	downCmd.MarkFlagsMutuallyExclusive("dmsg-only", "skynet-only")

	RootCmd.AddCommand(upCmd)
	RootCmd.AddCommand(downCmd)
}

// RootCmd is the resolver command tree.
var RootCmd = &cobra.Command{
	Use:   "resolver",
	Short: "Embedded .dmsg / .skynet resolving SOCKS5 proxies",
	Long: `Status, enable, and disable the visor's embedded resolving
SOCKS5 proxies. Point a browser at 127.0.0.1:4445 (dmsgweb) and the
.dmsg / .skynet domain suffixes are tunneled directly through the
visor; everything else hits the optional upstream SOCKS5.

Without arguments, prints the current state of both resolvers.

Examples:
  skywire cli resolver                                  # status
  skywire cli resolver up                               # both, no upstream
  skywire cli resolver up --upstream 127.0.0.1:1080     # both, chained → skysocks
  skywire cli resolver up --dmsg-only                   # only .dmsg
  skywire cli resolver down                             # both off
`,
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		status, err := rpcClient.EmbeddedProxies()
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("EmbeddedProxies RPC failed: %w", err))
		}
		internal.PrintOutput(cmd.Flags(), status, renderResolverStatus(status))
	},
}

// resolverDialAddr is where this host reaches a resolver, by default on its loopback port.
func resolverDialAddr(info *visorapi.EmbeddedProxyInfo, defaultPort int) string {
	fallback := fmt.Sprintf("127.0.0.1:%d", defaultPort)
	if info == nil {
		return fallback
	}
	host, port, err := net.SplitHostPort(info.SocksAddr)
	if err != nil {
		return fallback
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

var upCmd = &cobra.Command{
	Use:   "up",
	Short: "Enable the embedded resolving proxies",
	Long: `Enable the visor's embedded .dmsg / .skynet resolving SOCKS5
proxies. By default both come up and the dmsgweb resolver is auto-
chained to skynetweb so a single browser proxy entry (127.0.0.1:4445)
covers .dmsg and .skynet plus everything routed through --upstream.

  --upstream <addr>      where non-matching traffic goes (after the chain)
  --dmsg-only            only enable the .dmsg resolver
  --skynet-only          only enable the .skynet resolver
  --no-chain             keep the resolvers independent (skip auto-chain)

The bare command turns ON both resolvers; subsequent calls with
different flags update the upstream.`,
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}

		wantDmsg := !resolverSkynetOnly
		wantSkynet := !resolverDmsgOnly

		if wantDmsg {
			if err := rpcClient.SetEmbeddedProxyEnabled("dmsg", true); err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("enable dmsg resolver: %w", err))
			}
		}
		if wantSkynet {
			if err := rpcClient.SetEmbeddedProxyEnabled("skynet", true); err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("enable skynet resolver: %w", err))
			}
		}

		// Bind host (written to the config). Empty leaves the resolver on
		// loopback. A LAN IP or 0.0.0.0 makes the resolver reachable from the
		// LAN. See (*Visor).SetEmbeddedProxyBind.
		if resolverBind != "" {
			if wantDmsg {
				if err := rpcClient.SetEmbeddedProxyBind("dmsg", resolverBind); err != nil {
					internal.PrintFatalError(cmd.Flags(), fmt.Errorf("bind dmsg resolver: %w", err))
				}
			}
			if wantSkynet {
				if err := rpcClient.SetEmbeddedProxyBind("skynet", resolverBind); err != nil {
					internal.PrintFatalError(cmd.Flags(), fmt.Errorf("bind skynet resolver: %w", err))
				}
			}
		}

		// With both resolvers up, .dmsg hands what it does not serve to .skynet, so one proxy
		// entry covers both. A default upstream already set stays unless --upstream is given.
		upstreamGiven := cmd.Flags().Changed("upstream")
		chain := wantDmsg && wantSkynet && !resolverNoChain
		status, err := rpcClient.EmbeddedProxies()
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("read resolver settings: %w", err))
		}
		skynetAddr := resolverDialAddr(status.SkynetWeb, skynetwebSOCKSPort)
		upstreamSet := func(kind, upstream string) {
			if err := rpcClient.SetEmbeddedProxyUpstream(kind, upstream); err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("set %s upstream: %w", kind, err))
			}
		}
		switch {
		case chain:
			upstreamSet("dmsg", skynetAddr)
		case wantDmsg && upstreamGiven:
			upstreamSet("dmsg", resolverUpstream)
		case wantDmsg && resolverNoChain && status.DmsgWeb != nil && status.DmsgWeb.UpstreamSOCKS == skynetAddr:
			upstreamSet("dmsg", "")
		}
		if wantSkynet && upstreamGiven {
			upstreamSet("skynet", resolverUpstream)
		}
		shownUpstream := resolverUpstream
		if chain && !upstreamGiven && status.SkynetWeb != nil {
			shownUpstream = status.SkynetWeb.UpstreamSOCKS
		}

		var msg strings.Builder
		msg.WriteString("Resolver up.\n")
		if resolverBind != "" {
			fmt.Fprintf(&msg, "  bind:     %s (written to config; reachable from the LAN)\n", resolverBind)
		}
		if resolverUpstream != "" {
			fmt.Fprintf(&msg, "  upstream: %s\n", resolverUpstream)
		}
		if chain {
			fmt.Fprintf(&msg, "  chain:    %s (dmsg) → %s (skynet) → %s\n",
				resolverDialAddr(status.DmsgWeb, dmsgwebSOCKSPort), skynetAddr, dashIfEmpty(shownUpstream))
		}
		internal.PrintOutput(cmd.Flags(), map[string]any{
			"up":       true,
			"dmsg":     wantDmsg,
			"skynet":   wantSkynet,
			"upstream": resolverUpstream,
			"chained":  wantDmsg && wantSkynet && !resolverNoChain,
		}, msg.String())
	},
}

var downCmd = &cobra.Command{
	Use:   "down",
	Short: "Disable the embedded resolving proxies",
	Long: `Disable both resolvers. Use --dmsg-only or --skynet-only to
turn off just one.`,
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		wantDmsg := !resolverSkynetOnly
		wantSkynet := !resolverDmsgOnly
		if wantDmsg {
			if err := rpcClient.SetEmbeddedProxyEnabled("dmsg", false); err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("disable dmsg resolver: %w", err))
			}
		}
		if wantSkynet {
			if err := rpcClient.SetEmbeddedProxyEnabled("skynet", false); err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("disable skynet resolver: %w", err))
			}
		}
		internal.PrintOutput(cmd.Flags(), map[string]any{
			"down":   true,
			"dmsg":   wantDmsg,
			"skynet": wantSkynet,
		}, "Resolver down.\n")
	},
}

// renderResolverStatus formats the status table for human display.
// Returns the rendered string so PrintOutput can decide to print it
// (text mode) or skip it in favor of raw JSON (--json mode).
func renderResolverStatus(s *visorapi.EmbeddedProxiesStatus) string {
	if s == nil || (s.DmsgWeb == nil && s.SkynetWeb == nil) {
		return "(no embedded resolvers configured)\n"
	}
	var buf strings.Builder
	w := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "name\tenabled\trunning\tdomain\tsocks\tupstream\trequests\tactive\tfailures") //nolint:errcheck,gosec
	fmt.Fprintln(w, "----\t-------\t-------\t------\t-----\t--------\t--------\t------\t--------") //nolint:errcheck,gosec
	row := func(name string, p *visorapi.EmbeddedProxyInfo) {
		if p == nil {
			return
		}
		var total, active uint64
		var failed uint64
		if p.Stats != nil {
			total = p.Stats.TotalRequests
			active = uint64(p.Stats.Active) //nolint:gosec
			failed = p.Stats.Failed
		}
		fmt.Fprintf(w, "%s\t%v\t%v\t%s\t%s\t%s\t%d\t%d\t%d\n", //nolint:errcheck,gosec
			name, p.Enabled, p.Running,
			dashIfEmpty(p.DomainSuffix),
			dashIfEmpty(p.SocksAddr),
			dashIfEmpty(p.UpstreamSOCKS),
			total, active, failed)
	}
	row("dmsgweb", s.DmsgWeb)
	row("skynetweb", s.SkynetWeb)
	_ = w.Flush() //nolint:errcheck,gosec

	if s.DmsgWeb != nil && s.DmsgWeb.Stats != nil && s.DmsgWeb.Stats.LastError != "" {
		fmt.Fprintf(&buf, "\ndmsgweb last error: %s\n", s.DmsgWeb.Stats.LastError)
	}
	if s.SkynetWeb != nil && s.SkynetWeb.Stats != nil && s.SkynetWeb.Stats.LastError != "" {
		fmt.Fprintf(&buf, "\nskynetweb last error: %s\n", s.SkynetWeb.Stats.LastError)
	}
	return buf.String()
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
