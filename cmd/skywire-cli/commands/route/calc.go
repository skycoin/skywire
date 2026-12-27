// Package cliroute cmd/skywire-cli/commands/route/calc.go c4-vis-cli
package cliroute

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	routeFinder "github.com/skycoin/skywire/pkg/deployment/rf/store"
	"github.com/skycoin/skywire/pkg/deployment/tpd/store"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/visor/rpcgrpc"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

var (
	calcEnable    bool
	calcDisable   bool
	calcTimeout   time.Duration
	tpdURL        string
	calcMinHops   uint16
	calcMaxHops   uint16
	calcCount     int
	calcSource    string
	calcQueueCap  int
	calcByLatency bool
	calcCapacity  bool
)

// calcByLatencyPool is how many routes --by-latency compares at least. The
// search finds the shortest first, and the fastest may have more hops.
const calcByLatencyPool = 128

func init() {
	calcCmd.Flags().BoolVar(&calcEnable, "enable", false, "enable local route calculation in visor")
	calcCmd.Flags().BoolVar(&calcDisable, "disable", false, "disable local route calculation in visor")
	calcCmd.Flags().DurationVarP(&calcTimeout, "timeout", "t", 30*time.Second, "request timeout")
	calcCmd.Flags().StringVarP(&tpdURL, "tpd", "a", deployment.Prod.TransportDiscovery, "transport discovery URL")
	calcCmd.Flags().Uint16VarP(&calcMinHops, "min", "n", 0, "minimum hops (0 = use visor's routing.min_hops, fallback 1)")
	calcCmd.Flags().Uint16VarP(&calcMaxHops, "max", "x", 5, "maximum hops")
	calcCmd.Flags().IntVarP(&calcCount, "count", "c", 1, "max routes to return (0 = all matching)")
	calcCmd.Flags().StringVar(&calcSource, "source", "tpd", "transport graph source: tpd (HTTP) | tps (AUTHORITATIVE: src+dst own transports via the setup node, same path as tp --remote; TPD-independent, single-intermediate). dht|auto are accepted for compatibility and also read from TPD, since the DHT store was removed; dht and tps force the non-streaming local-compute path")
	calcCmd.Flags().IntVar(&calcQueueCap, "queue-cap", 0, "BFS queue cap (0 = server/local default ~200K, negative = unbounded)")
	calcCmd.Flags().BoolVar(&calcByLatency, "by-latency", false, "rank routes by cumulative transport latency (lowest first); skips the streaming gRPC path since the full set has to be in hand to sort")
	calcCmd.Flags().BoolVar(&calcCapacity, "capacity", false, "instead of listing routes, report how many disjoint SINGLE-INTERMEDIATE routes CAN exist to the destination — the warm-standby mux pool ceiling. Uses only this visor's + the destination's own transports (setup-node/attached-visor RPC) intersected by peer PK; TPD-free and zero Route-Finder load")
	// Hidden long-form aliases so the hop-bound vocabulary matches
	// `route find` / `route trace` (--min/--max stay the visible spelling).
	calcCmd.Flags().Uint16Var(&calcMinHops, "min-hops", 0, "minimum hops (alias for --min)")
	calcCmd.Flags().Uint16Var(&calcMaxHops, "max-hops", 5, "maximum hops (alias for --max)")
	calcCmd.Flags().MarkHidden("min-hops") //nolint:errcheck,gosec
	calcCmd.Flags().MarkHidden("max-hops") //nolint:errcheck,gosec
	clirpc.RegisterFetchFlags(calcCmd)
}

// validCalcSource reports whether s is an accepted --source value.
// Kept as a single source of truth so the up-front validation and the
// local-compute switch agree on the accepted set (tpd|tps|auto|dht).
func validCalcSource(s string) bool {
	switch strings.ToLower(s) {
	case "tpd", "tps", "auto", "dht":
		return true
	default:
		return false
	}
}

