// Package clitp cmd/skywire-cli/commands/tp/tp-add-edge.go c4-vis-cli
package clitp

import (
	"fmt"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cliout"
	"github.com/skycoin/skywire/pkg/cliout/clitp"
	"github.com/skycoin/skywire/pkg/transport"
)

var (
	edgeBatchSize int
	edgeVerbose   bool
	edgeTimeout   time.Duration
	edgeTpdURL    string
)

func init() {
	addTpCmd.AddCommand(addEdgeCmd)
	addEdgeCmd.Flags().StringVarP(&edgeTpdURL, "tpdurl", "d", "", "transport discovery url (default: ask the visor)")
	addEdgeCmd.Flags().IntVarP(&edgeBatchSize, "batch", "b", 5, "number of transports to add in parallel")
	addEdgeCmd.Flags().BoolVarP(&edgeVerbose, "verbose", "v", false, "verbose output")
	addEdgeCmd.Flags().DurationVarP(&edgeTimeout, "timeout", "o", 30*time.Second, "timeout for each transport addition")
	addEdgeCmd.Flags().StringVar(&clirpc.Addr, "rpc", clirpc.DefaultRPCAddr, "RPC server address (env: SKYWIRE_RPC)")
}

var addEdgeCmd = &cobra.Command{
	Use:   "edge <public-key>",
	Short: "Add transports to all edges of a public key",
	Long: `Query transport discovery for all transports connected to the specified
public key, then attempt to add transports to each of those edge keys.

This is useful for connecting to all visors that a specific visor is
connected to (e.g., connecting to all edges of a well-connected hub).`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		if edgeBatchSize < 1 {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("--batch must be at least 1, not %d", edgeBatchSize))
		}
		// Parse the target public key
		var targetPK cipher.PubKey
		if err := targetPK.Set(args[0]); err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("invalid public key: %w", err))
		}

		// Get RPC client
		rpcClient, err := clirpc.Client(cmd.Flags())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("unable to create RPC client: %w", err))
		}

		// Get our own public key to exclude from edges
		overview, err := rpcClient.Overview()
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to get visor overview: %w", err))
		}
		ourPK := overview.PubKey

		// Query transport discovery for transports of the target PK
		var entries []*transport.Entry
		if edgeTpdURL != "" {
			entries, err = getTransportsByEdge(cmd.Flags(), edgeTpdURL, targetPK)
		} else {
			entries, err = rpcClient.DiscoverTransportsByPK(targetPK)
		}
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to query transport discovery: %w", err))
		}

		if len(entries) == 0 {
			internal.Catch(cmd.Flags(), cliout.Print(cmd, clitp.EdgeConnect{
				Target: targetPK.String(),
				Note:   fmt.Sprintf("No transports found for %s", targetPK.String()),
			}))
			return
		}

		// Extract unique edge PKs (excluding target PK and our own PK)
		edgePKs := make(map[cipher.PubKey]bool)
		for _, entry := range entries {
			for _, edge := range entry.Edges {
				if edge != targetPK && edge != ourPK {
					edgePKs[edge] = true
				}
			}
		}

		if len(edgePKs) == 0 {
			internal.Catch(cmd.Flags(), cliout.Print(cmd, clitp.EdgeConnect{
				Target: targetPK.String(),
				Note:   fmt.Sprintf("No edge keys found for %s (excluding self)", targetPK.String()),
			}))
			return
		}

		// Convert to slice
		var pksToConnect []cipher.PubKey
		for pk := range edgePKs {
			pksToConnect = append(pksToConnect, pk)
		}

		if edgeVerbose {
			cmdutil.Printf("Found %d edges for %s, attempting to connect...\n", len(pksToConnect), targetPK.String())
		}

		// Process in parallel batches
		var wg sync.WaitGroup
		semaphore := make(chan struct{}, edgeBatchSize)

		type result struct {
			pk      cipher.PubKey
			success bool
			tpType  string
			err     error
		}
		results := make([]result, len(pksToConnect))

		for i, pk := range pksToConnect {
			wg.Add(1)
			go func(idx int, edgePK cipher.PubKey) {
				defer wg.Done()
				semaphore <- struct{}{}
				defer func() { <-semaphore }()

				res := result{pk: edgePK}

				// Try STCPR first, then SUDPH, then DMSG
				tpTypes := []string{"stcpr", "sudph", "dmsg"}
				for _, tpType := range tpTypes {
					_, err := rpcClient.AddTransport(edgePK, tpType, edgeTimeout, "", false, false)
					if err == nil {
						res.success = true
						res.tpType = tpType
						break
					}
					res.err = err
				}

				results[idx] = res

				if edgeVerbose && !cliout.JSONMode(cmd) {
					if res.success {
						cmdutil.Printf("✓ %s (%s)\n", edgePK.String(), res.tpType)
					} else {
						cmdutil.Printf("✗ %s: %v\n", edgePK.String(), res.err)
					}
				}
			}(i, pk)
		}

		wg.Wait()

		// Print summary
		successCount := 0
		for _, r := range results {
			if r.success {
				successCount++
			}
		}
		edges := make([]clitp.EdgeDial, 0, len(results))
		for i, r := range results {
			d := clitp.EdgeDial{PK: pksToConnect[i].String(), OK: r.success, Type: fmt.Sprint(r.tpType)}
			if r.err != nil {
				d.Err = r.err.Error()
			}
			edges = append(edges, d)
		}
		internal.Catch(cmd.Flags(), cliout.Print(cmd, clitp.EdgeConnect{
			Target: targetPK.String(), Attempted: len(pksToConnect),
			Connected: successCount, Edges: edges,
		}))
		if successCount == 0 {
			cmdutil.Exit(1)
		}
	},
}
