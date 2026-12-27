// Package cliroute cmd/skywire-cli/commands/route/route.go c4-vis-cli
package cliroute

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	"github.com/skycoin/skywire/cmd/skywire-cli/cliutil/livetui"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cliout/cliroute"
	"github.com/skycoin/skywire/pkg/rfclient"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

var (
	frAddr               string
	frMinHops, frMaxHops uint16
	skywireconfig        string
	rfURL                = deployment.Prod.RouteFinder
	removeAll            bool
)

func init() {
	findCmd.Flags().SortFlags = false
	findCmd.Flags().Uint16VarP(&frMinHops, "min", "n", 1, "minimum hops")
	findCmd.Flags().Uint16VarP(&frMaxHops, "max", "x", 1000, "maximum hops")
	findCmd.Flags().DurationVarP(&clirpc.RequestTimeout, "timeout", "t", 0, "request timeout, 0 for 30s")
	// --rf is the canonical name for the route-finder address (matches
	// `route trace --rf`). --addr is kept as a hidden backward-compatible
	// alias — both write frAddr, and the -a shorthand now belongs to --rf.
	findCmd.Flags().StringVarP(&frAddr, "rf", "a", rfURL, "route finder service address")
	findCmd.Flags().StringVar(&frAddr, "addr", rfURL, "route finder service address (deprecated alias for --rf)")
	findCmd.Flags().MarkHidden("addr") //nolint:errcheck,gosec
	// --min-hops / --max-hops are hidden long-form aliases for --min /
	// --max, giving the whole group one greppable hop-bound vocabulary
	// without breaking the short spellings.
	findCmd.Flags().Uint16Var(&frMinHops, "min-hops", 1, "minimum hops (alias for --min)")
	findCmd.Flags().Uint16Var(&frMaxHops, "max-hops", 1000, "maximum hops (alias for --max)")
	findCmd.Flags().MarkHidden("min-hops") //nolint:errcheck,gosec
	findCmd.Flags().MarkHidden("max-hops") //nolint:errcheck,gosec
}

// findCmd queries the Route Finder service for the hop path(s) between two
// visors. This is a REMOTE query against the route-finder graph — it does
// NOT read or install any local routing rules (bare `skywire cli route`
// does that). A "route" here is the ordered list of hops (transport IDs +
// visor PKs) the route-finder would stitch into a rule chain; each hop
// rides exactly one transport between two visors.
var findCmd = &cobra.Command{
	Use:   "find <public-key> | <public-key-visor-1> <public-key-visor-2>",
	Short: "Query the Route Finder for a hop path between two visors",
	Long: `Query the Route Finder service for the route (hop path) between two visors.

This is a live query against the route-finder graph; it neither reads nor
installs local routing rules. Compare the sibling commands:

  route find    query the route-finder for a path to a destination (REMOTE)
  route         list the routing rules currently installed here (LOCAL)
  route calc    compute a path locally from transport-discovery data (no RF)

A route is an ordered chain of hops; each hop traverses one transport
between two visors (a transport is a single peer-to-peer link, a route is
the whole chain). If only one public key is given, the local visor's key
is assumed as the source.`,
	// Args: cobra.MinimumNArgs(2),
	Run: func(cmd *cobra.Command, args []string) {
		var srcPK, dstPK cipher.PubKey
		var pk string
		//print the help menu if no arguments
		if len(args) == 0 {
			internal.Catch(cmd.Flags(), cmd.Help())
			cmdutil.Exit(0)
		}
		// disble finding route, because of minhop value that set 0
		if frMinHops == 0 {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("Routing disabled. (minhop=0)"))
		}
		//set the routefinder address. It's not used as the default value to fix the display of the help command
		if frAddr == "" {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("Route Finder URL not specified"))
		}
		// Prefer to route the RF query through a running visor's dmsg
		// client (the DmsgHTTP RPC): the CLI's own http.Client can't speak
		// the dmsg:// scheme the route finder is addressed by, and having
		// the visor make the request is the natural design — it already
		// holds a dmsg-capable client. Without one the CLI asks it directly.
		rpcClient, rpcErr := clirpc.Client(cmd.Flags())

		//assume the local public key as the first argument if only 1 argument is given ; resize args array to 2 and move the first argument to the second one
		if len(args) == 1 {
			if rpcErr == nil {
				if overview, err := rpcClient.Overview(); err == nil {
					pk = overview.PubKey.String()
				}
			}
			if pk == "" {
				//visor is not running, try to get pk from config
				_, err := os.Stat(skyenv.SkywirePath + "/" + skyenv.ConfigJSON)
				if err == nil {
					//default to using the package config
					skywireconfig = skyenv.SkywirePath + "/" + skyenv.ConfigJSON
				} else {
					//check for default config in current dir
					_, err := os.Stat(skyenv.ConfigName)
					if err == nil {
						//use skywire-config.json in current dir
						skywireconfig = skyenv.ConfigName
					}
				}
				conf, err := visorconfig.ReadFile(skywireconfig)
				if err != nil {
					internal.PrintFatalError(cmd.Flags(), fmt.Errorf("Failed to read config: %v", err))
				}
				pk = conf.PK.Hex()
			}
			args = append(args[:1], args[0:]...)
			copy(args, []string{pk})
		}
		internal.Catch(cmd.Flags(), srcPK.Set(args[0]))
		internal.Catch(cmd.Flags(), dstPK.Set(args[1]))
		forward := [2]cipher.PubKey{srcPK, dstPK}
		backward := [2]cipher.PubKey{dstPK, srcPK}
		edges := []routing.PathEdges{forward, backward}
		opts := &rfclient.RouteOptions{MinHops: frMinHops, MaxHops: frMaxHops}

		var routes map[routing.PathEdges][][]routing.Hop
		var err error
		if rpcErr == nil {
			routes, err = findRoutesViaVisor(rpcClient, frAddr, edges, opts)
		} else {
			routes, err = findRoutesWithoutVisor(cmd.Flags(), frAddr, edges, opts)
		}
		internal.Catch(cmd.Flags(), err)

		firstHop := func(paths [][]routing.Hop) []routing.Hop {
			if len(paths) == 0 {
				return nil
			}
			return paths[0]
		}
		fwd := firstHop(routes[forward])
		rev := firstHop(routes[backward])
		output := fmt.Sprintf("forward: %v\n reverse: %v", fwd, rev)
		outputJSON := struct {
			Forward []routing.Hop `json:"forward"`
			Reverse []routing.Hop `json:"reverse"`
		}{
			Forward: fwd,
			Reverse: rev,
		}
		internal.PrintOutput(cmd.Flags(), outputJSON, output)
	},
}