var calcCmd = &cobra.Command{
	Use:   "calc [<src-pk>] <dst-pk>",
	Short: "Calculate routes locally or control visor's local route calculation",
	Long: `Calculate routes locally using transport discovery data

	skywire cli route calc <dst-pk>           - calculate route to destination
	skywire cli route calc <src-pk> <dst-pk>  - calculate route between two visors
	skywire cli route calc --enable           - enable local route calculation in visor
	skywire cli route calc --disable          - disable local route calculation in visor`,
	Run: func(cmd *cobra.Command, args []string) {
		if calcEnable && calcDisable {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("cannot use both --enable and --disable"))
		}

		// Validate --source up front so an unknown value is rejected on
		// EVERY path. Previously only the local-compute fallback checked
		// it, so the streaming gRPC path silently accepted (and ignored)
		// a bogus --source and returned a route anyway.
		if !validCalcSource(calcSource) {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid --source %q; expected tpd|tps|auto|dht", calcSource))
		}

		// Handle config flags
		if calcEnable || calcDisable {
			rpcClient, err := clirpc.Client(cmd.Flags())
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			if calcEnable {
				err := rpcClient.SetCalculateRoutes(true)
				internal.Catch(cmd.Flags(), err)
				internal.PrintOutput(cmd.Flags(), map[string]string{"status": "enabled"}, "local route calculation enabled\n")
			} else {
				err := rpcClient.SetCalculateRoutes(false)
				internal.Catch(cmd.Flags(), err)
				internal.PrintOutput(cmd.Flags(), map[string]string{"status": "disabled"}, "local route calculation disabled\n")
			}
			return
		}

		// No flags and no args - show status
		if len(args) == 0 {
			rpcClient, err := clirpc.Client(cmd.Flags())
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			status, err := rpcClient.GetCalculateRoutes()
			internal.Catch(cmd.Flags(), err)
			if status {
				internal.PrintOutput(cmd.Flags(), map[string]bool{"enabled": true}, "local route calculation is enabled\n")
			} else {
				internal.PrintOutput(cmd.Flags(), map[string]bool{"enabled": false}, "local route calculation is disabled\n")
			}
			return
		}

		// Calculate route with provided PKs
		var srcPK, dstPK cipher.PubKey

		// Try the visor RPC once for both srcPK fallback and min_hops default.
		// Best-effort: if RPC isn't available we fall back to local config / 1.
		rpcClient, _ := clirpc.Client(cmd.Flags()) //nolint:errcheck

		if len(args) == 1 {
			if rpcClient != nil {
				if overview, err := rpcClient.Overview(); err == nil {
					srcPK = overview.PubKey
				}
			}
			if srcPK.Null() {
				configPath := findConfig()
				if configPath != "" {
					conf, err := visorconfig.ReadFile(configPath)
					if err == nil {
						srcPK = conf.PK
					}
				}
			}
			if srcPK.Null() {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("could not determine source public key"))
			}
			internal.Catch(cmd.Flags(), dstPK.Set(args[0]))
		} else {
			internal.Catch(cmd.Flags(), srcPK.Set(args[0]))
			internal.Catch(cmd.Flags(), dstPK.Set(args[1]))
		}

		// Resolve min_hops: 0 means "ask the visor what it would use".
		minHops := calcMinHops
		if minHops == 0 {
			if rpcClient != nil {
				if n, err := rpcClient.GetMinHops(); err == nil {
					minHops = n
				}
			}
			if minHops == 0 {
				minHops = 1
			}
		}

		ctx, cancel := context.WithTimeout(context.Background(), calcTimeout)
		defer cancel()

		// Prefer streaming via the local visor's gRPC endpoint when
		// available. The server-side BFS emits each path as soon as
		// it's found; the CLI prints them as they arrive without
		// holding the full result set in memory. This is the only
		// path that can handle --count 0 (unbounded) on dense graphs
		// without OOMing the CLI.
		// gRPC streaming path emits routes one-by-one as the BFS
		// finds them; sorting by latency needs the full set in hand,
		// so --by-latency forces the local-compute path below.
		// tps assembles its graph from the src+dst OWN transports (visor
		// RPC + setup-node), not the TPD snapshot the gRPC BFS streams
		// over, so — like dht — it must take the local-compute path below.
		// --capacity: how many disjoint SINGLE-INTERMEDIATE routes CAN exist to the
		// destination. It does NOT enumerate the TPD graph (that OOMs on a dense
		// mesh) — it needs only two transport sets: this visor's own transports and
		// the destination's (the latter read via the setup node, or the attached
		// visor's RPC), then intersects their peer PKs. Every peer both ends share is
		// a disjoint local->relay->exit route; a direct local<->exit transport adds
		// one more. Bounded, TPD-free, and zero load on the Route Finder.
		if calcCapacity {
			entries, err := fetchTPSTransports(rpcClient, srcPK, dstPK)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("capacity: %w", err))
			}
			report, text := routeCapacityTPS(srcPK, dstPK, entries)
			internal.PrintOutput(cmd.Flags(), report, text)
			return
		}
		if !calcByLatency && rpcClient != nil && strings.ToLower(calcSource) != "dht" && strings.ToLower(calcSource) != "tps" {
			if err := streamRoutesViaGRPC(ctx, cmd, srcPK, dstPK, minHops, calcMaxHops, calcCount, calcQueueCap, calcSource, tpdURL); err == nil {
				return
			} else if !isFallbackEligible(err) {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			// fallback to local compute below
		}

		// Local fallback path: bounded count only. The streaming path
		// above is the right tool for unbounded; this branch is for
		// offline use (no visor RPC) where memory pressure is on the
		// caller's machine but they explicitly chose this mode.
		count := calcCount
		if count <= 0 {
			count = math.MaxInt32
		}
		if calcByLatency {
			count = max(count, calcByLatencyPool)
		}

		var entries []*transport.Entry
		var err error
		// --source dht / auto previously walked the local DHT store
		// before falling back to TPD. The DHT subsystem has been
		// removed; both modes now go straight to TPD. Note that dht is
		// not merely an alias: it is excluded from the streaming gRPC
		// path above, so it still selects the local-compute branch.
		switch strings.ToLower(calcSource) {
		case "tpd", "auto", "dht":
			entries, err = fetchAllTransports(ctx, cmd.Flags(), tpdURL)
		case "tps":
			// AUTHORITATIVE source: build the graph from the src and dst
			// visors' OWN live transports rather than TPD's under-
			// reflecting global snapshot. The destination's transports are
			// fetched via the embedded Transport Setup Node (the same
			// setup-node RPC `tp --remote <pk>` uses), so a single-
			// intermediate S->I->D route is computable even when the exit's
			// transports never fully land in TPD's CXO — the fill gap that
			// otherwise starves the adaptive mux of disjoint legs.
			entries, err = fetchTPSTransports(rpcClient, srcPK, dstPK)
		default:
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid --source %q; expected tpd|tps|auto|dht", calcSource))
		}
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		if len(entries) == 0 {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("no transport entries available from %s", calcSource))
		}

		memStore := newMemoryStoreFromEntries(entries)
		graph, err := routeFinder.NewGraphWithDepth(ctx, memStore, srcPK, int(calcMaxHops))
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to build graph: %w", err))
		}

		routes, err := graph.GetRoute(ctx, srcPK, dstPK, int(minHops), int(calcMaxHops), count)
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("no route found: %w", err))
		}

		type routePair struct {
			Forward       []routing.Hop `json:"forward"`
			Reverse       []routing.Hop `json:"reverse"`
			CumLatencyMS  float64       `json:"cum_latency_ms,omitempty"`
			FullyMeasured bool          `json:"has_full_latency,omitempty"`
		}
		pairs := make([]routePair, len(routes))
		for i, r := range routes {
			fwd := r.Hops
			pairs[i] = routePair{Forward: fwd, Reverse: reverseHops(fwd)}
		}

		// --by-latency: fetch per-visor metrics, build a tp→latency
		// map, fold into each route, sort. Skipped when the flag is
		// off so we don't pay the metric-fetch cost for the default
		// no-sort emit.
		if calcByLatency {
			hopsView := make([][]routing.Hop, len(pairs))
			for i := range pairs {
				hopsView[i] = pairs[i].Forward
			}
			latencyByTpID, lookupErr := fetchTpLatencyMap(cmd, hopsView)
			if lookupErr != nil {
				cmdutil.Eprintf("calc: metric fetch partial failure: %v (routes still listed; some routes may sort with +Inf latency)\n", lookupErr)
			}
			for i := range pairs {
				cum, allMeasured := cumulativeLatencyMS(pairs[i].Forward, latencyByTpID)
				pairs[i].CumLatencyMS = cum
				pairs[i].FullyMeasured = allMeasured
			}
			sort.SliceStable(pairs, func(i, j int) bool {
				// All-measured wins ties against partially-measured;
				// inside each class the lower cumulative latency wins.
				if pairs[i].FullyMeasured != pairs[j].FullyMeasured {
					return pairs[i].FullyMeasured
				}
				return pairs[i].CumLatencyMS < pairs[j].CumLatencyMS
			})
			if calcCount > 0 && len(pairs) > calcCount {
				pairs = pairs[:calcCount]
			}
		}

		var textBuf strings.Builder
		for i, p := range pairs {
			if i > 0 {
				textBuf.WriteString("\n\n")
			}
			if calcCount != 1 {
				fmt.Fprintf(&textBuf, "[%d/%d]\n", i+1, len(pairs))
			}
			if calcByLatency {
				if p.FullyMeasured {
					fmt.Fprintf(&textBuf, "cumulative latency: %.2f ms\n", p.CumLatencyMS)
				} else {
					fmt.Fprintf(&textBuf, "cumulative latency: %.2f ms  (measured hops only; some unmeasured)\n", p.CumLatencyMS)
				}
			}
			fmt.Fprintf(&textBuf, "forward: %v\nreverse: %v", p.Forward, p.Reverse)
		}
		textBuf.WriteString("\n")

		// Preserve the single-route shape for back-compat when --count=1.
		if calcCount == 1 && len(pairs) == 1 {
			internal.PrintOutput(cmd.Flags(), pairs[0], textBuf.String())
			return
		}
		internal.PrintOutput(cmd.Flags(), pairs, textBuf.String())
	},
}

