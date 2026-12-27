// Package clisvc cmd/skywire-cli/commands/svc/health.go c4-vis-cli
package clisvc

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/direct"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsghttp"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

var (
	directQuery       bool
	healthService     string
	healthViaServer   string
	healthPort        uint16
	healthCarriers    string
	healthHoldCarrier string
)

// CarrierProbe is the result of a DIRECT per-carrier reachability probe of one
// dmsg server: a standalone dmsg client forced onto a single carrier, dialing
// the server directly (not relayed through another server).
type CarrierProbe struct {
	Carrier   string `json:"carrier"`
	Addr      string `json:"addr,omitempty"`
	Status    string `json:"status"` // OK | FAIL | not-advertised
	LatencyMs int64  `json:"latency_ms,omitempty"`
	Error     string `json:"error,omitempty"`
}

// RootCmd is the svc command
var RootCmd = &cobra.Command{
	Use:   "svc",
	Short: "Query skywire deployment services",
	Long: `Query the skywire DEPLOYMENT services over the mesh (read-only).

  health  /health of every deployment service (fast first look; also lists PKs)
  tpd     Transport Discovery read endpoints (stats, versions, bandwidth, ...)
  dmsgd   DMSG Discovery read endpoints (servers, clients)
  ar      Address Resolver (/transports; 'ar check <pk>' for registration)

Deployment services are DMSG-only. Subcommands fetch via the local visor's
RPC by default and fall back to a CLI-owned client; pass --direct to force
the direct path. Output honors --json.`,
}

func init() {
	healthCmd.Flags().BoolVar(&directQuery, "direct", false, "query services directly instead of via visor RPC")
	healthCmd.Flags().StringVar(&clirpc.Addr, "rpc", clirpc.DefaultRPCAddr, "RPC server address (env: SKYWIRE_RPC)")
	healthCmd.Flags().StringVar(&healthService, "service", "", "narrow to ONE deployment service by its dmsg PK; only effective with --dmsg-server or --direct (ignored by the default all-services RPC query). For an arbitrary visor use: dmsg curl dmsg://<pk>:80/health")
	healthCmd.Flags().StringVar(&healthViaServer, "dmsg-server", "", "route the /health check through ONE specific dmsg server (PK or PK@host:port) using a standalone direct dmsg client — tests per-server reachability of --service, even for direct-client services not in discovery")
	healthCmd.Flags().Uint16Var(&healthPort, "port", 80, "service dmsg port for the /health endpoint (default: 80, the dmsghttp log-server port)")
	healthCmd.Flags().StringVar(&healthCarriers, "carriers", "", "with --dmsg-server: probe THAT dmsg server DIRECTLY over each of these carriers (comma-sep: tcp,ws,wt,quic), one clean standalone session per carrier — reports which protocols actually reach it. skynet is the fifth carrier and is NOT probeable here: it rides a skywire transport to the peer's relay acceptor and needs the visor's router (see `dmsg sessions`)")
	healthCmd.Flags().StringVar(&healthHoldCarrier, "hold-carrier", "", "diagnostic: before probing --carriers, open and HOLD a session on this carrier to the same server IN THIS PROCESS — reproduces in-process carrier interference (e.g. --hold-carrier quic while probing wt)")
	healthCmd.Flags().Bool(internal.JSONString, false, "print output as JSON")
	RootCmd.AddCommand(healthCmd)
}