// findRoutesWithoutVisor asks the route finder itself, over direct dmsg
// clients when the address is dmsg://, which a plain http.Client cannot dial.
func findRoutesWithoutVisor(cmdFlags *pflag.FlagSet, rfAddr string, edges []routing.PathEdges, opts *rfclient.RouteOptions) (map[routing.PathEdges][][]routing.Hop, error) {
	limit := clirpc.RequestTimeout
	if limit <= 0 {
		limit = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	client := &http.Client{}
	if strings.HasPrefix(rfAddr, "dmsg://") {
		dmsgClient, stop, err := clirpc.DmsgDirectHTTPClient(ctx, cmdFlags, rfAddr)
		if err != nil {
			return nil, err
		}
		defer stop()
		client = dmsgClient
	}
	return rfclient.NewHTTP(rfAddr, limit, client, nil).FindRoutes(ctx, edges, opts)
}

// findRoutesViaVisor queries the route finder through a running visor's
// dmsg client (the DmsgHTTP RPC) instead of dialing dmsg from the CLI.
// rfAddr may be a dmsg:// or http(s):// route-finder address; the visor
// resolves and dials it. The response is decoded exactly as rfclient's
// direct HTTP path does (PathEdges keys unmarshal from their "pk:pk" text).
func findRoutesViaVisor(rpcClient visorapi.API, rfAddr string, edges []routing.PathEdges, opts *rfclient.RouteOptions) (map[routing.PathEdges][][]routing.Hop, error) {
	body, err := json.Marshal(&rfclient.FindRoutesRequest{Edges: edges, Opts: opts})
	if err != nil {
		return nil, err
	}
	resp, err := rpcClient.DmsgHTTP(visorapi.DmsgHTTPRequest{
		URL:    strings.TrimSuffix(rfAddr, "/") + "/routes",
		Method: http.MethodPost,
		Header: map[string]string{"Content-Type": "application/json"},
		Body:   body,
	})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, rfclient.ErrTransportNotFound
	}
	if resp.StatusCode != http.StatusOK {
		var apiErr rfclient.HTTPResponse
		if e := json.Unmarshal(resp.Body, &apiErr); e == nil && apiErr.Error != nil && apiErr.Error.Message != "" {
			return nil, fmt.Errorf("route finder error: %s (status %d)", apiErr.Error.Message, resp.StatusCode)
		}
		return nil, fmt.Errorf("route finder error: %s (status %d)", http.StatusText(resp.StatusCode), resp.StatusCode)
	}
	var paths map[routing.PathEdges][][]routing.Hop
	if err := json.Unmarshal(resp.Body, &paths); err != nil {
		return nil, err
	}
	return paths, nil
}