// routeCapacityInfo is the --capacity report: how many disjoint SINGLE-INTERMEDIATE
// routes CAN exist to the destination — the ceiling the warm-standby mux pool can
// hold. It is computed from just two transport sets (this visor's own transports and
// the destination's), intersecting their peer PKs: every peer BOTH ends have a
// transport to is a disjoint local->relay->exit route, and a direct local<->exit
// transport adds one more. These are POSSIBLE routes, not instantiated route groups.
type routeCapacityInfo struct {
	Dst    string `json:"dst"`
	Direct bool   `json:"direct"`
	// DirectTransports counts distinct direct local<->exit transports (>1 when the
	// two share more than one transport type).
	DirectTransports int `json:"direct_transports"`
	// SingleRelayRoutes is the number of shared intermediates — each is one disjoint
	// two-hop route. ShortDisjointRoutes adds the direct route when present: the
	// warm-standby pool ceiling for <=1-relay (low-latency) routes.
	SingleRelayRoutes   int `json:"single_relay_routes"`
	ShortDisjointRoutes int `json:"short_disjoint_routes"`
	// LocalPeers / DstPeers are each end's distinct transport peers (excluding each
	// other); the smaller bounds how many shared intermediates can exist.
	LocalPeers int `json:"local_peers"`
	DstPeers   int `json:"dst_peers"`
	// RelayTypes maps the route's transport type (the less-preferred of its two hop
	// types — a route is only as good as its worse hop) to the number of relays it
	// serves, so the type mix of the pool is visible.
	RelayTypes map[string]int `json:"relay_types"`
}

