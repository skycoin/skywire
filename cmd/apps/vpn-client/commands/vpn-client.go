// Package commands cmd/apps/vpn-client/commands/vpn-client.go c4-app-vpn
package commands

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/logging"

	"github.com/0magnet/calvin"
	ipc "github.com/0magnet/golang-ipc"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/skycoin/skywire/pkg/app"
	"github.com/skycoin/skywire/pkg/app/appevent"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/vpn"
)

var (
	serverPKStr  string
	localPKStr   string
	localSKStr   string
	killswitch   bool
	dnsAddr      string
	appPort      uint16
	muxRoutes    int
	minHops      int
	dmsgFallback bool
	meshGateway  bool
	meshGWCIDR   string
	meshTLS      bool
	meshCACert   string
	meshCAKey    string
	meshAliases  []string
	hostTUN      bool
)

// defaultMeshCADir is where the client mesh gateway persists its self-generated
// CA so the host only needs to trust it once (survives restarts).
var defaultMeshCADir = filepath.Join(skyenv.PackageConfig().LocalPath, "mesh-gateway-ca")

func init() {
	launcher.RegisterApp("vpn-client", RunVPNClient)
	launcher.RegisterAppFlags("vpn-client", RootCmd.Flags())
	RootCmd.Flags().StringVar(&serverPKStr, "srv", "", "PubKey of the server to connect to")
	RootCmd.Flags().StringVar(&localPKStr, "pk", "", "local pubkey")
	RootCmd.Flags().StringVar(&localSKStr, "sk", "", "local seckey")
	RootCmd.Flags().BoolVar(&killswitch, "killswitch", false, "If set, the Internet won't be restored during reconnection attempts")
	RootCmd.Flags().StringVar(&dnsAddr, "dns", "", "address of DNS want set to tun")
	RootCmd.Flags().Uint16Var(&appPort, "port", 0, "routing port for communication between app and visor")
	RootCmd.Flags().IntVar(&muxRoutes, "mux", 0, "dial the server over this many parallel (multiplexed) routes")
	RootCmd.Flags().IntVar(&minHops, "min-hops", 0, "minimum hops per route (1 allows a direct route, 2 puts one visor in between, 0 uses the visor's setting)")
	RootCmd.Flags().BoolVar(&dmsgFallback, "dmsg-fallback", false, "if the skynet (route) dial to the server fails, fall back to a direct dmsg stream (opt-in: dmsg relays via a dmsg server — higher latency + the server sees both endpoint PKs)")
	RootCmd.Flags().BoolVar(&meshGateway, "mesh-gateway", false, "mesh gateway: resolve *.dmsg / *.skynet on this host and proxy them over the mesh (opt-in; Linux, and SkyDNS on Android)")
	RootCmd.Flags().StringVar(&meshGWCIDR, "mesh-gateway-cidr", "", "mesh-gateway synthetic-IP pool (empty = 100.64.0.0/16)")
	RootCmd.Flags().BoolVar(&meshTLS, "mesh-gateway-tls", false, "mesh gateway: TLS-MITM HTTPS to *.dmsg/*.skynet with a self-generated CA (host must trust it)")
	RootCmd.Flags().StringVar(&meshCACert, "mesh-gateway-ca", "", "mesh-gateway CA cert path (empty = <local>/mesh-gateway-ca/ca.pem; generated if absent)")
	RootCmd.Flags().StringVar(&meshCAKey, "mesh-gateway-ca-key", "", "mesh-gateway CA key path (empty = <local>/mesh-gateway-ca/ca.key)")
	RootCmd.Flags().StringArrayVar(&meshAliases, "mesh-alias", nil, "mesh-gateway friendly name → PK, as name=<pk> (repeatable); reach http://<name>.dmsg")
	RootCmd.Flags().BoolVar(&hostTUN, "host", false, "browser visor: put the tunnel on the computer through the host bridge, which needs the rights a native vpn-client has")
}