var (
	nrID        string
	ntpID       string
	rID         string
	lPK         string
	lPt         string
	rPK         string
	rPt         string
	rule        routing.Rule
	routeID     routing.RouteID
	nextRouteID routing.RouteID
	nextTpID    uuid.UUID
	localPK     cipher.PubKey
	localPort   routing.Port
	remotePK    cipher.PubKey
	remotePort  routing.Port
	keepAlive   time.Duration
	showNextRid bool
	routeLive   bool
	groupsLive  bool
)

// RootCmd is routeCmd
var RootCmd = routeCmd

func init() {
	routeCmd.PersistentFlags().StringVar(&clirpc.Addr, "rpc", clirpc.DefaultRPCAddr, "RPC server address (env: SKYWIRE_RPC)")
	routeCmd.AddCommand(
		lsRuleCmd,
		rmRuleCmd,
		addRuleCmd,
		findCmd,
		calcCmd,
		traceCmd,
		groupsCmd,
	)
	addRuleCmd.PersistentFlags().DurationVarP(&keepAlive, "keep-alive", "a", router.DefaultRouteKeepAlive, "timeout for rule expiration")
	addRuleCmd.AddCommand(
		appRuleCmd,
		intFwdRuleCmd,
		fwdRuleCmd,
	)
	appRuleCmd.Flags().SortFlags = false
	fwdRuleCmd.Flags().SortFlags = false
	intFwdRuleCmd.Flags().SortFlags = false

	appRuleCmd.Flags().StringVarP(&rID, "rid", "i", "", "route id")
	intFwdRuleCmd.Flags().StringVarP(&rID, "rid", "i", "", "route id")
	fwdRuleCmd.Flags().StringVarP(&rID, "rid", "i", "", "route id")
	intFwdRuleCmd.Flags().StringVarP(&nrID, "nrid", "j", "", "next route id")
	fwdRuleCmd.Flags().StringVarP(&nrID, "nrid", "j", "", "next route id")
	intFwdRuleCmd.Flags().StringVarP(&ntpID, "tpid", "k", "", "next transport id")
	fwdRuleCmd.Flags().StringVarP(&ntpID, "tpid", "k", "", "next transport id")
	appRuleCmd.Flags().StringVarP(&lPK, "lpk", "l", "", "local public key")
	fwdRuleCmd.Flags().StringVarP(&lPK, "lpk", "l", "", "local public key")
	appRuleCmd.Flags().StringVarP(&lPt, "lpt", "m", "", "local port")
	fwdRuleCmd.Flags().StringVarP(&lPt, "lpt", "m", "", "local port")
	appRuleCmd.Flags().StringVarP(&rPK, "rpk", "p", "", "remote pk")
	fwdRuleCmd.Flags().StringVarP(&rPK, "rpk", "p", "", "remote pk")
	appRuleCmd.Flags().StringVarP(&rPt, "rpt", "q", "", "remote port")
	fwdRuleCmd.Flags().StringVarP(&rPt, "rpt", "q", "", "remote port")
	routeCmd.Flags().BoolVarP(&showNextRid, "nrid", "n", false, "display the next available route id")
	routeCmd.Flags().StringVarP(&rID, "rid", "i", "", "show routing rule matching route ID")
	routeCmd.Flags().BoolVarP(&routeLive, "live", "L", false, "live-refresh mode (TUI, 1s tick) for the routing-rules listing")
	rmRuleCmd.Flags().BoolVarP(&removeAll, "all", "a", false, "remove all routing rules")
}

var routeCmd = &cobra.Command{
	Use:   "route",
	Short: "View and set this visor's local routing rules",
	Long: `View and set the routing rules installed on the LOCAL visor.

Run without a subcommand (or ` + "`route ls`" + `) to list the routing rules
currently installed here. A route is a chain of rules (forward /
intermediary-forward / consume) that together carry traffic along a path
of transports; each forward rule references the next transport and route
ID in the chain. A rule is local state on THIS visor — distinct from a
transport (a single link to one peer) and from the route-finder (which
computes paths but installs nothing).

  route            list installed routing rules (local, this visor)
  route ls         alias for the bare listing above
  route find       query the route-finder for a path (remote query)
  route calc       compute a path locally from transport-discovery data
  route groups     list active route groups (also: ` + "`skywire cli rg ls`" + `)
  route add / rm   install / remove individual rules`,
	Run: func(cmd *cobra.Command, _ []string) {
		// --live: watch view of the rules table. Each tick
		// re-runs RoutingRules() and re-renders. Single-rule lookup
		// (--rid) and --nrid stay one-shot; nothing to watch there.
		if routeLive {
			if rID != "" || showNextRid {
				internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--live cannot be combined with --rid/--nrid"))
			}
			refresh, err := clirpc.LiveRender(cmd.Flags(), renderRoutingRulesLive)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			err = livetui.Run(refresh, livetui.Options{
				Title:    "skywire cli route",
				Interval: time.Second,
			})
			if err != nil && !errors.Is(err, context.Canceled) {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			return
		}

		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}

		if rID != "" {
			rule, err := rpcClient.RoutingRule(routing.RouteID(parseUint(cmd.Flags(), "route id flag value -i --rid", rID, 32)))
			internal.Catch(cmd.Flags(), err)
			printRoutingRules(cmd.Flags(), rule)
			return
		}
		rules, err := rpcClient.RoutingRules()
		internal.Catch(cmd.Flags(), err)
		if showNextRid {
			cmdutil.Println(getNextAvailableRouteID(rules...))
		} else {
			printRoutingRules(cmd.Flags(), rules...)
		}
	},
}