// routeCapacityTPS computes single-intermediate route capacity from the combined
// own-transport sets of src and dst (as returned by fetchTPSTransports): it keeps,
// per peer, the most-preferred transport type each end has to it, then intersects.
// Per-edge type preference uses tptypes.TypePreference (STCPR>QUIC>SUDPH>...), so a
// relay reachable by several types is scored by its best on each side.
func routeCapacityTPS(src, dst cipher.PubKey, entries []*transport.Entry) (routeCapacityInfo, string) {
	srcPeers := map[cipher.PubKey]tptypes.Type{}
	dstPeers := map[cipher.PubKey]tptypes.Type{}
	directCount := 0
	var directBest *tptypes.Type
	keepBest := func(m map[cipher.PubKey]tptypes.Type, peer cipher.PubKey, t tptypes.Type) {
		if cur, ok := m[peer]; !ok || tptypes.TypePreference(t) < tptypes.TypePreference(cur) {
			m[peer] = t
		}
	}
	for _, e := range entries {
		if e == nil {
			continue
		}
		if e.ContainsEdge(src) {
			if r := e.RemoteEdge(src); r == dst {
				directCount++
				if directBest == nil || tptypes.TypePreference(e.Type) < tptypes.TypePreference(*directBest) {
					tt := e.Type
					directBest = &tt
				}
			} else {
				keepBest(srcPeers, r, e.Type)
			}
		}
		if e.ContainsEdge(dst) {
			if r := e.RemoteEdge(dst); r != src {
				keepBest(dstPeers, r, e.Type)
			}
		}
	}

	relayTypes := map[string]int{}
	relays := 0
	for peer, stype := range srcPeers {
		dtype, ok := dstPeers[peer]
		if !ok {
			continue
		}
		relays++
		// The route is only as good as its worse hop: report the less-preferred type.
		rt := stype
		if tptypes.TypePreference(dtype) > tptypes.TypePreference(stype) {
			rt = dtype
		}
		relayTypes[string(rt)]++
	}

	info := routeCapacityInfo{
		Dst:               dst.Hex(),
		Direct:            directCount > 0,
		DirectTransports:  directCount,
		SingleRelayRoutes: relays,
		LocalPeers:        len(srcPeers),
		DstPeers:          len(dstPeers),
		RelayTypes:        relayTypes,
	}
	info.ShortDisjointRoutes = relays
	if info.Direct {
		info.ShortDisjointRoutes++
	}

	// Sorted type mix for the text line, most-preferred first.
	types := make([]string, 0, len(relayTypes))
	for t := range relayTypes {
		types = append(types, t)
	}
	slices.SortFunc(types, func(a, b string) int {
		return cmp.Compare(tptypes.TypePreference(tptypes.Type(a)), tptypes.TypePreference(tptypes.Type(b)))
	})
	var mix strings.Builder
	for i, t := range types {
		if i > 0 {
			mix.WriteString(" ")
		}
		fmt.Fprintf(&mix, "%s:%d", t, relayTypes[t])
	}

	var b strings.Builder
	fmt.Fprintf(&b, "route capacity to %s (single-intermediate; own+peer transports, TPD-free)\n", dst.Hex())
	directType := "-"
	if directBest != nil {
		directType = string(*directBest)
	}
	fmt.Fprintf(&b, "  direct local<->exit:          %v (%d transport(s), best %s)\n", info.Direct, info.DirectTransports, directType)
	fmt.Fprintf(&b, "  single-relay disjoint routes: %d   <- shared intermediates, each a disjoint 2-hop route\n", info.SingleRelayRoutes)
	fmt.Fprintf(&b, "  short disjoint total:         %d   <- warm-standby pool ceiling (<=1 relay)\n", info.ShortDisjointRoutes)
	fmt.Fprintf(&b, "  local peers: %d   exit peers: %d   (smaller bounds the intersection)\n", info.LocalPeers, info.DstPeers)
	if mix.Len() > 0 {
		fmt.Fprintf(&b, "  relay route types (worse hop): %s\n", mix.String())
	}
	return info, b.String()
}

