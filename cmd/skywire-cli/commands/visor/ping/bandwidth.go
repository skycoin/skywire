// Package ping cmd/skywire-cli/commands/visor/ping/bandwidth.go c4-vis-cli
package ping

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cliout"
	"github.com/skycoin/skywire/pkg/cliout/clivisor"
	"github.com/skycoin/skywire/pkg/visor/rpcgrpc"
)

var (
	bwDuration   time.Duration
	bwPcktSize   int
	bwUseDmsg    bool
	bwDmsgOnly   bool
	bwLocalRoute bool
)

func init() {
	bandwidthCmd.Flags().DurationVarP(&bwDuration, "duration", "d", 10*time.Second, "Duration of the bandwidth test")
	bandwidthCmd.Flags().IntVarP(&bwPcktSize, "size", "s", 32, "Packet size in KB (default 32KB)")
	bandwidthCmd.Flags().BoolVar(&bwUseDmsg, "dmsg", false, "Also test over dmsg before testing via skywire route")
	bandwidthCmd.Flags().BoolVar(&bwDmsgOnly, "dmsg-only", false, "Only test over dmsg (skip skywire route test)")
	bandwidthCmd.Flags().BoolVar(&bwLocalRoute, "local-route", false, "Calculate routes locally using cached TPD data")
	RootCmd.AddCommand(bandwidthCmd)
}

var bandwidthCmd = &cobra.Command{
	Use:   "bandwidth <pk>",
	Short: "Test bandwidth to a visor",
	Long: `Performs a sustained bandwidth test to measure actual throughput.

Unlike ping which measures latency with small packets, this test:
- Sends and receives data continuously for the specified duration
- Measures real upload and download speeds in KB/s
- Provides progress updates during the test

Use --dmsg to also test over dmsg connection.
Use --dmsg-only to only test over dmsg.`,
	Args: cobra.MinimumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		pk := internal.ParsePK(cmd.Flags(), "pk", args[0])
		progress := progressPrintf(cmd)
		failed := false

		// Use gRPC streaming for real-time output
		grpcClient, err := rpcgrpc.NewPingClient(clirpc.AddrOfRun())
		if err != nil {
			internal.PrintFatalError(cmd.Flags(), fmt.Errorf("failed to connect to gRPC server: %w", err))
		}
		defer grpcClient.Close() //nolint:errcheck

		// Create context that cancels on SIGINT/SIGTERM
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		go func() {
			<-sigCh
			progress("\nCanceled.\n")
			cancel()
		}()

		// Progress callback
		progressCallback := func(bytesSent, bytesReceived uint64, elapsed time.Duration, uploadSpeed, downloadSpeed float64, final bool, testErr error) {
			if testErr != nil {
				failed = true
				progress("Error: %v\n", testErr)
				return
			}
			if final {
				internal.Catch(cmd.Flags(), cliout.Print(cmd, clivisor.Bandwidth{
					Event: "final", Target: pk.String(), Seconds: elapsed.Seconds(),
					BytesSent: bytesSent, BytesReceived: bytesReceived,
					UploadKBps: uploadSpeed, DownloadKBps: downloadSpeed,
					UploadMbps: uploadSpeed * 8 / 1024, DownloadMbps: downloadSpeed * 8 / 1024,
				}))
			} else {
				// Streams as NDJSON under --json, one sample per line, the way
				// mux-bw and tree-stream already report a long run.
				internal.Catch(cmd.Flags(), cliout.Print(cmd, clivisor.BandwidthProgress{
					Event: "progress", Seconds: elapsed.Seconds(),
					UploadKBps: uploadSpeed, DownloadKBps: downloadSpeed,
				}))
				if !cliout.JSONMode(cmd) {
					os.Stdout.Sync() //nolint:errcheck,gosec
				}
			}
		}

		// Test over dmsg if requested
		if bwUseDmsg || bwDmsgOnly {
			progress("Starting DMSG bandwidth test to %s (duration: %v, packet size: %dKB)...\n", pk, bwDuration, bwPcktSize)
			err = grpcClient.StreamDmsgBandwidthTest(ctx, pk.String(), bwDuration, int32(bwPcktSize), progressCallback)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				failed = true
				progress("\nDMSG Bandwidth Test Error: %v\n", err)
			}
			progress("\n")
		}

		// Test over skywire route (unless dmsg-only)
		if !bwDmsgOnly {
			progress("Starting bandwidth test to %s (duration: %v, packet size: %dKB)...\n", pk, bwDuration, bwPcktSize)
			err = grpcClient.StreamBandwidthTest(ctx, pk.String(), bwDuration, int32(bwPcktSize), bwLocalRoute, progressCallback)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				failed = true
				progress("\nBandwidth Test Error: %v\n", err)
			}
		}
		if failed && ctx.Err() == nil {
			cmdutil.Exit(1)
		}
	},
}