// lsRuleCmd is an explicit alias for the bare `route` listing, so the
// local-rules query has the same `ls` verb operators reach for elsewhere
// (`rg ls`, `tp ls`, ...). It lists every installed routing rule; the
// bare command's --rid/--nrid/--live selectors stay on `route` itself.
var lsRuleCmd = &cobra.Command{
	Use:   "ls",
	Short: "List this visor's installed routing rules (alias for bare `route`)",
	Long: `List the routing rules currently installed on the local visor.

Same output as running ` + "`skywire cli route`" + ` with no subcommand — a
convenience alias so local-rule listing uses the same ls verb as
` + "`route groups`/`rg ls`" + `. To query the route-finder instead (a remote
path lookup, not local rules) use ` + "`route find`" + `.`,
	Run: func(cmd *cobra.Command, _ []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		rules, err := rpcClient.RoutingRules()
		internal.Catch(cmd.Flags(), err)
		printRoutingRules(cmd.Flags(), rules...)
	},
}

var rmRuleCmd = &cobra.Command{
	Use:   "rm [route-id]",
	Short: "Remove routing rule",
	Long:  "Remove routing rule.\nUse --all to remove all routing rules.",
	Run: func(cmd *cobra.Command, args []string) {
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}

		if removeAll {
			rules, err := rpcClient.RoutingRules()
			internal.Catch(cmd.Flags(), err)

			removed := struct {
				Removed int `json:"removed"`
				Total   int `json:"total"`
			}{Total: len(rules)}
			if len(rules) == 0 {
				internal.PrintOutput(cmd.Flags(), removed, "No routing rules to remove\n")
				return
			}

			cmdutil.Eprintf("Removing %d routing rules...\n", len(rules))
			for _, rule := range rules {
				routeID := rule.KeyRouteID()
				if err := rpcClient.RemoveRoutingRule(routeID); err != nil {
					cmdutil.Eprintf("Failed to remove rule %d: %v\n", routeID, err)
				} else {
					removed.Removed++
				}
			}
			internal.PrintOutput(cmd.Flags(), removed, fmt.Sprintf("Removed %d/%d routing rules\n", removed.Removed, removed.Total))
			if removed.Removed < removed.Total {
				cmdutil.Exit(1)
			}
			return
		}

		if len(args) == 0 {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("route-id required (or use --all)"))
		}

		id, err := strconv.ParseUint(args[0], 10, 32)
		internal.Catch(cmd.Flags(), err)
		internal.Catch(cmd.Flags(), rpcClient.RemoveRoutingRule(routing.RouteID(id)))
		internal.PrintOutput(cmd.Flags(), "OK", "OK\n")
	},
}

var addRuleCmd = &cobra.Command{
	Use:   "add ( app | fwd | intfwd )",
	Short: "Add routing rule",
}

var appRuleCmd = &cobra.Command{
	Use:     "app",
	Aliases: []string{"a"},
	Short:   "Add app/consume routing rule",
	PreRun: func(cmd *cobra.Command, _ []string) {
		if rID == "" {
			internal.PrintFatalError(cmd.Flags(), errors.New("missing route id flag value -i --rid"))
		}
		if lPK == "" {
			internal.PrintFatalError(cmd.Flags(), errors.New("missing local public key flag value -l --lpk"))
		}
		if lPt == "" {
			internal.PrintFatalError(cmd.Flags(), errors.New("missing local port flag value -m --lpt"))
		}
		if rPK == "" {
			internal.PrintFatalError(cmd.Flags(), errors.New("missing remote pk flag value -p --rpk"))
		}
		if rPt == "" {
			internal.PrintFatalError(cmd.Flags(), errors.New("missing remote port flag value -q --rpt"))
		}
	},
	Run: func(cmd *cobra.Command, _ []string) {
		routeID = routing.RouteID(parseUint(cmd.Flags(), "route id flag value -i --rid", rID, 32))
		localPK = internal.ParsePK(cmd.Flags(), "local public key flag value -l --lpk", lPK)
		localPort = routing.Port(parseUint(cmd.Flags(), "local port flag value -m --lpt", lPt, 16))
		remotePK = internal.ParsePK(cmd.Flags(), "remote pk flag value -p --rpk", rPK)
		remotePort = routing.Port(parseUint(cmd.Flags(), "remote port flag value -q --rpt", rPt, 16))
		rule = routing.ConsumeRule(keepAlive, routeID, localPK, remotePK, localPort, remotePort)

		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		internal.Catch(cmd.Flags(), rpcClient.SaveRoutingRule(rule))

		output := struct {
			RoutingRuleKey routing.RouteID `json:"routing_route_key"`
		}{
			RoutingRuleKey: routeID,
		}

		internal.PrintOutput(cmd.Flags(), output, fmt.Sprintf("Routing Rule Key: %v\n", routeID))
	},
}

