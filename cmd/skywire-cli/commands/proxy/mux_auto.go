// Package skysocksc cmd/skywire-cli/commands/proxy/mux_auto.go c4-vis-cli
//
// mux auto is the adaptive control loop — the "adaptive" leg of the
// observable -> manual -> adaptive arc. It reads the live mux info signals
// (per-leg latency) and steers a running proxy's legs toward a preset's
// intent, reusing the same RouteGroupMuxInfo read and RemoveMuxRoute /
// AddMuxRoute actuators that mux info and mux set proved.
//
// This first increment is PRUNE-based: it converges the mux to the K
// lowest-latency legs per the preset (the primary route is always kept).
// Growing the set back to K — route-calc + mux add when legs are lost, for
// failover / demand-scaling — is the next increment (the latency signal +
// the AddMuxRoute path are already in place; only the route source needs
// wiring).
//
//	skywire cli proxy mux auto fastest --watch 5s    # keep the single best path
//	skywire cli proxy mux auto balanced --watch 5s   # keep a few low-latency legs
//	skywire cli proxy mux auto resilient --dry-run   # show the decision, don't act
package skysocksc

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cliout"
	"github.com/skycoin/skywire/pkg/cliout/cliproxy"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

var (
	muxAutoApp     string
	muxAutoSrcPort uint16
	muxAutoWatch   time.Duration
	muxAutoDry     bool
	muxAutoMinHops int
)

// autoPreset captures a routing intent. keep is the total leg count to
// converge to (the primary counts toward it); the loop keeps the primary
// plus the (keep-1) lowest-latency *measured* aux legs and prunes the rest.
// Unmeasured legs (no latency yet) are left alone — pruning an unprobed leg
// would be premature.
type autoPreset struct {
	keep int
	desc string
}

var autoPresets = map[string]autoPreset{
	"fastest":   {keep: 2, desc: "primary + the single lowest-latency leg (aggressive; one hot backup)"},
	"balanced":  {keep: 4, desc: "primary + the 3 lowest-latency legs"},
	"resilient": {keep: 8, desc: "keep up to 8 lowest-latency legs (max redundancy; prune only deep tail)"},
}

func init() {
	muxAutoCmd.Flags().StringVarP(&muxAutoApp, "name", "n", "skysocks-client", "app to adapt")
	muxAutoCmd.Flags().Uint16Var(&muxAutoSrcPort, "rg", 0, "rg selector: the route group's own port as 'mux info' prints it (desc.dst_port; its src_port also matches). Only needed when the app has multiple active rg's — e.g. 'proxy start --tunnels N'")
	muxAutoCmd.Flags().DurationVarP(&muxAutoWatch, "watch", "w", 0, "re-evaluate every interval (e.g. 5s); 0 = decide once and exit")
	muxAutoCmd.Flags().BoolVar(&muxAutoDry, "dry-run", false, "print the prune/grow decision without acting")
	muxAutoCmd.Flags().IntVar(&muxAutoMinHops, "min-hops", 2, "hop-count floor for legs added when growing toward the preset (>=2 keeps grown legs multihop)")
	addMuxSub(muxAutoCmd, "mux-auto")
}