// streamRoutesViaGRPC opens the visor's StreamCalcRoutes gRPC stream and
// prints each route as it arrives. JSON mode collects routes into a slice
// and emits one final array; text mode writes one route per arrival
// directly to stdout (no full-result buffering, so --count 0 is safe).
func streamRoutesViaGRPC(
	ctx context.Context,
	cmd *cobra.Command,
	srcPK, dstPK cipher.PubKey,
	minHops, maxHops uint16,
	count, queueCap int,
	source, tpdU string,
) error {
	grpcClient, err := rpcgrpc.NewPingClient(clirpc.AddrOfRun())
	if err != nil {
		return fmt.Errorf("grpc dial: %w", err)
	}
	defer grpcClient.Close() //nolint:errcheck,gosec

	type routePair struct {
		Forward []routing.Hop `json:"forward"`
		Reverse []routing.Hop `json:"reverse"`
	}
	jsonOut, _ := cmd.Flags().GetBool(internal.JSONString) //nolint:errcheck
	var collected []routePair

	emitted := 0
	cb := func(r *rpcgrpc.CalcRoute) bool {
		fwd, err := protoHopsToRouting(r.Hops)
		if err != nil {
			cmdutil.Eprintf("calc: skipping malformed route: %v\n", err)
			return true
		}
		rev := reverseHops(fwd)
		emitted++

		if jsonOut {
			collected = append(collected, routePair{Forward: fwd, Reverse: rev})
			return count == 0 || emitted < count
		}

		// Text streaming: print as it arrives.
		if emitted > 1 {
			cmdutil.Println()
		}
		if count != 1 {
			cmdutil.Printf("[%d]\n", emitted)
		}
		cmdutil.Printf("forward: %v\nreverse: %v\n", fwd, rev)
		return count == 0 || emitted < count
	}

	if err := grpcClient.StreamCalcRoutes(
		ctx,
		srcPK.String(),
		dstPK.String(),
		int32(minHops),  //nolint:gosec
		int32(maxHops),  //nolint:gosec
		int32(count),    //nolint:gosec
		int32(queueCap), //nolint:gosec
		source,
		tpdU,
		cb,
	); err != nil {
		if emitted == 0 {
			return fmt.Errorf("no route found: %w", err)
		}
		// Some routes arrived before the stream errored; treat as success.
		cmdutil.Eprintf("calc: stream ended early: %v\n", err)
	}

	if emitted == 0 {
		return fmt.Errorf("no route found: %w", routeFinder.ErrRouteNotFound)
	}
	if jsonOut {
		// Single-route back-compat shape preserved when count=1.
		if count == 1 && len(collected) == 1 {
			out, _ := json.Marshal(collected[0]) //nolint:errcheck
			cmdutil.Println(string(out))
		} else {
			out, _ := json.Marshal(collected) //nolint:errcheck
			cmdutil.Println(string(out))
		}
	}
	return nil
}