var fwdRuleCmd = &cobra.Command{
	Use:     "fwd",
	Aliases: []string{"c"},
	Short:   "Add forward routing rule",
	PreRun: func(cmd *cobra.Command, _ []string) {
		if rID == "" {
			internal.PrintFatalError(cmd.Flags(), errors.New("missing route id flag value -i --rid"))
		}
		if nrID == "" {
			internal.PrintFatalError(cmd.Flags(), errors.New("missing next route id flag value -j --nrid"))
		}
		if ntpID == "" {
			internal.PrintFatalError(cmd.Flags(), errors.New("missing next transport id flag value -k --tpid"))
		}
		if lPK == "" {
			internal.PrintFatalError(cmd.Flags(), errors.New("missing local public key flag value -l --lpk"))
		}
		if lPt == "" {
			internal.PrintFatalError(cmd.Flags(), errors.New("missing local port flag value -m --lpt"))
		}
		if rPK == "" {
			internal.PrintFatalError(cmd.Flags(), errors.New("missing remote pk flag value -p --rpk"))
		}
		if rPt == "" {
			internal.PrintFatalError(cmd.Flags(), errors.New("missing remote port flag value -q --rpt"))
		}
	},
	Run: func(cmd *cobra.Command, _ []string) {
		routeID = routing.RouteID(parseUint(cmd.Flags(), "route id flag value -i --rid", rID, 32))
		nextRouteID = routing.RouteID(parseUint(cmd.Flags(), "next route id flag value -j --nrid", nrID, 32))
		nextTpID = internal.ParseUUID(cmd.Flags(), "next transport id flag value -k --tpid", ntpID)
		localPK = internal.ParsePK(cmd.Flags(), "local public key flag value -l --lpk", lPK)
		localPort = routing.Port(parseUint(cmd.Flags(), "local port flag value -m --lpt", lPt, 16))
		remotePK = internal.ParsePK(cmd.Flags(), "remote pk flag value -p --rpk", rPK)
		remotePort = routing.Port(parseUint(cmd.Flags(), "remote port flag value -q --rpt", rPt, 16))
		rule = routing.ForwardRule(keepAlive, routeID, nextRouteID, nextTpID, localPK, remotePK, localPort, remotePort)

		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		internal.Catch(cmd.Flags(), rpcClient.SaveRoutingRule(rule))

		output := struct {
			RoutingRuleKey routing.RouteID `json:"routing_route_key"`
		}{
			RoutingRuleKey: routeID,
		}

		internal.PrintOutput(cmd.Flags(), output, fmt.Sprintf("Routing Rule Key: %v\n", routeID))
	},
}

var intFwdRuleCmd = &cobra.Command{
	Use:     "intfwd",
	Aliases: []string{"b"},
	Short:   "Add intermediary forward routing rule",
	PreRun: func(cmd *cobra.Command, _ []string) {
		if rID == "" {
			internal.PrintFatalError(cmd.Flags(), errors.New("missing route id flag value -i --rid"))
		}
		if nrID == "" {
			internal.PrintFatalError(cmd.Flags(), errors.New("missing next route id flag value -j --nrid"))
		}
		if ntpID == "" {
			internal.PrintFatalError(cmd.Flags(), errors.New("missing next transport id flag value -k --tpid"))
		}
	},
	Run: func(cmd *cobra.Command, _ []string) {
		routeID = routing.RouteID(parseUint(cmd.Flags(), "route id flag value -i --rid", rID, 32))
		nextRouteID = routing.RouteID(parseUint(cmd.Flags(), "next route id flag value -j --nrid", nrID, 32))
		nextTpID = internal.ParseUUID(cmd.Flags(), "next transport id flag value -k --tpid", ntpID)

		rule = routing.IntermediaryForwardRule(keepAlive, routeID, nextRouteID, nextTpID)
		if rule != nil {
			routeID = rule.KeyRouteID()
		}

		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			cmdutil.Exit(1)
		}
		internal.Catch(cmd.Flags(), rpcClient.SaveRoutingRule(rule))

		output := struct {
			RoutingRuleKey routing.RouteID `json:"routing_route_key"`
		}{
			RoutingRuleKey: routeID,
		}

		internal.PrintOutput(cmd.Flags(), output, fmt.Sprintf("Routing Rule Key: %v\n", routeID))
	},
}