var healthCmd = &cobra.Command{
	Use:   "health",
	Short: "Check health of the skywire deployment services",
	Long: `    Check the /health endpoint of the skywire DEPLOYMENT services
    (dmsg-discovery, transport-discovery, address-resolver, route-finder,
    service-discovery, config-bootstrap, and the dmsg servers).

    By default queries via the local visor RPC (uses the visor's configured
    URLs). Use --direct to query the services directly from the CLI.

    This is for the deployment's own services — NOT arbitrary visors. To check
    one specific visor's /health over dmsg, use:
        skywire cli dmsg curl dmsg://<visor-pk>:80/health

    --service / --dmsg-server narrow the check to ONE deployment service,
    optionally pinned through ONE dmsg server (per-server reachability).`,
	Run: func(cmd *cobra.Command, _ []string) {
		var results []visorapi.ServiceHealthEntry

		// Per-carrier DIRECT server-reachability mode: probe ONE dmsg server
		// over each named carrier with a clean standalone client. Answers
		// "which protocols actually reach server X" — the direct analog of the
		// carrier convergence the visor does.
		if healthViaServer != "" && healthCarriers != "" {
			probeServerCarriers(cmd)
			return
		}

		// Per-server mode: pin a standalone direct dmsg client to ONE
		// server and fetch the target service's /health through it. This
		// is the only path that can test "is service X reachable VIA
		// server Y", including direct-client services (the dmsg-discovery
		// itself) that have no discovery entry.
		if healthViaServer != "" {
			printHealthResults(cmd, []visorapi.ServiceHealthEntry{queryServiceViaServer(cmd)})
			return
		}

		// --service only narrows the --dmsg-server / --direct paths. In the default
		// (all-services RPC) path it has no effect, so say so instead of silently
		// printing the full table — that mismatch is surprising.
		if healthService != "" && !directQuery {
			fmt.Fprintln(cmd.ErrOrStderr(), "(note: --service is ignored without --dmsg-server or --direct; showing all deployment services. For one visor use: skywire cli dmsg curl dmsg://<pk>:80/health)") //nolint:errcheck
		}

		var unreachable bool
		if !directQuery {
			// Try via visor RPC first
			rpcClient, err := clirpc.Client(cmd.Flags())
			unreachable = err != nil
			if err == nil {
				results, err = rpcClient.ServiceHealth()
				if err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "(visor RPC ServiceHealth failed: %v)\n", err) //nolint:errcheck
				} else if len(results) > 0 {
					printHealthResults(cmd, results)
					return
				}
			}
			// Fall through to direct query
			if unreachable {
				cmdutil.Eprintln("(visor not available, querying services directly)")
			}
		}

		if directQuery || unreachable {
			defer fetchDirectly()()
		}
		services := deploymentServices()
		if directQuery && healthService != "" {
			var err error
			if services, err = serviceByPK(services, healthService); err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
		}
		printHealthResults(cmd, queryServicesDirect(cmd.Flags(), services))
	},
}

// extractPK pulls the public key from a dmsg:// or http:// URL.
// For dmsg:// URLs the host is the PK (optionally with :port).
// For http:// URLs there's no PK to extract, so returns "".
func extractPK(rawURL string) string {
	if after, ok := strings.CutPrefix(rawURL, "dmsg://"); ok {
		host := after
		// Strip path
		if i := strings.Index(host, "/"); i >= 0 {
			host = host[:i]
		}
		// Strip port
		if i := strings.LastIndex(host, ":"); i >= 0 {
			host = host[:i]
		}
		if len(host) == 66 { // hex-encoded PK length
			return host
		}
	}
	return ""
}

// printHealthResults prints the results and exits 1 when a service is down.
func printHealthResults(cmd *cobra.Command, results []visorapi.ServiceHealthEntry) {
	defer func() {
		if anyServiceDown(results) {
			cmdutil.Exit(1)
		}
	}()
	jsonOut, _ := cmd.Flags().GetBool(internal.JSONString) //nolint:errcheck
	if jsonOut {
		internal.PrintOutput(cmd.Flags(), results, "")
		return
	}
	tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SERVICE\tSTATUS\tLATENCY\tPROTOCOL\tVERSION\tPK") //nolint:errcheck,gosec
	for _, r := range results {
		transport := r.Transport
		if transport == "" {
			transport = "-"
		}
		ver := r.Version
		if ver == "" {
			ver = "-"
		}
		pk := extractPK(r.URL)
		if pk == "" {
			pk = "-"
		}
		status := r.Status
		latency := fmt.Sprintf("%dms", r.LatencyMs)
		if r.Status != "OK" {
			latency = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Name, status, latency, transport, ver, pk) //nolint:errcheck,gosec
	}
	tw.Flush() //nolint:errcheck,gosec
}

// anyServiceDown skips "N/A", which a visor gives for a service that its
// config does not name.
func anyServiceDown(results []visorapi.ServiceHealthEntry) bool {
	return slices.ContainsFunc(results, func(r visorapi.ServiceHealthEntry) bool {
		return r.Status != "OK" && r.Status != "N/A"
	})
}