// protoHopsToRouting decodes the wire-form CalcHops back into the
// routing.Hop shape used by the rest of the CLI's printing/JSON code.
func protoHopsToRouting(hops []*rpcgrpc.CalcHop) ([]routing.Hop, error) {
	out := make([]routing.Hop, 0, len(hops))
	for _, h := range hops {
		tpID, err := uuid.Parse(h.TpId)
		if err != nil {
			return nil, fmt.Errorf("tp_id: %w", err)
		}
		var from, to cipher.PubKey
		if err := from.Set(h.From); err != nil {
			return nil, fmt.Errorf("from: %w", err)
		}
		if err := to.Set(h.To); err != nil {
			return nil, fmt.Errorf("to: %w", err)
		}
		out = append(out, routing.Hop{TpID: tpID, From: from, To: to})
	}
	return out, nil
}

// isFallbackEligible reports whether a gRPC-side calc error should
// trigger the local fallback path. A connection error (gRPC server not
// up, address invalid) is eligible; a logical error from the server
// (no route, invalid PK) is final.
func isFallbackEligible(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "grpc dial") ||
		strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "no such host") ||
		strings.Contains(msg, "transport: Error")
}

func findConfig() string {
	if _, err := os.Stat(skyenv.SkywirePath + "/" + skyenv.ConfigJSON); err == nil {
		return skyenv.SkywirePath + "/" + skyenv.ConfigJSON
	}
	if _, err := os.Stat(skyenv.ConfigName); err == nil {
		return skyenv.ConfigName
	}
	return ""
}

func reverseHops(fwd []routing.Hop) []routing.Hop {
	rev := make([]routing.Hop, len(fwd))
	for i, hop := range fwd {
		rev[len(fwd)-1-i] = routing.Hop{TpID: hop.TpID, From: hop.To, To: hop.From}
	}
	return rev
}

func fetchAllTransports(_ context.Context, cmdFlags *pflag.FlagSet, tpdAddr string) ([]*transport.Entry, error) {
	url := strings.TrimSuffix(tpdAddr, "/") + "/all-transports"
	// Use visor RPC → DMSG direct → HTTP fallback chain so the CLI picks
	// up whatever transport the visor is configured to use.
	body, err := clirpc.FetchServiceURL(cmdFlags, url)
	if err != nil {
		return nil, err
	}
	var entries []*transport.Entry
	if err := json.Unmarshal(body, &entries); err != nil {
		return nil, err
	}
	return entries, nil
}

// fetchTPSTransports assembles the transport graph for `--source tps`
// from AUTHORITATIVE per-visor data: the source visor's own transports
// unioned with the destination visor's own transports. This is exactly
// what the local BFS needs to enumerate every single-intermediate
// S->I->D route (an intermediate I qualifies iff src holds a transport
// to I AND dst holds a transport to I), and it never consults TPD.
//
// The destination's live transports come from the embedded Transport
// Setup Node (rpcClient.TPSGetTransports — the same setup-node query
// `tp --remote <pk>` uses), so the graph reflects the exit's real
// connectivity even when TPD's CXO view under-reflects it (the fill gap
// that starves the adaptive mux of disjoint legs). Each side is read
// locally when its PK is this visor (rpcClient.Transports), otherwise
// via TPS. Entries are deduped by transport ID.
//
// This mirrors, for the CLI, the router's default-on RSN-oracle 2-hop
// path (pkg/router/rsn_oracle_routes.go), which already computes
// single-intermediate routes from the destination's own transports —
// giving operators a way to reproduce and test that planning offline.
func fetchTPSTransports(rpcClient visorapi.API, srcPK, dstPK cipher.PubKey) ([]*transport.Entry, error) {
	if rpcClient == nil {
		return nil, fmt.Errorf("--source tps requires a running visor RPC (TPS is served by the local visor)")
	}

	var localPK cipher.PubKey
	if ov, err := rpcClient.Overview(); err == nil {
		localPK = ov.PubKey
	}

	byID := make(map[uuid.UUID]*transport.Entry)
	add := func(id uuid.UUID, local, remote cipher.PubKey, t tptypes.Type) {
		if id == (uuid.UUID{}) {
			id = transport.MakeTransportID(local, remote, t)
		}
		if _, ok := byID[id]; ok {
			return
		}
		e := transport.MakeEntry(local, remote, t, transport.LabelSkycoin)
		e.ID = id
		byID[id] = &e
	}

	// ownTransports adds pk's OWN live transports: read locally when pk is
	// this visor, otherwise fetched via the embedded TPS (a setup-node
	// query dialed to pk over dmsg).
	ownTransports := func(pk cipher.PubKey) error {
		if !localPK.Null() && pk == localPK {
			sums, err := rpcClient.Transports(nil, nil, false)
			if err != nil {
				return fmt.Errorf("local transports: %w", err)
			}
			for _, s := range sums {
				if s == nil || s.Setup {
					continue
				}
				add(s.ID, s.Local, s.Remote, s.Type)
			}
			return nil
		}
		tps, err := rpcClient.TPSGetTransports(pk)
		if err != nil {
			return fmt.Errorf("tps get-transports %s: %w", pk, err)
		}
		for _, t := range tps {
			add(t.ID, t.Local, t.Remote, tptypes.Type(t.Type))
		}
		return nil
	}

	if err := ownTransports(srcPK); err != nil {
		return nil, err
	}
	if err := ownTransports(dstPK); err != nil {
		return nil, err
	}

	entries := make([]*transport.Entry, 0, len(byID))
	for _, e := range byID {
		entries = append(entries, e)
	}
	return entries, nil
}

