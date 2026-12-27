// Package clivisor cmd/skywire-cli/commands/visor/whois.go c4-vis-cli
// visor whois <pk>` — single-PK rollup combining transport-discovery
// and service-discovery state into one report.
//
// Today an operator answering "what do we know about this visor PK"
// has to hit two separate services:
//
//	cli tp ls --remote <pk>      — transports the visor is on
//	cli sd | grep <pk>           — services the visor advertises
//
// whois collapses those into one report. Useful when triaging a peer
// from a log entry, a chat message, or a transport-id: paste the PK,
// see everything the discovery layer knows about it.
//
// Best-effort: each lookup runs independently and timeouts are
// per-request. A service being down shows its error in its block
// in the report and doesn't fail the whole command.
package clivisor

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cliout"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/transport"
)

var (
	whoisTpdURL string
	whoisSdURL  string
)

func init() {
	whoisCmd.Flags().SortFlags = false
	whoisCmd.Flags().DurationVarP(&clirpc.RequestTimeout, "timeout", "t", 0,
		"limit for each request, 0 for the limits of each way to fetch it (30s by RPC, 45s over dmsg)")
	whoisCmd.Flags().StringVar(&whoisTpdURL, "tpd", deployment.Prod.TransportDiscovery,
		"transport-discovery URL (the visor asks its own when this is not given)")
	whoisCmd.Flags().StringVar(&whoisSdURL, "sd", deployment.Prod.ServiceDiscovery,
		"service-discovery URL")
	RootCmd.AddCommand(whoisCmd)
}

// whoisReport is the JSON output. Each block is best-effort —
// services that respond with "not found" return empty, services
// that don't respond at all return an Error.
type whoisReport struct {
	PK         string     `json:"pk"`
	Transports whoisBlock `json:"transports"`
	Services   whoisBlock `json:"services"`
}

// whoisBlock is the per-service result shape. Raw is the
// service's JSON response payload (truncated in human output);
// scripts get the full body via --json.
type whoisBlock struct {
	URL     string          `json:"url"`
	Status  int             `json:"http_status"`
	Error   string          `json:"error,omitempty"`
	Raw     json.RawMessage `json:"raw,omitempty"`
	Summary string          `json:"summary,omitempty"`
}

var whoisCmd = &cobra.Command{
	Use:   "whois <pk>",
	Short: "Combined TPD + SD rollup for a single visor PK",
	Long: `Single-PK rollup over transport-discovery and service-discovery.
Useful for triaging a peer from a log line, a chat message, or a
transport-id without manually hitting two services.

Examples:
  skywire cli visor whois <pk>             # human-readable table
  skywire cli visor whois <pk> --json      # full raw responses, scriptable

Best-effort: --timeout limits each request, and a service being down
shows its error in its block rather than failing the whole command.`,
	Args:                  cobra.ExactArgs(1),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	Run: func(cmd *cobra.Command, args []string) {
		var pk cipher.PubKey
		if err := pk.Set(args[0]); err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid pk: %w", err))
		}
		// Local visor PK lookup is technically supported (we'd just
		// be querying the discovery layer about ourselves) but flag
		// it on stderr in case the operator meant `visor info`.
		if rc, rerr := clirpc.Client(cmd.Flags()); rerr == nil {
			if ov, ovErr := rc.Overview(); ovErr == nil && ov.PubKey == pk {
				cmdutil.Eprintf("note: %s is the local visor; consider `cli visor info` for richer detail\n", pk)
			}
		}

		report := whoisReport{PK: pk.String()}
		rc, _ := clirpc.Client(cmd.Flags()) //nolint:errcheck // best-effort, fall back to HTTP-only

		// Prefer the visor, which asks the discovery that it trusts.
		if rc != nil && !cmd.Flags().Changed("tpd") {
			report.Transports = transportsFromVisor(rc, pk)
		} else {
			report.Transports = transportsFromDiscovery(cmd.Flags(), pk)
		}
		report.Services = servicesAdvertised(cmd.Flags(), pk)

		if cliout.MachineMode(cmd) {
			internal.Catch(cmd.Flags(), cliout.Print(cmd, report))
			return
		}

		cmdutil.Printf("PK: %s\n\n", pk)
		w := tabwriter.NewWriter(cmdutil.Stdout(), 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "SOURCE\tHTTP\tSUMMARY")                                                         //nolint:errcheck
		fmt.Fprintf(w, "transports\t%s\t%s\n", httpCell(report.Transports), valOrErr(report.Transports)) //nolint:errcheck
		fmt.Fprintf(w, "services\t%s\t%s\n", httpCell(report.Services), valOrErr(report.Services))       //nolint:errcheck
		_ = w.Flush()                                                                                    //nolint:errcheck
	},
}