// deploymentServices maps the name of each service to its base URL. The --*url
// overrides apply to the services that svc can also query one by one.
func deploymentServices() map[string]string {
	dep := svcDeployment()
	return map[string]string{
		"Transport Discovery": baseURLFor("tpd"),
		"DMSG Discovery":      baseURLFor("dmsgd"),
		"Address Resolver":    baseURLFor("ar"),
		"Route Finder":        dep.RouteFinder,
		"Service Discovery":   dep.ServiceDiscovery,
	}
}

// serviceByPK narrows services to the one with this key. A key that is not
// among them is asked at --port.
func serviceByPK(services map[string]string, service string) (map[string]string, error) {
	var pk cipher.PubKey
	if err := pk.Set(service); err != nil {
		return nil, fmt.Errorf("invalid --service pk %q: %w", service, err)
	}
	for name, url := range services {
		if extractPK(url) == pk.Hex() || extractPK(clirpc.DmsgURLForHTTP(url)) == pk.Hex() {
			return map[string]string{name: url}, nil
		}
	}
	return map[string]string{"service": fmt.Sprintf("dmsg://%s:%d", pk.Hex(), healthPort)}, nil
}

func queryServicesDirect(cmdFlags *pflag.FlagSet, services map[string]string) []visorapi.ServiceHealthEntry {
	// Query all services in parallel via visor RPC (DMSG).
	// This reduces total time from sum(per-service) to max(per-service).
	type result struct {
		entry visorapi.ServiceHealthEntry
	}
	ch := make(chan result, len(services))
	expected := 0

	for name, baseURL := range services {
		if baseURL == "" {
			continue
		}
		expected++
		go func(name, baseURL string) {
			url := strings.TrimSuffix(baseURL, "/") + "/health"
			entry := visorapi.ServiceHealthEntry{Name: name, URL: baseURL}

			start := time.Now()
			body, err := clirpc.FetchServiceURL(cmdFlags, url)
			entry.LatencyMs = time.Since(start).Milliseconds()

			if err != nil {
				entry.Status = "DOWN"
				ch <- result{entry: entry}
				return
			}

			var health map[string]any
			if json.Unmarshal(body, &health) == nil {
				if bi, ok := health["build_info"].(map[string]any); ok {
					if v, ok := bi["version"].(string); ok {
						entry.Version = v
					}
				}
				if entry.Version == "" {
					if v, ok := health["version"].(string); ok {
						entry.Version = v
					}
				}
			}
			entry.Status = "OK"
			ch <- result{entry: entry}
		}(name, baseURL)
	}

	var results []visorapi.ServiceHealthEntry
	for i := 0; i < expected; i++ {
		r := <-ch
		results = append(results, r.entry)
	}

	return results
}