// memoryStore wraps fetched transports to implement store.Store for route-finder's Graph
type memoryStore struct {
	entries []*transport.Entry
	byEdge  map[cipher.PubKey][]*transport.Entry
}

func newMemoryStoreFromEntries(entries []*transport.Entry) *memoryStore {
	byEdge := make(map[cipher.PubKey][]*transport.Entry)
	for _, e := range entries {
		if e != nil {
			byEdge[e.Edges[0]] = append(byEdge[e.Edges[0]], e)
			byEdge[e.Edges[1]] = append(byEdge[e.Edges[1]], e)
		}
	}
	return &memoryStore{entries: entries, byEdge: byEdge}
}

func (s *memoryStore) GetTransportsByEdgeNoLatency(ctx context.Context, pk cipher.PubKey) ([]*transport.Entry, error) {
	return s.GetTransportsByEdge(ctx, pk)
}

func (s *memoryStore) GetTransportsByEdge(_ context.Context, pk cipher.PubKey) ([]*transport.Entry, error) {
	if tps, ok := s.byEdge[pk]; ok {
		return tps, nil
	}
	return nil, store.ErrTransportNotFound
}

// Unused interface methods - stubs for store.Store compliance
func (s *memoryStore) RegisterTransport(context.Context, cipher.PubKey, *transport.SignedEntry) error {
	return nil
}
func (s *memoryStore) RegisterTransportsBatch(context.Context, cipher.PubKey, []*transport.SignedEntry) error {
	return nil
}
func (s *memoryStore) DeregisterTransport(context.Context, uuid.UUID) error { return nil }
func (s *memoryStore) GetTransportByID(context.Context, uuid.UUID) (*transport.Entry, error) {
	return nil, nil
}
func (s *memoryStore) GetNumberOfTransports(context.Context) (map[tptypes.Type]int, error) {
	return nil, nil
}
func (s *memoryStore) GetTransportSummary(context.Context, bool) (*store.TransportSummary, error) {
	return &store.TransportSummary{ByType: map[string]int{}}, nil
}
func (s *memoryStore) GetAllTransports(context.Context, bool) ([]*transport.Entry, error) {
	return s.entries, nil
}
func (s *memoryStore) UpdateBandwidth(context.Context, string, cipher.PubKey, uint64, uint64, string) error {
	return nil
}
func (s *memoryStore) UpdateLatency(context.Context, string, float64, float64, float64, string) error {
	return nil
}

func (s *memoryStore) UpdateThroughput(context.Context, string, cipher.PubKey, float64) error {
	return nil
}
func (s *memoryStore) GetTransportBandwidth(context.Context, uuid.UUID, string, int) ([]store.BandwidthAggregation, error) {
	return nil, nil
}
func (s *memoryStore) GetVisorBandwidth(context.Context, cipher.PubKey, string, int) ([]store.BandwidthAggregation, error) {
	return nil, nil
}
func (s *memoryStore) GetAllVisorSummaries(context.Context, bool, bool) ([]store.VisorSummary, error) {
	return nil, nil
}
func (s *memoryStore) RecordHeartbeat(context.Context, cipher.PubKey, string) error {
	return nil
}
func (s *memoryStore) GetDailyTimeline(context.Context, string, time.Time) map[string]string {
	return nil
}
func (s *memoryStore) RecordTransportHeartbeat(context.Context, uuid.UUID, string, time.Time) error {
	return nil
}
func (s *memoryStore) IngestTransportTimeline(context.Context, uuid.UUID, string, []byte) error {
	return nil
}
func (s *memoryStore) GetTransportUptimeSummaries(context.Context, []uuid.UUID, bool, bool) ([]store.TransportUptimeSummary, error) {
	return nil, nil
}
func (s *memoryStore) GetTransportUptimeByVisor(context.Context, cipher.PubKey, bool, bool) ([]store.TransportUptimeSummary, error) {
	return nil, nil
}
func (s *memoryStore) GetTransportDailyTimeline(context.Context, string, time.Time) map[string]string {
	return nil
}
func (s *memoryStore) BackupAndCleanOldBandwidth(context.Context, string) error { return nil }
func (s *memoryStore) GetNetworkMetrics(context.Context, store.MetricsQuery) (*store.NetworkMetricResponse, error) {
	return nil, nil
}
func (s *memoryStore) GetVisorAggregateMetrics(context.Context, []cipher.PubKey, store.MetricsQuery) (map[string]*store.VisorMetricResponse, error) {
	return nil, nil
}
func (s *memoryStore) GetAllTransportMetrics(context.Context, store.MetricsQuery) ([]store.TransportMetric, error) {
	return nil, nil
}
func (s *memoryStore) GetTransportMetricsByIDs(context.Context, []uuid.UUID, store.MetricsQuery) ([]store.TransportMetric, error) {
	return nil, nil
}
func (s *memoryStore) GetTransportMetricsByVisors(context.Context, []cipher.PubKey, store.MetricsQuery) ([]store.TransportMetric, error) {
	return nil, nil
}
func (s *memoryStore) Close() {}