// RootCmd is the root command for skywire-cli
var RootCmd = &cobra.Command{
	Use:                   "vpn-client",
	Short:                 "skywire vpn client application",
	Long:                  calvin.AsciiFont("vpn-client"),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	Version:               buildinfo.Version(),
	Run: func(_ *cobra.Command, args []string) {
		ctx := context.Background()
		if err := RunVPNClient(ctx, args); err != nil {
			cmdutil.Fatal(err)
		}
	},
}

// envInt reads a non-negative integer from the named environment variable,
// returning 0 when it is unset or not a valid number.
func envInt(name string) int {
	v := os.Getenv(name)
	if v == "" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// RunVPNClient runs the VPN client app logic.
func RunVPNClient(ctx context.Context, args []string) error {
	// Parse flags when called via internal launcher
	if len(args) > 0 {
		fs := pflag.NewFlagSet("vpn-client", pflag.ContinueOnError)
		fs.StringVar(&serverPKStr, "srv", "", "PubKey of server")
		fs.StringVar(&localPKStr, "pk", "", "local pubkey")
		fs.StringVar(&localSKStr, "sk", "", "local seckey")
		fs.BoolVar(&killswitch, "killswitch", false, "killswitch")
		fs.StringVar(&dnsAddr, "dns", "", "DNS address")
		fs.Uint16Var(&appPort, "port", 0, "routing port")
		fs.IntVar(&muxRoutes, "mux", 0, "multiplexed route count")
		fs.IntVar(&minHops, "min-hops", 0, "minimum hops")
		fs.BoolVar(&dmsgFallback, "dmsg-fallback", false, "fall back to a direct dmsg stream if the skynet dial fails")
		fs.BoolVar(&meshGateway, "mesh-gateway", false, "mesh gateway")
		fs.StringVar(&meshGWCIDR, "mesh-gateway-cidr", "", "mesh-gateway synthetic-IP pool")
		fs.BoolVar(&meshTLS, "mesh-gateway-tls", false, "mesh-gateway TLS-MITM")
		fs.StringVar(&meshCACert, "mesh-gateway-ca", "", "mesh-gateway CA cert path")
		fs.StringVar(&meshCAKey, "mesh-gateway-ca-key", "", "mesh-gateway CA key path")
		fs.StringArrayVar(&meshAliases, "mesh-alias", nil, "mesh-gateway alias name=<pk>")
		fs.BoolVar(&hostTUN, "host", false, "tunnel on the bridge's host")
		if err := fs.Parse(args); err != nil {
			return fmt.Errorf("failed to parse flags: %w", err)
		}
	}

	// The hypervisor UI sets the route options through the app environment
	// (it manages --srv via the app args and must not clobber them). Env
	// values fill in when the corresponding flag was not provided.
	if muxRoutes == 0 {
		muxRoutes = envInt("VPNMUXROUTES")
	}
	if minHops == 0 {
		minHops = envInt("VPNMINHOPS")
	}

	var directIPsCh, nonDirectIPsCh = make(chan netip.Addr, 100), make(chan netip.Addr, 100)
	// The IP channels stay open: an event callback may still be sending when this
	// returns, and done is what releases it.
	done := make(chan struct{})
	defer close(done)

	eventSub := appevent.NewSubscriber()
	// Subscribed before app.NewClient, whose handshake tells the visor which
	// events to send: the visor names a network move once it handled one, and
	// the direct routes then follow the new default gateway.
	networkMovedCh := make(chan string, 1)
	eventSub.OnNetworkMoved(func(data appevent.NetworkMovedData) {
		select {
		case networkMovedCh <- data.Reason:
		default: // a re-pin is already queued
		}
	})

	// Create app client early to get logger
	appCl := app.NewClient(eventSub)
	defer appCl.Close()
	logger := appCl.Log()

	parseIP := func(addr string) netip.Addr {
		ip, ok, err := vpn.ParseIP(addr)
		if err != nil {
			logger.WithError(err).WithField("addr", addr).Warn("Failed to parse IP")
			return netip.Addr{}
		}
		if !ok {
			logger.WithField("addr", addr).Warn("Failed to parse IP")
			return netip.Addr{}
		}

		return ip
	}

	eventSub.OnTCPDial(func(data appevent.TCPDialData) {
		if ip := parseIP(data.RemoteAddr); ip.IsValid() {
			select {
			case directIPsCh <- ip:
			case <-done:
			}
		}
	})

	eventSub.OnTCPClose(func(data appevent.TCPCloseData) {
		if ip := parseIP(data.RemoteAddr); ip.IsValid() {
			select {
			case nonDirectIPsCh <- ip:
			case <-done:
			}
		}
	})

	port := appCl.Config().RoutingPort
	if appPort != 0 {
		port = routing.Port(appPort)
	}
	setAppPort(appCl, logger, port)

	bi := buildinfo.Get()
	logger.Infof("Version %q built on %q against commit %q", bi.Version, bi.Date, bi.Commit)

	if serverPKStr == "" {
		err := errors.New("VPN server pub key is missing")
		logger.Error(err)
		setAppErr(appCl, logger, err)
		return err
	}

	serverPK := cipher.PubKey{}
	if err := serverPK.UnmarshalText([]byte(serverPKStr)); err != nil {
		logger.WithError(err).Error("Invalid VPN server pub key")
		setAppErr(appCl, logger, err)
		return err
	}

	localPK := cipher.PubKey{}
	if localPKStr != "" {
		if err := localPK.UnmarshalText([]byte(localPKStr)); err != nil {
			logger.WithError(err).Error("Invalid local PK")
			setAppErr(appCl, logger, err)
			return err
		}
	}

	localSK := cipher.SecKey{}
	if localSKStr != "" {
		if err := localSK.UnmarshalText([]byte(localSKStr)); err != nil {
			logger.WithError(err).Error("Invalid local SK")
			setAppErr(appCl, logger, err)
			return err
		}
	}

	var dnsAddress string
	if dnsAddr != "" {
		dnsIP := parseIP(dnsAddr)
		if !dnsIP.IsValid() {
			logger.Warn("Invalid DNS Address value. VPN will use current machine DNS.")
			dnsAddress = ""
		} else {
			dnsAddress = dnsIP.String()
		}
	}

	logger.Infof("Connecting to VPN server %s", serverPK.String())

	if muxRoutes > 1 || minHops >= 2 {
		logger.Infof("Route options: mux=%d min-hops=%d", muxRoutes, minHops)
	}

	vpnClientCfg := vpn.ClientConfig{
		Killswitch:   killswitch,
		ServerPK:     serverPK,
		DNSAddr:      dnsAddress,
		MuxRoutes:    muxRoutes,
		MinHops:      minHops,
		DmsgFallback: dmsgFallback,
		Log:          logger,
	}
	// A native client's tunnel is on its computer already.
	vpnClientCfg.Host = hostTUN && runtime.GOOS == "js"

	if meshGateway {
		vpnClientCfg.MeshGateway = true
		vpnClientCfg.MeshGatewayCIDR = meshGWCIDR
		vpnClientCfg.MeshDial = vpn.MeshDialer(appCl)
		aliases := map[string]cipher.PubKey{}
		if len(meshAliases) > 0 {
			parsed, aerr := vpn.ParseMeshAliases(meshAliases)
			if aerr != nil {
				logger.WithError(aerr).Error("invalid --mesh-alias")
				setAppErr(appCl, logger, aerr)
				return aerr
			}
			aliases = parsed
		}
		// home.skynet is this visor's directory of the mesh (dmsgweb.HomeAlias).
		if _, ok := aliases["home"]; !ok {
			aliases["home"] = appCl.Config().VisorPK
		}
		vpnClientCfg.MeshAliases = aliases
		if meshTLS {
			minter, merr := vpn.LoadOrCreateMeshCA(meshCACert, meshCAKey, defaultMeshCADir)
			if merr != nil {
				logger.WithError(merr).Error("mesh gateway CA")
				setAppErr(appCl, logger, merr)
				return merr
			}
			vpnClientCfg.MeshTLSMinter = minter
		}
	}

	vpnClient, err := vpn.NewClient(vpnClientCfg, appCl)
	if err != nil {
		logger.WithError(err).Error("Error creating VPN client")
		setAppErr(appCl, logger, err)
		return err
	}

	var directRoutesDone bool
	for !directRoutesDone {
		select {
		case ip := <-directIPsCh:
			if err := vpnClient.AddDirectRoute(ip); err != nil {
				logger.WithError(err).WithField("ip", ip.String()).Warn("Failed to setup direct route")
				setAppErr(appCl, logger, err)
			}
		default:
			directRoutesDone = true
		}
	}

	go func() {
		for {
			var ip netip.Addr
			select {
			case <-done:
				return
			case ip = <-directIPsCh:
			}
			if err := vpnClient.AddDirectRoute(ip); err != nil {
				logger.WithError(err).WithField("ip", ip.String()).Warn("Failed to setup direct route")
				setAppErr(appCl, logger, err)
			}
		}
	}()

	go func() {
		for {
			var ip netip.Addr
			select {
			case <-done:
				return
			case ip = <-nonDirectIPsCh:
			}
			if err := vpnClient.RemoveDirectRoute(ip); err != nil {
				logger.WithError(err).WithField("ip", ip.String()).Warn("Failed to remove direct route")
				setAppErr(appCl, logger, err)
			}
		}
	}()

	go func() {
		for {
			select {
			case <-done:
				return
			case reason := <-networkMovedCh:
				gw, moved, err := vpnClient.RepinDirectRoutes()
				l := logger.WithField("reason", reason)
				if err != nil {
					l.WithError(err).Warn("Failed to move direct routes to the new gateway")
					continue
				}
				if moved {
					l.WithField("gateway", gw.String()).Info("Direct routes moved to the new default gateway")
				}
			}
		}
	}()

	if runtime.GOOS != "windows" {
		osSigs := make(chan os.Signal, 2)
		sigs := []os.Signal{syscall.SIGTERM, syscall.SIGINT}
		for _, sig := range sigs {
			signal.Notify(osSigs, sig)
		}

		go func() {
			defer signal.Stop(osSigs)
			select {
			case <-osSigs:
				vpnClient.Close()
			case <-done:
			}
		}()
	} else {
		ipcClient, err := ipc.StartClient(skyenv.VPNClientName, nil)
		if err != nil {
			logger.WithError(err).Error("Error creating ipc server for VPN client")
			setAppErr(appCl, logger, err)
			return err
		}
		go vpnClient.ListenIPC(ipcClient)
	}

	defer setAppStatus(appCl, logger, appserver.AppDetailedStatusStopped)

	serveCh := make(chan error, 1)
	go func() {
		serveCh <- vpnClient.Serve()
	}()

	select {
	case err := <-serveCh:
		if err != nil {
			logger.WithError(err).Error("Failed to serve VPN")
			return err
		}
	case <-ctx.Done():
		vpnClient.Close()
		// Serve puts the routes and the DNS back on its way out.
		select {
		case <-serveCh: //nolint:errcheck // the stop was asked for
		case <-time.After(10 * time.Second):
			logger.Warn("The VPN client did not finish its cleanup in time")
		}
		return nil
	}

	return nil
}

func setAppErr(appCl *app.Client, log logging.FieldLogger, err error) {
	if appErr := appCl.SetError(err.Error()); appErr != nil {
		log.WithError(appErr).WithField("original_error", err).Warn("Failed to set error")
	}
}

func setAppStatus(appCl *app.Client, log logging.FieldLogger, status appserver.AppDetailedStatus) {
	if err := appCl.SetDetailedStatus(string(status)); err != nil {
		log.WithError(err).WithField("status", status).Warn("Failed to set status")
	}
}

// Execute executes root CLI command.
func Execute() {
	cmdutil.RunRoot(RootCmd)
}

func setAppPort(appCl *app.Client, log logging.FieldLogger, port routing.Port) {
	if err := appCl.SetAppPort(port); err != nil {
		log.WithError(err).WithField("port", port).Warn("Failed to set port")
	}
}