// queryServiceViaServer fetches a single service's /health over dmsg
// through ONE pinned dmsg server, using a standalone direct client.
// This is how you test whether service X is reachable VIA server Y —
// it works even for direct-client services (the dmsg-discovery itself)
// that publish no discovery entry, because the direct client carries a
// synthetic entry delegating only the pinned server.
func queryServiceViaServer(cmd *cobra.Command) visorapi.ServiceHealthEntry {
	logging.SetLevel(logging.ErrorLevel)
	log := logging.MustGetLogger("svc-health")

	entry := visorapi.ServiceHealthEntry{Name: "service", Status: "DOWN"}

	if healthService == "" {
		internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--dmsg-server requires --service <service-pk>"))
	}
	var svcPK cipher.PubKey
	if err := svcPK.Set(healthService); err != nil {
		internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid --service pk %q: %w", healthService, err))
	}
	entry.URL = fmt.Sprintf("dmsg://%s:%d/health", svcPK.Hex(), healthPort)

	srv, err := resolveServerEntry(cmd.Flags(), healthViaServer, log)
	if err != nil {
		internal.PrintFatalError(cmd.Flags(), err)
	}
	entry.Transport = "dmsg via " + srv.Static.String()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	myPK, mySK := cipher.GenerateKeyPair()
	dClient := direct.NewClient(direct.GetAllEntries(cipher.PubKeys{myPK, svcPK}, []*disc.Entry{srv}), log)
	dmsgC, stop, err := direct.StartDmsg(ctx, log, myPK, mySK, dClient, dmsg.DefaultConfig())
	if err != nil {
		return entry // DOWN — couldn't even connect to the pinned server
	}
	defer stop()

	httpC := &http.Client{Transport: dmsghttp.MakeHTTPTransport(ctx, dmsgC), Timeout: 15 * time.Second}
	start := time.Now()
	resp, err := httpC.Get(fmt.Sprintf("http://%s:%d/health", svcPK.Hex(), healthPort))
	entry.LatencyMs = time.Since(start).Milliseconds()
	if err != nil {
		return entry // DOWN — service not reachable via this server
	}
	defer resp.Body.Close() //nolint:errcheck

	body, rerr := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var health map[string]any
	if rerr == nil && json.Unmarshal(body, &health) == nil {
		if bi, ok := health["build_info"].(map[string]any); ok {
			if v, ok := bi["version"].(string); ok {
				entry.Version = v
			}
		}
		if entry.Version == "" {
			if v, ok := health["version"].(string); ok {
				entry.Version = v
			}
		}
	}
	if resp.StatusCode == http.StatusOK {
		entry.Status = "OK"
	} else {
		entry.Status = fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return entry
}

func splitCarriers(s string) []string {
	var out []string
	for c := range strings.SplitSeq(s, ",") {
		if c = strings.TrimSpace(c); c != "" {
			out = append(out, c)
		}
	}
	return out
}

func carrierAddr(e *disc.Entry, carrier string) string {
	if e == nil || e.Server == nil {
		return ""
	}
	switch carrier {
	case "wt":
		return e.Server.AddressWT
	case "ws":
		return e.Server.AddressWS
	case "quic":
		return e.Server.AddressUDP
	case "tcp":
		return e.Server.Address
	}
	return ""
}

// resolveServerEntryLive returns the target server's CURRENT discovery entry
// (fresh AddressWT/CertHashWT/AddressUDP/AddressWS). It prefers the running
// visor — already connected to the dmsg-discovery — and falls back to a
// standalone bootstrap client when no visor is reachable.
func resolveServerEntryLive(flags *pflag.FlagSet, srvPK cipher.PubKey, log *logging.Logger) (*disc.Entry, error) {
	url := strings.TrimSuffix(deployment.Prod.DmsgDiscoveryDmsg, "/") + "/dmsg-discovery/all_servers"
	if body, err := clirpc.FetchServiceURL(flags, url); err == nil {
		var servers []*disc.Entry
		if json.Unmarshal(body, &servers) == nil {
			for _, s := range servers {
				if s.Static == srvPK && s.Server != nil {
					return s, nil
				}
			}
		}
	}
	// No visor (or it couldn't reach the disc) — bootstrap standalone.
	return fetchLiveServerEntry(context.Background(), srvPK, log)
}

// fetchLiveServerEntry bootstraps a standalone dmsg client through the embedded
// seed servers and fetches the target server's CURRENT discovery entry (fresh
// AddressWT/CertHashWT/AddressUDP/AddressWS), which a per-carrier probe needs.
func fetchLiveServerEntry(ctx context.Context, srvPK cipher.PubKey, log *logging.Logger) (*disc.Entry, error) {
	seeds := deployment.DmsgServerEntriesToDisc(deployment.Prod.DmsgServers)
	if len(seeds) == 0 {
		return nil, fmt.Errorf("no embedded seed dmsg servers to bootstrap through")
	}
	discPKHex := dmsg.ExtractPKFromDmsgAddr(deployment.Prod.DmsgDiscoveryDmsg)
	if discPKHex == "" {
		return nil, fmt.Errorf("no dmsg-discovery dmsg address in the embedded deployment")
	}
	var discPK cipher.PubKey
	if err := discPK.Set(discPKHex); err != nil {
		return nil, fmt.Errorf("invalid embedded dmsg-discovery pk %q: %w", discPKHex, err)
	}
	myPK, mySK := cipher.GenerateKeyPair()
	conf := dmsg.DefaultConfig()
	// Connect to several seeds to raise the odds one co-hosts the disc client.
	conf.MinSessions = min(len(seeds), 5)
	// Include discPK so GetAllEntries mints a synthetic entry delegating the
	// seed servers — otherwise dmsg can't route the all_servers request to it.
	dClient := direct.NewClient(direct.GetAllEntries(cipher.PubKeys{myPK, discPK}, seeds), log)
	bctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	dmsgC, stop, err := direct.StartDmsg(bctx, log, myPK, mySK, dClient, conf)
	if err != nil {
		return nil, fmt.Errorf("bootstrap dmsg client (to read live discovery): %w", err)
	}
	defer stop()
	// Server entries live in all_servers, NOT the per-PK /entry endpoint.
	httpC := &http.Client{Transport: dmsghttp.MakeHTTPTransport(ctx, dmsgC), Timeout: 15 * time.Second}
	dc := disc.NewHTTP(fmt.Sprintf("http://%s:80", discPKHex), httpC, log)
	servers, err := dc.AllServers(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetch all_servers over dmsg: %w", err)
	}
	for _, s := range servers {
		if s.Static == srvPK {
			if s.Server == nil {
				return nil, fmt.Errorf("%s has no server section in discovery", srvPK)
			}
			return s, nil
		}
	}
	return nil, fmt.Errorf("%s not found in dmsg-discovery all_servers", srvPK)
}

// probeOneCarrier dials the server over ONE carrier with a clean standalone
// client (no fallback, so a failure isolates that carrier) and reports whether
// a direct session established.
func probeOneCarrier(ctx context.Context, srvPK cipher.PubKey, entry *disc.Entry, carrier string, log *logging.Logger) CarrierProbe {
	// skynet is the fifth carrier and the one this probe cannot run. The other
	// four are dialed natively by a standalone client from an address the
	// server advertises in discovery. skynet is neither: its "entry" is
	// synthesized locally (dmsg.SkynetAddr, client_relay.go) for a visor acting
	// as a relay, and dialing it needs a Config.SessionDialer backed by a
	// router — which a standalone CLI client has not got.
	//
	// Saying so beats reporting "not-advertised", which is true of the
	// discovery entry and utterly misleading about the carrier.
	if carrier == dmsg.CarrierSkynet {
		return CarrierProbe{
			Carrier: carrier,
			Addr:    dmsg.SkynetAddr(srvPK, skyenv.DmsgRelayPort),
			Status:  "needs-visor",
			Error: "the skynet carrier rides a skywire transport to the peer's relay acceptor, " +
				"so it needs the visor's router: check it with `skywire cli dmsg sessions` " +
				"(carrier column) or `skywire cli dmsg attach`, not this standalone probe",
		}
	}
	res := CarrierProbe{Carrier: carrier, Addr: carrierAddr(entry, carrier)}
	if res.Addr == "" {
		res.Status = "not-advertised"
		return res
	}
	conf := dmsg.DefaultConfig()
	conf.Carriers = []string{carrier}
	conf.MinSessions = 1
	myPK, mySK := cipher.GenerateKeyPair()
	dClient := direct.NewClient(direct.GetAllEntries(cipher.PubKeys{myPK, srvPK}, []*disc.Entry{entry}), log)
	cctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	t0 := time.Now()
	dmsgC, stop, err := direct.StartDmsg(cctx, log, myPK, mySK, dClient, conf)
	res.LatencyMs = time.Since(t0).Milliseconds()
	if err != nil {
		res.Status = "FAIL"
		res.Error = err.Error()
		return res
	}
	defer stop()
	got := ""
	for _, s := range dmsgC.SessionCarriers() {
		if s.ServerPK == srvPK {
			got = s.Carrier
		}
	}
	switch {
	case got == carrier:
		res.Status = "OK"
	case got != "":
		res.Status = "OK(" + got + ")"
	default:
		res.Status = "FAIL"
		res.Error = "session not established on " + carrier
	}
	return res
}

func probeServerCarriers(cmd *cobra.Command) {
	logging.SetLevel(logging.ErrorLevel)
	log := logging.MustGetLogger("svc-health")
	pkHex := healthViaServer
	if at := strings.IndexByte(pkHex, '@'); at > 0 {
		pkHex = pkHex[:at]
	}
	var srvPK cipher.PubKey
	if err := srvPK.Set(pkHex); err != nil {
		internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid --dmsg-server pk %q: %w", pkHex, err))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	entry, err := resolveServerEntryLive(cmd.Flags(), srvPK, log)
	if err != nil {
		internal.PrintFatalError(cmd.Flags(), err)
	}
	// Diagnostic: hold a session on --hold-carrier to the same server in THIS
	// process for the duration of the probes. If probing wt fails only while a
	// quic session is held, that isolates in-process (quic-go) interference.
	if healthHoldCarrier != "" {
		if addr := carrierAddr(entry, healthHoldCarrier); addr == "" {
			cmdutil.Eprintf("(hold-carrier %s not advertised by %s; skipping hold)\n", healthHoldCarrier, srvPK.Hex())
		} else {
			hConf := dmsg.DefaultConfig()
			hConf.Carriers = []string{healthHoldCarrier}
			hConf.MinSessions = 1
			hPK, hSK := cipher.GenerateKeyPair()
			hClient := direct.NewClient(direct.GetAllEntries(cipher.PubKeys{hPK, srvPK}, []*disc.Entry{entry}), log)
			hCtx, hCancel := context.WithTimeout(ctx, 15*time.Second)
			hC, hStop, herr := direct.StartDmsg(hCtx, log, hPK, hSK, hClient, hConf)
			hCancel()
			if herr != nil {
				cmdutil.Eprintf("(could not hold a %s session to %s: %v; probing anyway)\n", healthHoldCarrier, srvPK.Hex(), herr)
			} else {
				got := ""
				for _, s := range hC.SessionCarriers() {
					if s.ServerPK == srvPK {
						got = s.Carrier
					}
				}
				cmdutil.Eprintf("holding a %s session to %s (landed on %q) during probes\n", healthHoldCarrier, srvPK.Hex(), got)
				defer hStop()
			}
		}
	}
	var results []CarrierProbe
	for _, c := range splitCarriers(healthCarriers) {
		results = append(results, probeOneCarrier(ctx, srvPK, entry, c, log))
	}
	if jsonOut, _ := cmd.Flags().GetBool(internal.JSONString); jsonOut { //nolint:errcheck
		internal.PrintOutput(cmd.Flags(), map[string]any{"server": srvPK.Hex(), "carriers": results}, "")
		return
	}
	cmdutil.Printf("dmsg server %s — direct per-carrier reachability:\n", srvPK.Hex())
	tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "CARRIER\tSTATUS\tLATENCY\tADDR\tERROR") //nolint:errcheck,gosec
	for _, r := range results {
		lat := "-"
		if strings.HasPrefix(r.Status, "OK") {
			lat = fmt.Sprintf("%dms", r.LatencyMs)
		}
		e := r.Error
		if len(e) > 64 {
			e = e[:64]
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.Carrier, r.Status, lat, r.Addr, e) //nolint:errcheck,gosec
	}
	tw.Flush() //nolint:errcheck,gosec
}

// resolveServerEntry turns a "--dmsg-server" spec into a dmsg server
// entry. Accepts "<pk>" (address resolved from the discovery's
// all_servers) or "<pk>@<host:port>" (no discovery dependency).
func resolveServerEntry(flags *pflag.FlagSet, spec string, log *logging.Logger) (*disc.Entry, error) {
	pkHex, addr := spec, ""
	if at := strings.IndexByte(spec, '@'); at > 0 {
		pkHex, addr = spec[:at], spec[at+1:]
	}
	var srvPK cipher.PubKey
	if err := srvPK.Set(pkHex); err != nil {
		return nil, fmt.Errorf("--dmsg-server: invalid server pk %q: %w", pkHex, err)
	}
	if addr != "" {
		return &disc.Entry{Static: srvPK, Server: &disc.Server{Address: addr}}, nil
	}
	// The embedded list needs no network and has every prod dmsg server.
	for _, e := range deployment.Prod.DmsgServers {
		if e.Static == srvPK.String() {
			return &disc.Entry{Static: srvPK, Server: &disc.Server{Address: e.Server.Address}}, nil
		}
	}
	entry, err := resolveServerEntryLive(flags, srvPK, log)
	if err != nil {
		return nil, fmt.Errorf("--dmsg-server: %w (or pass <pk>@<host:port>)", err)
	}
	return entry, nil
}