var muxAutoCmd = &cobra.Command{
	Use:   "auto <fastest|balanced|resilient>",
	Short: "Adapt a proxy session's mux legs to a preset off live latency",
	Long: `Adaptive control loop: read the live per-leg latency (mux info) and
prune a running proxy's mux toward the preset's intent. The primary route
is always kept.

Presets converge the mux to the K lowest-latency legs:
  fastest    primary + 1 lowest-latency leg
  balanced   primary + 3 lowest-latency legs
  resilient  up to 8 lowest-latency legs (max redundancy)

Each tick PRUNES excess/slowest legs toward the preset, then GROWS the set
back up with fresh disjoint legs (visor-side route-calc + mux add, honoring
--min-hops) when live legs drop below the target — adaptive failover both
ways. Pair with 'mux info --watch' in another terminal to see the effect.

Example:
  skywire cli proxy mux auto fastest --watch 5s
  skywire cli proxy mux auto resilient --dry-run`,
	Args:                  cobra.ExactArgs(1),
	DisableFlagsInUseLine: true,
	Run: func(cmd *cobra.Command, args []string) {
		p, ok := autoPresets[strings.ToLower(args[0])]
		if !ok {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("unknown preset %q (want: fastest|balanced|resilient)", args[0]))
		}

		// GROW dials fresh disjoint routes server-side, which can exceed
		// the 30s default RPC deadline when a candidate route is slow to
		// set up. Without headroom the client gives up while the visor is
		// still establishing the leg — the leg lands but the tick
		// misreports "context deadline exceeded" / "grew 0". Give the
		// loop's client room to cover GrowMuxRoute's server-side budget;
		// the fast prune/info calls return immediately regardless. Only
		// override the untouched default so an explicit --timeout wins.
		if !cmd.Flags().Changed("timeout") {
			clirpc.Timeout = 120
		}

		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("unable to create RPC client: %w", err))
		}
		link := clirpc.NewReconnector(cmd.Flags(), rpcClient)
		defer link.Close() //nolint:errcheck

		// The JSON output is one document for each pass.
		progress := cmdutil.Stdout()
		if cliout.MachineMode(cmd) {
			progress = cmdutil.Stderr()
		}
		say := func(format string, args ...any) { fmt.Fprintf(progress, format, args...) } //nolint:errcheck,gosec

		tick := func() error {
			var infos []visorapi.MuxRouteGroupInfo
			err := link.Call(func(c visorapi.API) (err error) {
				infos, err = c.RouteGroupMuxInfo(muxAutoApp)
				return err
			})
			if err != nil {
				return fmt.Errorf("RouteGroupMuxInfo: %w", err)
			}
			raw, _ := json.Marshal(infos) //nolint:errcheck
			var rgs []muxRouteGroupInfo
			_ = json.Unmarshal(raw, &rgs) //nolint:errcheck
			if len(rgs) == 0 {
				return fmt.Errorf("no active route groups for app=%s (start the proxy first)", muxAutoApp)
			}
			rg, err := selectAutoRG(rgs, muxAutoApp, muxAutoSrcPort)
			if err != nil {
				return err
			}

			drops := computePrune(rg, p)
			pruned := 0
			for _, d := range drops {
				if muxAutoDry {
					say("  would prune leg %s (%.0fms)\n", shortTpID(d.tpID.String()), d.lat)
					continue
				}
				err := link.Call(func(c visorapi.API) error { return c.RemoveMuxRoute(muxAutoApp, d.tpID, muxAutoSrcPort) })
				if err != nil {
					cmdutil.Eprintf("  prune leg %s: %v\n", shortTpID(d.tpID.String()), err)
					continue
				}
				pruned++
				say("  - pruned leg %s (%.0fms)\n", shortTpID(d.tpID.String()), d.lat)
			}
			// GROW: after pruning, restore redundancy. When live legs are
			// below the preset target, add disjoint legs. Planning runs
			// visor-side (GrowMuxRoute) because mux info only exposes each
			// leg's first-hop PK, not the full chains needed for a correct
			// disjoint exclude-set.
			live := len(rg.Legs) - pruned
			grown := 0
			switch {
			case muxAutoDry && live < p.keep:
				say("  would grow %d leg(s) toward keep=%d\n", p.keep-live, p.keep)
			case !muxAutoDry && live < p.keep:
				added := 0
				gerr := link.Call(func(c visorapi.API) (err error) {
					added, err = c.GrowMuxRoute(muxAutoApp, p.keep, muxAutoMinHops, muxAutoSrcPort)
					return err
				})
				if gerr != nil {
					cmdutil.Eprintf("  grow: %v\n", gerr)
				} else if added > 0 {
					grown = added
					say("  + grew %d leg(s) toward keep=%d\n", added, p.keep)
				}
			}

			acted := pruned
			if muxAutoDry {
				acted = len(drops)
			}
			return cliout.Print(cmd, cliproxy.MuxAuto{
				App: muxAutoApp, Preset: args[0], Legs: len(rg.Legs),
				Keep: p.keep, Pruned: acted, Grown: grown, DryRun: muxAutoDry,
			})
		}

		if muxAutoWatch <= 0 {
			if err := tick(); err != nil {
				internal.PrintFatalError(cmd.Flags(), err)
			}
			return
		}
		t := time.NewTicker(muxAutoWatch)
		defer t.Stop()
		for {
			if err := tick(); err != nil {
				cmdutil.Eprintf("%v\n", err)
			}
			<-t.C
		}
	},
}

type prunedLeg struct {
	tpID uuid.UUID
	lat  float64
}

// computePrune returns the aux legs to drop: everything past the
// (keep-1) lowest-latency *measured* aux legs. The primary (lowest leg
// index) and any unmeasured leg (latency <= 0) are never dropped.
func computePrune(rg muxRouteGroupInfo, p autoPreset) []prunedLeg {
	primaryIdx := math.MaxInt
	for _, l := range rg.Legs {
		if l.Index < primaryIdx {
			primaryIdx = l.Index
		}
	}

	type aux struct {
		id  uuid.UUID
		lat float64
	}
	var measured []aux
	for _, l := range rg.Legs {
		if l.Index == primaryIdx || l.LatencyMS <= 0 {
			continue // protect the primary; leave unprobed legs alone
		}
		id, err := uuid.Parse(l.TransportID)
		if err != nil {
			continue
		}
		measured = append(measured, aux{id, l.LatencyMS})
	}
	slices.SortFunc(measured, func(a, b aux) int {
		return cmp.Compare(a.lat, b.lat)
	})

	keepAux := max(p.keep-1, 0)
	var drops []prunedLeg
	for i := keepAux; i < len(measured); i++ {
		drops = append(drops, prunedLeg{measured[i].id, measured[i].lat})
	}
	return drops
}

// selectAutoRG picks the target rg by its OWN port — desc.dst_port, the
// ephemeral per-group value `mux info` prints — falling back to desc.src_port,
// or requires exactly one rg when rgPort is 0.
//
// dst_port and not src_port because every rg a skysocks-client instance dials
// to one exit shares the same src_port (the app's port, 3); only dst_port is
// per-group, so under `proxy start --tunnels N` src_port can never name one
// tunnel.
func selectAutoRG(rgs []muxRouteGroupInfo, app string, rgPort uint16) (muxRouteGroupInfo, error) {
	if rgPort != 0 {
		for _, rg := range rgs {
			if uint16(rg.Desc.DstPort) == rgPort { //nolint:gosec
				return rg, nil
			}
		}
		for _, rg := range rgs {
			if uint16(rg.Desc.SrcPort) == rgPort { //nolint:gosec
				return rg, nil
			}
		}
		return muxRouteGroupInfo{}, fmt.Errorf("no active route group with port=%d (matched neither dst_port nor src_port; see 'mux info')", rgPort)
	}
	if len(rgs) > 1 {
		return muxRouteGroupInfo{}, fmt.Errorf("app=%s has %d active route groups; pass --rg <port> (the group's dst_port in 'mux info')", app, len(rgs))
	}
	if len(rgs) == 0 {
		return muxRouteGroupInfo{}, fmt.Errorf("no active route groups for app=%s (start the proxy first)", app)
	}
	return rgs[0], nil
}