// transportsFromVisor uses the local visor's DiscoverTransportsByPK
// RPC. The visor itself talks to TPD with its trust credentials,
// so we don't have to plumb authentication into the CLI for this
// path. Returns a block with the raw entries marshaled to JSON for
// --json consumers.
func transportsFromVisor(rc interface {
	DiscoverTransportsByPK(pk cipher.PubKey) ([]*transport.Entry, error)
}, pk cipher.PubKey) whoisBlock {
	block := whoisBlock{URL: "visor-RPC: DiscoverTransportsByPK"}
	entries, err := rc.DiscoverTransportsByPK(pk)
	if err != nil && !httpNotFound(err) {
		block.Error = err.Error()
		return block
	}
	block.addTransports(entries)
	return block
}

// transportsFromDiscovery asks the discovery at --tpd.
func transportsFromDiscovery(cmdFlags *pflag.FlagSet, pk cipher.PubKey) whoisBlock {
	block := whoisBlock{URL: strings.TrimSuffix(whoisTpdURL, "/") + "/transports/edge:" + pk.Hex()}
	body, err := clirpc.FetchServiceURL(cmdFlags, block.URL)
	var entries []*transport.Entry
	if err == nil {
		err = json.Unmarshal(body, &entries)
	}
	if err != nil && httpNotFound(err) {
		err = nil
	}
	if err != nil {
		block.Error = err.Error()
		return block
	}
	block.Status = http.StatusOK
	block.addTransports(entries)
	return block
}

// httpNotFound matches the wordings of a 404, which the discovery answers for a key without
// transports. A bare number is no test, as the error can hold a key.
func httpNotFound(err error) bool {
	return slices.ContainsFunc([]string{"HTTP 404:", "status 404", "404 Not Found"}, func(s string) bool {
		return strings.Contains(err.Error(), s)
	})
}

// servicesAdvertised looks for pk in the list of each service type, as the
// service discovery has no lookup by key.
func servicesAdvertised(cmdFlags *pflag.FlagSet, pk cipher.PubKey) whoisBlock {
	block := whoisBlock{URL: strings.TrimSuffix(whoisSdURL, "/") + "/api/services"}
	var found []servicedisc.Service
	var summary, failures []string
	for _, kind := range []string{servicedisc.ServiceTypeVisor, servicedisc.ServiceTypeProxy, servicedisc.ServiceTypeVPN} {
		body, err := clirpc.FetchServiceURL(cmdFlags, block.URL+"?type="+kind)
		var services []servicedisc.Service
		if err == nil {
			err = json.Unmarshal(body, &services)
		}
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", kind, err))
			continue
		}
		for _, s := range services {
			if s.Addr.PubKey() == pk {
				found = append(found, s)
				summary = append(summary, fmt.Sprintf("%s (port %d)", kind, s.Addr.Port()))
			}
		}
	}
	block.Error = strings.Join(failures, "; ")
	if len(failures) == 0 {
		block.Status = http.StatusOK
		block.Summary = "no services"
	}
	if len(found) > 0 {
		block.Summary = strings.Join(summary, ", ")
		if raw, err := json.Marshal(found); err == nil {
			block.Raw = raw
		}
	}
	return block
}

func (block *whoisBlock) addTransports(entries []*transport.Entry) {
	if len(entries) == 0 {
		block.Summary = "no transports"
		return
	}
	if raw, mErr := json.Marshal(entries); mErr == nil {
		block.Raw = raw
	}
	byType := map[string]int{}
	for _, e := range entries {
		byType[string(e.Type)]++
	}
	var parts []string
	for t, n := range byType {
		parts = append(parts, fmt.Sprintf("%s=%d", t, n))
	}
	slices.Sort(parts)
	block.Summary = fmt.Sprintf("%d total (%s)", len(entries), strings.Join(parts, " "))
}

// httpCell renders the status as "200", "404", "rpc" (for visor-
// RPC backed blocks where Status is unset), "n/a" (informational
// "no per-PK lookup available" blocks), "err", or "timeout".
func httpCell(b whoisBlock) string {
	if b.Status > 0 {
		return fmt.Sprintf("%d", b.Status)
	}
	if strings.Contains(b.Error, "context deadline exceeded") {
		return "timeout"
	}
	if strings.HasPrefix(b.URL, "visor-RPC:") && b.Error == "" {
		return "rpc"
	}
	if b.Error == "" && b.Summary != "" {
		return "n/a"
	}
	return "err"
}

// valOrErr returns the Summary if set, otherwise the Error.
func valOrErr(b whoisBlock) string {
	if b.Summary != "" {
		return b.Summary
	}
	return b.Error
}