// transportMetricEntry mirrors the JSON shape that TPD's
// /metrics/visor/{pks} endpoint emits per transport. Latency values
// from that endpoint are in microseconds; the cumulative-latency
// reporter converts to milliseconds for display.
type transportMetricEntry struct {
	ID      string `json:"id"`
	Live    bool   `json:"live"`
	Latency struct {
		Min float64 `json:"min"`
		Max float64 `json:"max"`
		Avg float64 `json:"avg"`
	} `json:"latency"`
}

// fetchTpLatencyMap pulls per-transport latency (in milliseconds)
// for every unique visor PK appearing in the candidate routes. Uses
// the standard CLI fetch chain (CXO subscriber → DMSG RPC → HTTP)
// via clirpc.FetchServiceURL, so the lookup costs are amortized over
// whichever transport is fastest for the caller's setup.
//
// Returns the map and a non-nil error when at least one visor's
// metrics couldn't be fetched. The map still contains partial data
// — callers fold any unmeasured transports into the +Inf bucket
// during sort.
func fetchTpLatencyMap(cmd *cobra.Command, routesHops [][]routing.Hop) (map[uuid.UUID]float64, error) {
	uniqPKs := map[cipher.PubKey]struct{}{}
	for _, hops := range routesHops {
		for _, h := range hops {
			uniqPKs[h.From] = struct{}{}
			uniqPKs[h.To] = struct{}{}
		}
	}
	if len(uniqPKs) == 0 {
		return map[uuid.UUID]float64{}, nil
	}

	tpdBase := tpdURL
	if tpdBase == "" {
		tpdBase = deployment.Prod.TransportDiscovery
	}
	out := make(map[uuid.UUID]float64, 64)
	var firstErr error
	pks := make([]string, 0, len(uniqPKs))
	for pk := range uniqPKs {
		pks = append(pks, pk.Hex())
	}
	// The endpoint takes a list, which keeps a large pool to a few requests.
	for batch := range slices.Chunk(pks, 25) {
		url := fmt.Sprintf("%s/metrics/visor/%s", strings.TrimRight(tpdBase, "/"), strings.Join(batch, ","))
		body, err := clirpc.FetchServiceURL(cmd.Flags(), url)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		var entries []transportMetricEntry
		if jerr := json.Unmarshal(body, &entries); jerr != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("parse metrics: %w", jerr)
			}
			continue
		}
		for _, e := range entries {
			if !e.Live || e.Latency.Avg <= 0 {
				continue
			}
			tpID, perr := uuid.Parse(e.ID)
			if perr != nil {
				continue
			}
			// TPD stores latency in microseconds; the displayed unit
			// is milliseconds. Divide once on ingest so the rest of
			// the pipeline (sort, sum, print) is in a single unit.
			out[tpID] = e.Latency.Avg / 1000.0
		}
	}
	return out, firstErr
}

// cumulativeLatencyMS sums the measured per-hop latency of a route. The
// bool is true only when every hop had a measurement; an unmeasured hop is
// left out of the sum (it used to make the sum +Inf, which encoding/json
// refuses, so --by-latency --json printed nothing). Callers sort fully
// measured routes ahead of partial ones.
func cumulativeLatencyMS(hops []routing.Hop, latByID map[uuid.UUID]float64) (float64, bool) {
	var sum float64
	allMeasured := true
	for _, h := range hops {
		if lat, ok := latByID[h.TpID]; ok {
			sum += lat
		} else {
			allMeasured = false
		}
	}
	return sum, allMeasured
}