func getNextAvailableRouteID(rules ...routing.Rule) routing.RouteID {
	for _, rule := range rules {
		id := rule.KeyRouteID()
		if id > routeID {
			routeID = id
		}
	}
	return routeID + 1
}

func printRoutingRules(cmdFlags *pflag.FlagSet, rules ...routing.Rule) {

	type jsonRule = cliroute.Rule

	var jsonRules []jsonRule

	printConsumeRule := func(w io.Writer, id routing.RouteID, s *routing.RuleSummary) {
		_, err := fmt.Fprintf(w, "%d\t%s\t%d\t%d\t%s\t%s\t%s\t%s\n", id, s.Type,
			s.ConsumeFields.RouteDescriptor.SrcPort, s.ConsumeFields.RouteDescriptor.DstPort,
			s.ConsumeFields.RouteDescriptor.DstPK, "-", "-", s.KeepAlive)

		jRule := jsonRule{
			ID:          id,
			Type:        s.Type.String(),
			LocalPort:   fmt.Sprint(s.ConsumeFields.RouteDescriptor.SrcPort),
			RemotePort:  fmt.Sprint(s.ConsumeFields.RouteDescriptor.DstPort),
			RemotePK:    s.ConsumeFields.RouteDescriptor.DstPK.Hex(),
			NextRouteID: "-",
			NextTpID:    "-",
			ExpireAt:    s.KeepAlive,
		}
		jsonRules = append(jsonRules, jRule)
		internal.Catch(cmdFlags, err)
	}

	printFwdRule := func(w io.Writer, id routing.RouteID, s *routing.RuleSummary) {
		_, err := fmt.Fprintf(w, "%d\t%s\t%d\t%d\t%s\t%d\t%s\t%s\n", id, s.Type, s.ForwardFields.RouteDescriptor.SrcPort,
			s.ForwardFields.RouteDescriptor.DstPort, s.ForwardFields.RouteDescriptor.DstPK, s.ForwardFields.NextRID, s.ForwardFields.NextTID, s.KeepAlive)

		jRule := jsonRule{
			ID:          id,
			Type:        s.Type.String(),
			LocalPort:   fmt.Sprint(s.ForwardFields.RouteDescriptor.SrcPort),
			RemotePort:  fmt.Sprint(s.ForwardFields.RouteDescriptor.DstPort),
			RemotePK:    s.ForwardFields.RouteDescriptor.DstPK.Hex(),
			NextRouteID: fmt.Sprint(s.ForwardFields.NextRID),
			NextTpID:    s.ForwardFields.NextTID.String(),
			ExpireAt:    s.KeepAlive,
		}
		jsonRules = append(jsonRules, jRule)
		internal.Catch(cmdFlags, err)
	}

	printIntFwdRule := func(w io.Writer, id routing.RouteID, s *routing.RuleSummary) {
		_, err := fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%d\t%s\t%s\n", id, s.Type, "-",
			"-", "-", s.IntermediaryForwardFields.NextRID, s.IntermediaryForwardFields.NextTID, s.KeepAlive)

		jRule := jsonRule{
			ID:          id,
			Type:        s.Type.String(),
			LocalPort:   "-",
			RemotePort:  "-",
			RemotePK:    "-",
			NextRouteID: fmt.Sprint(s.IntermediaryForwardFields.NextRID),
			NextTpID:    s.IntermediaryForwardFields.NextTID.String(),
			ExpireAt:    s.KeepAlive,
		}
		jsonRules = append(jsonRules, jRule)
		internal.Catch(cmdFlags, err)
	}

	var b bytes.Buffer
	w := tabwriter.NewWriter(&b, 0, 0, 5, ' ', tabwriter.TabIndent)
	_, err := fmt.Fprintln(w, "id\ttype\tlocal-port\tremote-port\tremote-pk\tnext-route-id\tnext-transport-id\texpire-at")
	internal.Catch(cmdFlags, err)
	for _, rule := range rules {
		if rule.Summary().ConsumeFields != nil {
			printConsumeRule(w, rule.KeyRouteID(), rule.Summary())
			continue
		}
		if rule.Summary().Type == routing.RuleForward {
			printFwdRule(w, rule.KeyRouteID(), rule.Summary())
			continue
		}
		printIntFwdRule(w, rule.KeyRouteID(), rule.Summary())

	}
	internal.Catch(cmdFlags, w.Flush())
	internal.PrintOutput(cmdFlags, jsonRules, b.String())
}

