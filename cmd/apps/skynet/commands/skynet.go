// Package commands cmd/apps/skynet/commands/skynet.go c4-app-skynet
package commands

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/visor/visorapi"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/skycoin/skywire/pkg/app"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
)

// options holds the flags of one run. The visor can run several instances in one
// process, so each run needs its own.
type options struct {
	// localPorts is a comma-separated list of local ports to expose
	localPorts string
	// whitelist is a comma-separated list of public keys allowed to connect
	whitelist string
	// noDmsg serves the ports over skynet only. By default they are also
	// served over dmsg, so a client's --transport auto or dmsg reaches them.
	noDmsg bool
	// rpcAddr is the visor RPC address
	rpcAddr string
}

var opts options

func (o *options) bind(fs *pflag.FlagSet) {
	fs.StringVar(&o.localPorts, "ports", "", "comma-separated list of local ports to expose (e.g., '8080,9000')")
	fs.StringVar(&o.whitelist, "whitelist", "", whitelistHelp)
	fs.BoolVar(&o.noDmsg, "no-dmsg", false, noDmsgHelp)
	fs.StringVar(&o.rpcAddr, "rpc", "localhost:3435", "visor RPC address")
}

func init() {
	opts.bind(RootCmd.Flags())
	launcher.RegisterApp("skynet", RunSkynet)
	launcher.RegisterAppFlags("skynet", RootCmd.Flags())
}

// RootCmd is the root command for skynet
var RootCmd = &cobra.Command{
	Use:                   "skynet",
	Short:                 "skywire port forwarding server application",
	Long:                  "Skynet exposes local TCP ports over skywire network via the built-in sky_forwarding service",
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	Version:               buildinfo.Version(),
	Run: func(_ *cobra.Command, args []string) {
		ctx := context.Background()
		if err := RunSkynet(ctx, args); err != nil {
			cmdutil.Fatal(err)
		}
	},
}

// RunSkynet runs the skynet server app logic.
func RunSkynet(ctx context.Context, args []string) error {
	// Parse flags when called via internal launcher
	o := opts
	if len(args) > 0 {
		o = options{}
		fs := pflag.NewFlagSet("skynet", pflag.ContinueOnError)
		o.bind(fs)
		if err := fs.Parse(args); err != nil {
			return fmt.Errorf("failed to parse flags: %w", err)
		}
	}

	appCl := app.NewClient(nil)
	defer appCl.Close()

	appCl.Log().Infof("Build info: %s", buildinfo.Version())

	// Parse local ports
	ports, err := parsePorts(o.localPorts)
	if err != nil {
		appCl.SetErrorOrLog(err)
		return err
	}

	if len(ports) == 0 {
		err := fmt.Errorf("no ports specified, use --ports flag")
		appCl.SetErrorOrLog(err)
		return err
	}

	allowed, err := parseWhitelist(o.whitelist)
	if err != nil {
		appCl.SetErrorOrLog(err)
		return err
	}

	appCl.Log().Infof("Exposing ports: %v via built-in sky_forwarding (dmsg %t, %d whitelisted keys)", ports, !o.noDmsg, len(allowed))

	appCl.SetStatusOrLog(appserver.AppDetailedStatusStarting)

	// Create RPC client to visor
	rpcClient, rpcConn, err := createRPCClient(o.rpcAddr)
	if err != nil {
		appCl.SetErrorOrLog(fmt.Errorf("failed to connect to visor RPC: %w", err))
		return fmt.Errorf("failed to connect to visor RPC: %w", err)
	}

	defer rpcConn.Close() //nolint:errcheck

	// Register all ports with the visor
	registeredPorts := []int{}
	for _, port := range ports {
		// The visor checks the whitelist on the skynet handshake and on the
		// dmsg listener alike.
		fp := visorapi.ForwardedPort{Port: port, Skynet: true, DMSG: !o.noDmsg, ShowOnLanding: true, Whitelist: allowed}
		if err := rpcClient.RegisterForwardedPort(fp); err != nil {
			appCl.Log().Errorf("Failed to register port %d: %v", port, err)
			// Deregister any ports we already registered
			for _, p := range registeredPorts {
				_ = rpcClient.DeregisterTCPPort(p) //nolint:errcheck
			}
			appCl.SetErrorOrLog(fmt.Errorf("failed to register port %d: %w", port, err))
			return fmt.Errorf("failed to register port %d: %w", port, err)
		}
		appCl.Log().Infof("Registered port %d with visor", port)
		registeredPorts = append(registeredPorts, port)
	}

	appCl.Log().Infof("All %d ports registered, server ready", len(ports))
	appCl.SetStatusOrLog(appserver.AppDetailedStatusRunning)

	// Handle shutdown
	termCh := make(chan os.Signal, 1)
	signal.Notify(termCh, os.Interrupt)
	defer signal.Stop(termCh)

	// Check if context is already done
	select {
	case <-ctx.Done():
		appCl.Log().Warnf("Context already canceled before wait: %v", ctx.Err())
		appCl.SetStatusOrLog(appserver.AppDetailedStatusStopped)
		return nil
	default:
		appCl.Log().Info("Context is valid, waiting for shutdown signal...")
	}

	// Wait for shutdown or context cancellation
	select {
	case <-termCh:
		appCl.Log().Info("Received interrupt, shutting down...")
	case <-ctx.Done():
		appCl.Log().Infof("Context canceled, shutting down: %v", ctx.Err())
	}

	// Deregister all ports
	for _, port := range registeredPorts {
		if err := rpcClient.DeregisterTCPPort(port); err != nil {
			appCl.Log().Errorf("Failed to deregister port %d: %v", port, err)
		} else {
			appCl.Log().Infof("Deregistered port %d", port)
		}
	}

	appCl.SetStatusOrLog(appserver.AppDetailedStatusStopped)
	return nil
}

const whitelistHelp = "comma-separated public keys allowed to connect, over skynet and dmsg alike (empty allows every key)"

const noDmsgHelp = "serve the ports over skynet only; by default they are also served over dmsg, with the same whitelist, so a client with --transport auto or dmsg reaches them"

// parsePorts reads the comma-separated ports of --ports.
func parsePorts(s string) ([]int, error) {
	var ports []int
	for p := range strings.SplitSeq(s, ",") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		port, err := strconv.Atoi(p)
		if err != nil {
			return nil, fmt.Errorf("invalid port: %s", p)
		}
		if port <= 0 || port > 65535 {
			return nil, fmt.Errorf("port out of range: %d", port)
		}
		ports = append(ports, port)
	}
	return ports, nil
}

// parseWhitelist reads the comma-separated keys of --whitelist.
func parseWhitelist(s string) ([]cipher.PubKey, error) {
	var out []cipher.PubKey
	for k := range strings.SplitSeq(s, ",") {
		if k = strings.TrimSpace(k); k == "" {
			continue
		}
		var pk cipher.PubKey
		if err := pk.Set(k); err != nil {
			return nil, fmt.Errorf("--whitelist key %q: %w", k, err)
		}
		out = append(out, pk)
	}
	return out, nil
}

func createRPCClient(addr string) (visorapi.API, net.Conn, error) {
	const rpcDialTimeout = time.Second * 5
	conn, err := net.DialTimeout("tcp", addr, rpcDialTimeout)
	if err != nil {
		return nil, nil, err
	}
	logger := logging.MustGetLogger("visor-rpc")
	return visorapi.NewRPCClient(logger, conn, visorapi.RPCPrefix, 0), conn, nil
}

// Execute executes root CLI command.
func Execute() {
	cmdutil.RunRoot(RootCmd)
}