func parseUint(cmdFlags *pflag.FlagSet, name, v string, bitSize int) uint64 {
	i, err := strconv.ParseUint(v, 10, bitSize)
	if err != nil {
		internal.PrintFatalError(cmdFlags, fmt.Errorf("failed to parse <%s>: %v", name, err))
	}
	return i
}

var (
	groupsFilter string
	groupsHops   bool
)

func init() {
	groupsCmd.Flags().StringVar(&groupsFilter, "filter", "all",
		"role filter: all | initiator | responder")
	groupsCmd.Flags().BoolVar(&groupsHops, "hops", false,
		"also print the full hop path for each route group")
	groupsCmd.Flags().BoolVarP(&groupsLive, "live", "L", false,
		"live-refresh mode (TUI, 1s tick); shows route groups created/torn down in place")
}

var groupsCmd = &cobra.Command{
	Use:   "groups",
	Short: "List active route groups",
	Long: `List active route groups with their descriptor, rule IDs, and
the role this visor played in setup (initiator = we dialed, responder =
we accepted). Use --hops to also print the full forward path.`,
	Run: func(cmd *cobra.Command, _ []string) {
		// --live: watch view of the route-groups table.
		// Honors --filter and --hops; re-fetches on every tick.
		if groupsLive {
			refresh, err := clirpc.LiveRender(cmd.Flags(), renderRouteGroupsLive)
			if err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			err = livetui.Run(refresh, livetui.Options{
				Title:    "skywire cli route groups",
				Interval: time.Second,
			})
			if err != nil && !errors.Is(err, context.Canceled) {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			return
		}

		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), err)
		}
		rgs, err := rpcClient.RouteGroups()
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to get route groups: %w", err))
		}

		switch strings.ToLower(groupsFilter) {
		case "", "all":
		case "initiator":
			filtered := rgs[:0]
			for _, rg := range rgs {
				if rg.Initiator {
					filtered = append(filtered, rg)
				}
			}
			rgs = filtered
		case "responder":
			filtered := rgs[:0]
			for _, rg := range rgs {
				if !rg.Initiator {
					filtered = append(filtered, rg)
				}
			}
			rgs = filtered
		default:
			internal.PrintFatalError(cmd.Flags(),
				fmt.Errorf("invalid --filter %q; expected all|initiator|responder", groupsFilter))
		}

		if len(rgs) == 0 {
			internal.PrintOutput(cmd.Flags(), rgs, "No active route groups\n")
			return
		}

		var b bytes.Buffer
		w := tabwriter.NewWriter(&b, 0, 0, 3, ' ', tabwriter.TabIndent)
		fmt.Fprintln(w, "index\trole\tlocal_pk\tremote_pk\tlocal_port\tremote_port\tfwd_id\tconsume_id\ttransport") //nolint:errcheck
		for i, rg := range rgs {
			tpID := rg.FwdNextTpID
			if tpID == "" {
				tpID = "-"
			}
			role := "responder"
			if rg.Initiator {
				role = "initiator"
			}
			// Local end is whichever side's the destination of the consume
			// rule's descriptor — i.e., DstPK in the descriptor as stored.
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%d\t%d\t%d\t%d\t%s\n", //nolint:errcheck
				i,
				role,
				rg.Desc.DstPK,
				rg.Desc.SrcPK,
				rg.Desc.DstPort,
				rg.Desc.SrcPort,
				rg.FwdRuleID,
				rg.ConsumeRuleID,
				tpID,
			)
			if groupsHops {
				if len(rg.Hops) == 0 {
					fmt.Fprintln(w, "    hops:\t(not recorded)") //nolint:errcheck
					continue
				}
				for j, h := range rg.Hops {
					tpType := h.TpType
					if tpType == "" {
						tpType = "?"
					}
					fmt.Fprintf(w, "    hop %d/%d:\t%s -> %s @ %s (%s)\n", //nolint:errcheck
						j+1, len(rg.Hops), h.From, h.To, h.TpID, tpType)
				}
			}
		}
		internal.Catch(cmd.Flags(), w.Flush())
		internal.PrintOutput(cmd.Flags(), rgs, b.String())
	},
}

// renderRoutingRulesLive builds a snapshot of the local routing-rules
// table for the --live view. Mirrors printRoutingRules'
// columns but writes to a string (no PrintOutput / no JSON branch);
// the watcher re-invokes this every tick so the operator sees rules
// being installed and expiring without re-running the command.
func renderRoutingRulesLive(rpcClient visorapi.API) (string, error) {
	rules, err := rpcClient.RoutingRules()
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	w := tabwriter.NewWriter(&b, 0, 0, 3, ' ', tabwriter.TabIndent)
	fmt.Fprintln(w, "id\ttype\tlocal-port\tremote-port\tremote-pk\tnext-route-id\tnext-transport-id\texpire-at") //nolint:errcheck
	for _, rule := range rules {
		s := rule.Summary()
		switch {
		case s.ConsumeFields != nil:
			fmt.Fprintf(w, "%d\t%s\t%d\t%d\t%s\t%s\t%s\t%s\n", //nolint:errcheck
				rule.KeyRouteID(), s.Type,
				s.ConsumeFields.RouteDescriptor.SrcPort,
				s.ConsumeFields.RouteDescriptor.DstPort,
				s.ConsumeFields.RouteDescriptor.DstPK,
				"-", "-", s.KeepAlive)
		case s.Type == routing.RuleForward:
			fmt.Fprintf(w, "%d\t%s\t%d\t%d\t%s\t%d\t%s\t%s\n", //nolint:errcheck
				rule.KeyRouteID(), s.Type,
				s.ForwardFields.RouteDescriptor.SrcPort,
				s.ForwardFields.RouteDescriptor.DstPort,
				s.ForwardFields.RouteDescriptor.DstPK,
				s.ForwardFields.NextRID,
				s.ForwardFields.NextTID,
				s.KeepAlive)
		default:
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%d\t%s\t%s\n", //nolint:errcheck
				rule.KeyRouteID(), s.Type, "-", "-", "-",
				s.IntermediaryForwardFields.NextRID,
				s.IntermediaryForwardFields.NextTID,
				s.KeepAlive)
		}
	}
	if err := w.Flush(); err != nil {
		return "", err
	}
	out := b.String()
	out += fmt.Sprintf("\n%d rule(s)\n", len(rules))
	return out, nil
}

// renderRouteGroupsLive mirrors groupsCmd's text branch but returns a
// string instead of printing. Used by --live to re-render the table
// each tick. Re-applies --filter and --hops just like the one-shot
// path so the watch view tracks the operator's chosen scope.
func renderRouteGroupsLive(rpcClient visorapi.API) (string, error) {
	rgs, err := rpcClient.RouteGroups()
	if err != nil {
		return "", fmt.Errorf("failed to get route groups: %w", err)
	}
	switch strings.ToLower(groupsFilter) {
	case "", "all":
	case "initiator":
		filtered := rgs[:0]
		for _, rg := range rgs {
			if rg.Initiator {
				filtered = append(filtered, rg)
			}
		}
		rgs = filtered
	case "responder":
		filtered := rgs[:0]
		for _, rg := range rgs {
			if !rg.Initiator {
				filtered = append(filtered, rg)
			}
		}
		rgs = filtered
	default:
		return "", fmt.Errorf("invalid --filter %q; expected all|initiator|responder", groupsFilter)
	}

	if len(rgs) == 0 {
		return "No active route groups\n", nil
	}

	var b bytes.Buffer
	w := tabwriter.NewWriter(&b, 0, 0, 3, ' ', tabwriter.TabIndent)
	fmt.Fprintln(w, "index\trole\tlocal_pk\tremote_pk\tlocal_port\tremote_port\tfwd_id\tconsume_id\ttransport") //nolint:errcheck
	for i, rg := range rgs {
		tpID := rg.FwdNextTpID
		if tpID == "" {
			tpID = "-"
		}
		role := "responder"
		if rg.Initiator {
			role = "initiator"
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%d\t%d\t%d\t%d\t%s\n", //nolint:errcheck
			i, role, rg.Desc.DstPK, rg.Desc.SrcPK,
			rg.Desc.DstPort, rg.Desc.SrcPort,
			rg.FwdRuleID, rg.ConsumeRuleID, tpID)
		if groupsHops {
			if len(rg.Hops) == 0 {
				fmt.Fprintln(w, "    hops:\t(not recorded)") //nolint:errcheck
				continue
			}
			for j, h := range rg.Hops {
				tpType := h.TpType
				if tpType == "" {
					tpType = "?"
				}
				fmt.Fprintf(w, "    hop %d/%d:\t%s -> %s @ %s (%s)\n", //nolint:errcheck
					j+1, len(rg.Hops), h.From, h.To, h.TpID, tpType)
			}
		}
	}
	if err := w.Flush(); err != nil {
		return "", err
	}
	out := b.String()
	out += fmt.Sprintf("\n%d group(s)\n", len(rgs))
	return out, nil
}
