// Package commands cmd/apps/skysocks-client/commands/skysocks-client.go c4-app-proxy
package commands

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/logging"

	"github.com/0magnet/calvin"
	ipc "github.com/0magnet/golang-ipc"
	"github.com/elazarl/goproxy"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	netproxy "golang.org/x/net/proxy"

	"github.com/skycoin/skywire/pkg/app"
	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skynetca"
	"github.com/skycoin/skywire/pkg/skysocks"
	"github.com/skycoin/skywire/pkg/skysocks/skysettings"
)

const (
	netType    = appnet.TypeSkynet
	serverPort = routing.Port(3) // skysocks server port
)

// Flag vars for the standalone binary only. In the visor all instances share this package, so
// runtime code must read only the per-invocation clientConfig.
var (
	addr           string
	serverPK       string
	spareSrv       string
	httpAddr       string
	retryDelay     int64
	tries          int64
	appPort        uint16
	reconnect      bool
	reconnectDelay int64
	direct         bool
	routed         bool
	dmsgFallback   bool
	tunnels        int64
	standbyPool    int64
	rangeSplit     bool
	rangeConc      int64
	rangeChunkKiB  int64
	rangePort      int64
	rangeHTTPS     bool
	rangeHTTPSCA   string
)

// clientConfig holds one invocation's settings. Never use package vars, because the visor runs
// many clients in one process and the last start would overwrite them.
type clientConfig struct {
	retrier        *netutil.Retrier
	addr           string
	serverPK       string
	spareSrv       string
	httpAddr       string
	retryDelay     int64
	tries          int64
	appPort        uint16
	reconnect      bool
	reconnectDelay int64
	direct         bool
	routed         bool
	dmsgFallback   bool
	tunnels        int64
	standbyPool    int64
	rangeSplit     bool
	rangeConc      int64
	rangeChunkKiB  int64
	rangePort      int64
	rangeHTTPS     bool
	rangeHTTPSCA   string
}

// configFromFlagVars copies the cobra flag vars once at start, for the standalone binary.
func configFromFlagVars() *clientConfig {
	return &clientConfig{
		addr:           addr,
		serverPK:       serverPK,
		spareSrv:       spareSrv,
		httpAddr:       httpAddr,
		retryDelay:     retryDelay,
		tries:          tries,
		appPort:        appPort,
		reconnect:      reconnect,
		reconnectDelay: reconnectDelay,
		direct:         direct,
		routed:         routed,
		dmsgFallback:   dmsgFallback,
		tunnels:        tunnels,
		standbyPool:    standbyPool,
		rangeSplit:     rangeSplit,
		rangeConc:      rangeConc,
		rangeChunkKiB:  rangeChunkKiB,
		rangePort:      rangePort,
		rangeHTTPS:     rangeHTTPS,
		rangeHTTPSCA:   rangeHTTPSCA,
	}
}

// parseArgs binds a fresh flag set onto this invocation's config and parses
// the args the visor launched it with. Defaults match the cobra flags.
func (c *clientConfig) parseArgs(args []string) error {
	fs := pflag.NewFlagSet("skysocks-client", pflag.ContinueOnError)
	fs.StringVar(&c.addr, "addr", skyenv.SkysocksClientAddr, "Client address")
	fs.StringVar(&c.serverPK, "srv", "", "PubKey of server")
	fs.StringVar(&c.spareSrv, "spare-srv", "", "comma separated exits to keep warm and fail over to")
	fs.StringVar(&c.httpAddr, "http", "", "http proxy mode")
	fs.Int64Var(&c.tries, "tries", 3, "number of tries")
	fs.Int64Var(&c.retryDelay, "retry-time", 5, "delay between tries")
	fs.Uint16Var(&c.appPort, "port", 0, "routing port")
	fs.BoolVar(&c.reconnect, "reconnect", false, "in-process reconnect on stream failure")
	fs.Int64Var(&c.reconnectDelay, "reconnect-delay", 2, "seconds between reconnect attempts")
	fs.BoolVar(&c.direct, "direct", false, "force a direct-transport-only route to the server (1-hop, bypass the route-finder + setup node); self-heals on server restart")
	fs.BoolVar(&c.routed, "routed", false, "always dial through a route group (skip the direct shortcut)")
	fs.BoolVar(&c.dmsgFallback, "dmsg-fallback", false, "fall back to a direct dmsg stream if the skynet dial fails")
	fs.Int64Var(&c.tunnels, "tunnels", skyenv.SkysocksClientTunnels, "number of independent tunnels to stripe connections across")
	fs.Int64Var(&c.standbyPool, "standby-pool", skyenv.SkysocksClientStandbyPool, "cap on tunnels held to the exit including the active ones; extras are kept in standby (0 = active tunnels only; -1 = auto: one per disjoint route to the exit, up to pool.size_cap)")
	// Bind range-split flags here too, so they work when the visor launches the app.
	fs.BoolVar(&c.rangeSplit, "range-split", true, "split range-capable HTTP (:80) GETs across tunnels")
	fs.Int64Var(&c.rangeConc, "range-concurrency", 8, "concurrent range streams per split download")
	fs.Int64Var(&c.rangeChunkKiB, "range-chunk-kib", 4096, "bytes per range request, in KiB")
	fs.Int64Var(&c.rangePort, "range-port", 80, "destination port treated as plaintext HTTP for range-splitting")
	fs.BoolVar(&c.rangeHTTPS, "range-split-https", false, "also split HTTPS (:443) GETs via a local MITM root (opt-in)")
	fs.StringVar(&c.rangeHTTPSCA, "range-split-https-ca-dir", "", "directory for the HTTPS range-split MITM root")
	return fs.Parse(args)
}

func init() {
	launcher.RegisterApp("skysocks-client", RunSkysocksClient)
	launcher.RegisterAppFlags("skysocks-client", RootCmd.Flags())
	RootCmd.Flags().StringVar(&addr, "addr", skyenv.SkysocksClientAddr, "Client address to listen on")
	RootCmd.Flags().StringVar(&serverPK, "srv", "", "PubKey of the server to connect to")
	RootCmd.Flags().StringVar(&spareSrv, "spare-srv", "", "comma separated exits to keep warm: one is dialed and live tested beside --srv, and new connections move to it at once when the active exit fails")
	RootCmd.Flags().StringVar(&httpAddr, "http", "", "http proxy mode")
	RootCmd.Flags().Int64Var(&tries, "tries", 3, "number of tries")
	RootCmd.Flags().Int64Var(&retryDelay, "retry-time", 5, "delay between each try")
	RootCmd.Flags().Uint16Var(&appPort, "port", 0, "routing port for communication between app and visor")
	// With --reconnect the process re-dials after a failure instead of exiting, which closes the
	// gap the restart policy leaves. That policy remains a backstop.
	RootCmd.Flags().BoolVar(&reconnect, "reconnect", false, "in-process reconnect on stream failure (vs exiting)")
	RootCmd.Flags().Int64Var(&reconnectDelay, "reconnect-delay", 2, "seconds between in-process reconnect attempts")
	RootCmd.Flags().BoolVar(&direct, "direct", false, "force a direct-transport-only route to the server (create the transport on demand, dial 1-hop, bypass the route-finder + setup node); self-heals when the server restarts")
	RootCmd.Flags().BoolVar(&routed, "routed", false, "always dial through a route group, even when a direct transport to the server exists (skips the direct shortcut, so the session has mux legs to pin or reconcile)")
	RootCmd.Flags().BoolVar(&dmsgFallback, "dmsg-fallback", false, "if the skynet (route) dial to the server fails, fall back to a direct dmsg stream (opt-in: dmsg relays via a dmsg server — higher latency + the server sees both endpoint PKs)")
	// Independent tunnels striped by least load so throughput sums, each preferring an unused
	// first hop. See docs/mux_aggregation_rfc.md.
	RootCmd.Flags().Int64Var(&tunnels, "tunnels", skyenv.SkysocksClientTunnels, "number of independent tunnels to stripe connections across; each extra tunnel is dialed on the best-ranked route (lowest measured first-hop latency) whose first hop no earlier tunnel holds, so their throughputs sum. 1 = a single tunnel over the AppDirect shortcut")
	// Standby tunnels on unused first hops, held idle for instant switching. This caps the total,
	// active ones included, to bound setup-node load.
	RootCmd.Flags().Int64Var(&standbyPool, "standby-pool", skyenv.SkysocksClientStandbyPool, "maximum tunnels held open to the exit INCLUDING the active --tunnels; the extras are held in standby (dialed, kept alive and measured, carrying no streams) so a failing tunnel is replaced instantly instead of re-dialed. The pool fills one tunnel at a time until the topology has no disjoint first hop left, then stops; this is the ceiling, not a target. 0 = hold only the active tunnels; -1 (default) = auto: one tunnel per disjoint route to the exit, up to pool.size_cap")
	// Split plain :80 GETs to range-capable origins across tunnels, with no client cooperation.
	// On by default and engages only when the origin answers 206.
	RootCmd.Flags().BoolVar(&rangeSplit, "range-split", true, "transparently split range-capable HTTP (:80) GETs into concurrent byte ranges across tunnels")
	RootCmd.Flags().Int64Var(&rangeConc, "range-concurrency", 8, "concurrent range streams per split download")
	RootCmd.Flags().Int64Var(&rangeChunkKiB, "range-chunk-kib", 4096, "bytes per range request, in KiB")
	RootCmd.Flags().Int64Var(&rangePort, "range-port", 80, "destination port treated as plaintext HTTP for range-splitting (a bench origin on another port can be split; production stays on 80)")
	// :443 range-split terminates TLS with a local unconstrained root that can forge any host. It
	// is an opt-in, and the browser must import the root.
	RootCmd.Flags().BoolVar(&rangeHTTPS, "range-split-https", false, "ALSO split HTTPS (:443) GETs by terminating TLS with a local MITM root (opt-in; import the printed CA into the browser)")
	RootCmd.Flags().StringVar(&rangeHTTPSCA, "range-split-https-ca-dir", "", "directory holding the HTTPS range-split MITM root (ca.crt/ca.key); created on first use (default: <home>/.skywire/rangesplit-mitm)")
}

// RootCmd is the root command for skysocks
var RootCmd = &cobra.Command{
	Use:                   "skysocks-client",
	Short:                 "skywire socks5 proxy client application",
	Long:                  calvin.AsciiFont("skysocks-client"),
	SilenceErrors:         true,
	SilenceUsage:          true,
	DisableSuggestions:    true,
	DisableFlagsInUseLine: true,
	Version:               buildinfo.Version(),
	Run: func(_ *cobra.Command, args []string) {
		ctx := context.Background()
		if err := RunSkysocksClient(ctx, args); err != nil {
			cmdutil.Fatal(err)
		}
	},
}

// RunSkysocksClient runs the skysocks client app logic.
func RunSkysocksClient(ctx context.Context, args []string) error {
	// Capture all settings once, from args when the visor launches us, else from the cobra vars.
	cfg := &clientConfig{}
	if len(args) > 0 {
		if err := cfg.parseArgs(args); err != nil {
			return fmt.Errorf("failed to parse flags: %w", err)
		}
	} else {
		cfg = configFromFlagVars()
	}

	appCl := app.NewClient(nil)
	defer appCl.Close()
	log := appCl.Log()

	cfg.retrier = netutil.NewRetrier(log, time.Duration(cfg.retryDelay)*time.Second, netutil.DefaultMaxBackoff, cfg.tries, 1)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	port := appCl.Config().RoutingPort
	if cfg.appPort != 0 {
		port = routing.Port(cfg.appPort)
	}
	setAppPort(appCl, log, port)

	bi := buildinfo.Get()
	log.Infof("Version %q built on %q against commit %q", bi.Version, bi.Date, bi.Commit)

	if cfg.serverPK == "" {
		err := errors.New("Empty server PubKey. Exiting")
		log.Error(err)
		setAppErr(appCl, log, err)
		return err
	}

	pk := cipher.PubKey{}
	if err := pk.UnmarshalText([]byte(cfg.serverPK)); err != nil {
		log.WithError(err).Error("Invalid server PubKey")
		setAppErr(appCl, log, err)
		return err
	}
	exits, err := exitList(pk, cfg.spareSrv)
	if err != nil {
		log.WithError(err).Error("Invalid spare exit PubKey")
		setAppErr(appCl, log, err)
		return err
	}

	defer setAppStatus(appCl, log, appserver.AppDetailedStatusStopped)

	// httpProxy is bound once per process, so it survives reconnect cycles.
	httpCtx, httpCancel := context.WithCancel(ctx)
	defer httpCancel()
	if cfg.httpAddr != "" {
		go httpProxy(httpCtx, cfg.httpAddr, cfg.addr, log)
	}

	// Load the :443 MITM root once before any dial, so the CA can be imported first and every
	// reconnect uses the same one. It can forge any host, so it is opt-in.
	var (
		mitmCert   *x509.Certificate
		mitmMinter skynetca.LeafMinter
	)
	if cfg.rangeHTTPS {
		caDir := cfg.rangeHTTPSCA
		if caDir == "" {
			home, herr := os.UserHomeDir()
			if herr != nil {
				home = "."
			}
			caDir = filepath.Join(home, ".skywire", "rangesplit-mitm")
		}
		cert, minter, herr := skysocks.LoadOrCreateMITMCA(caDir)
		if herr != nil {
			log.WithError(herr).Warn("HTTPS range-splitting requested but its MITM root could not be initialized; :443 will splice through unchanged")
		} else {
			mitmCert, mitmMinter = cert, minter
			pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
			log.Warnf("HTTPS range-splitting ENABLED — import this root into your browser to trust intercepted origins; it can forge any host, so remove it when done:\n  CA file: %s\n%s", filepath.Join(caDir, "ca.crt"), string(pemBytes))
		}
	}

	// SIGINT cancels the outer ctx so the cycle loop exits. It is installed once per process.
	cycleCtx, cycleCancel := context.WithCancel(ctx)
	defer cycleCancel()
	if runtime.GOOS != "windows" {
		termCh := make(chan os.Signal, 1)
		signal.Notify(termCh, os.Interrupt)
		defer signal.Stop(termCh)
		go func() {
			select {
			case <-termCh:
				cycleCancel()
			case <-cycleCtx.Done():
			}
		}()
	}

	// build dials one exit. Widening and the standby pool wait for the returned call, so a warm
	// spare holds one tunnel until it serves.
	build := func(ctx context.Context, exit cipher.PubKey) (*skysocks.Client, func(), error) {
		// Re-read resolvers per exit, so a new one is picked up without restarting the app.
		resolvers := localResolvers(appCl, log)
		conn, err := dialServer(ctx, cfg, appCl, exit, false, false, poolFilter{})
		if err != nil {
			return nil, nil, fmt.Errorf("dial server: %w", err)
		}
		log.Infof("Connected to %v", exit)
		client, err := skysocks.NewClient(conn, appCl)
		if err != nil {
			_ = conn.Close() //nolint:errcheck,gosec
			return nil, nil, fmt.Errorf("new client: %w", err)
		}
		client.SetLocalResolvers(resolvers)
		// The resolvers and this app are launcher apps in no fixed order, so an
		// answer above may still be missing one: re-ask on the keepalive tick.
		client.SetLocalResolverRefresh(func() *skysocks.LocalResolvers {
			return localResolvers(appCl, log)
		})
		// Transparent HTTP range-splitting (see rangesplit.go).
		client.SetRangeSplit(cfg.rangeSplit, int(cfg.rangeConc), cfg.rangeChunkKiB*1024)
		client.SetRangeSplitPort(int(cfg.rangePort))
		if mitmMinter != nil {
			client.SetHTTPSRangeSplitMinter(mitmCert, mitmMinter)
		}
		widen := func() {
			// Keep --tunnels healthy tunnels, re-dialing a dead one on a
			// disjoint first hop (docs/mux_aggregation_rfc.md steps 3-4).
			client.SetTunnelTarget(int(cfg.tunnels))
			// Widen in the background, then hand the set to the Client's own
			// re-dial and standby-pool loops (tunnel_fill.go).
			tunnelFill{
				ctx:     ctx,
				tunnels: cfg.tunnels,
				dial: func() (net.Conn, error) {
					return dialServer(ctx, cfg, appCl, exit, true, false, poolFilter{})
				},
				add: client.AddTunnel,
				wire: func() {
					if cfg.tunnels <= 1 {
						return
					}
					client.SetTunnelRedial(func() (net.Conn, error) {
						excl, types := client.PoolFilter()
						return dialServer(ctx, cfg, appCl, exit, true, false, poolFilter{excludePKs: excl, requireTpTypes: types})
					})
					// Standby pool: a disjoint first hop is required, so the
					// router's refusal tells the Client the topology is used up.
					client.SetPoolDial(func() (net.Conn, error) {
						excl, types := client.PoolFilter()
						return dialServer(ctx, cfg, appCl, exit, true, true, poolFilter{excludePKs: excl, requireTpTypes: types})
					})
					client.SetStandbyPool(int(cfg.standbyPool))
					// Leg reserves: the visor turns one back into a tunnel on
					// this dial instead of setting up a route (router/leg_adopt.go).
					client.SetReserveAdopt(func(port uint16) (net.Conn, error) {
						return appCl.DialWithOptions(appnet.Addr{Net: netType, PubKey: exit, Port: serverPort},
							appserver.DialOptionsReq{MuxRoutes: 1, TunnelRole: skysocks.TunnelRoleActive, AdoptReservePort: port})
					})
				},
				log: log,
			}.start()
		}
		return client, widen, nil
	}

	if runtime.GOOS == "windows" {
		ipcClient, err := ipc.StartClient(skyenv.SkysocksClientName, nil)
		if err != nil {
			setAppErr(appCl, log, err)
			return fmt.Errorf("start IPC client: %w", err)
		}
		go func() {
			ipcShutdownWait(ipcClient)
			cycleCancel()
		}()
	}

	baseDelay := time.Duration(cfg.reconnectDelay) * time.Second
	front, err := listenFront(cycleCtx, cfg.addr, cfg.reconnect, baseDelay, log)
	if err != nil {
		if cycleCtx.Err() != nil {
			return nil
		}
		log.WithError(err).Error("skysocks-client failed")
		setAppErr(appCl, log, err)
		return err
	}
	log.Infof("Listening skysocks client on %s", cfg.addr)

	standby := &exitStandby{
		exits:     exits,
		reconnect: cfg.reconnect,
		delay:     baseDelay,
		build:     build,
		liveTest: func(ctx context.Context, lis *connQueueListener) error {
			return exitLiveTest(ctx, lis, exitLiveTestAddr)
		},
		disconnected: func(ctx context.Context, lis net.Listener) {
			skysocks.ServeDisconnected(ctx, lis, appCl, localResolvers(appCl, log))
		},
		status:      func(st appserver.AppDetailedStatus) { setAppStatus(appCl, log, st) },
		log:         log,
		checkEvery:  500 * time.Millisecond,
		retestEvery: 3 * time.Minute,
		cooldown:    10 * time.Minute,
	}
	if err := standby.run(cycleCtx, front); err != nil {
		log.WithError(err).Error("skysocks-client failed")
		setAppErr(appCl, log, err)
		return err
	}
	return nil
}

// listenFront binds the SOCKS5 listener, retrying with --reconnect while the
// address is still held, for example by the instance this one replaces.
func listenFront(ctx context.Context, addr string, retry bool, delay time.Duration, log logging.FieldLogger) (net.Listener, error) {
	for {
		l, err := skysocks.ReuseListen(addr)
		if err == nil || !retry {
			if err != nil {
				return nil, fmt.Errorf("listen: %w", err)
			}
			return l, nil
		}
		log.WithError(err).Warnf("Cannot listen on %s yet; retrying in %v", addr, delay)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(max(delay, time.Second)):
		}
	}
}

// ipcShutdownWait returns when the Windows IPC channel asks the app to stop or
// fails.
func ipcShutdownWait(c *ipc.Client) {
	for {
		m, err := c.Read()
		if err != nil {
			return
		}
		if m != nil && m.MsgType == skyenv.IPCShutdownMessageType {
			return
		}
	}
}

// poolFilter limits the peers and first-hop transport types of a tunnel dial. The zero value
// is no filter.
type poolFilter struct {
	excludePKs     []string
	requireTpTypes []string
}

// dialServer dials one tunnel. diversify asks for a different first hop. standby requires one,
// and its refusal is returned unretried to avoid a setup-node storm (#4325).
func dialServer(ctx context.Context, cfg *clientConfig, appCl *app.Client, pk cipher.PubKey, diversify, standby bool, filter poolFilter) (net.Conn, error) {
	// Send the role with the dial, as the router will not widen a group of unknown role.
	role := skysocks.DialTunnelRole(int(cfg.tunnels), cfg.routed, standby)
	// group forms a route group, as --routed and --tunnels >1 need, or extra tunnels share one
	// direct transport. The caller sets status, as a spare dials while Running.
	dialWith := func(group bool) func(context.Context, appnet.Addr) (net.Conn, error) {
		return dialWithin(func(a appnet.Addr) (net.Conn, error) {
			if a.Net == netType && (cfg.direct || diversify || group) {
				mux := 0
				if group {
					// 1 means "form a route group". The visor decides the leg count (router.applyDialTunnelLegs).
					// TODO(mux): pass the per-app width once proxy mux ops expose one.
					mux = 1
				}
				return appCl.DialWithOptions(a, appserver.DialOptionsReq{
					MuxRoutes:           mux,
					Direct:              cfg.direct,
					DiversifyTransports: diversify,
					// The pool filter is read per dial, so changes apply to the next dial. Initial dials have none.
					ExcludeFirstHopPKs:   filter.excludePKs,
					RequireFirstHopTypes: filter.requireTpTypes,
					// A standby dial requires a free first hop, and the refusal tells the pool to stop.
					RequireDisjointFirstHop: standby,
					TunnelRole:              role,
				})
			}
			return appCl.Dial(a)
		})
	}
	nets := []appnet.Type{netType}
	if cfg.dmsgFallback {
		nets = append(nets, appnet.TypeDmsg)
	}
	var conn net.Conn
	// A "no disjoint first hop" refusal is final, so report success to the retrier and return it.
	var exhausted error
	group := cfg.routed || cfg.tunnels > 1

	// The implicit --tunnels default gets one bounded route-group attempt, then decays to the
	// direct shortcut so the session still starts. Explicit requests never decay.
	if firstTunnelGroupDecays(cfg, diversify, standby) {
		gctx, gcancel := context.WithTimeout(ctx, skysettings.Dur(skysettings.TunnelGroupDialCeiling))
		c, _, gerr := appnet.DialWithFallback(gctx, dialWith(true), pk, serverPort, nets...)
		gcancel()
		if gerr == nil {
			return c, nil
		}
		appCl.Log().Warnf("The first tunnel's route group could not be set up (%v); falling back to a direct session over one transport. Aggregation resumes as soon as a route group can be built.", gerr)
		group = false
	}

	dial := dialWith(group)
	err := cfg.retrier.Do(ctx, func() error {
		var err error
		conn, _, err = appnet.DialWithFallback(ctx, dial, pk, serverPort, nets...)
		if err != nil && app.IsNoDisjointFirstHop(err) {
			exhausted = err
			return nil
		}
		return err
	})
	if exhausted != nil {
		return nil, exhausted
	}
	if err != nil {
		return nil, err
	}

	return conn, nil
}

// dialWithin gives a dial that takes no context the limit of one. A connection that
// arrives after it is closed.
func dialWithin(dial func(appnet.Addr) (net.Conn, error)) func(context.Context, appnet.Addr) (net.Conn, error) {
	type result struct {
		conn net.Conn
		err  error
	}
	return func(ctx context.Context, a appnet.Addr) (net.Conn, error) {
		done := make(chan result, 1)
		go func() {
			conn, err := dial(a)
			done <- result{conn, err}
		}()
		select {
		case r := <-done:
			return r.conn, r.err
		case <-ctx.Done():
			go func() {
				if r := <-done; r.conn != nil {
					_ = r.conn.Close() //nolint:errcheck
				}
			}()
			return nil, ctx.Err()
		}
	}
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

// socksDialer dials through the SOCKS5 listener at addr, on loopback when addr
// names no host or every address.
func socksDialer(addr string) (netproxy.ContextDialer, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	d, err := netproxy.SOCKS5("tcp", net.JoinHostPort(host, port), nil, netproxy.Direct)
	if err != nil {
		return nil, err
	}
	dialer, ok := d.(netproxy.ContextDialer)
	if !ok {
		return nil, errors.New("the SOCKS5 dialer takes no context")
	}
	return dialer, nil
}

func httpProxy(ctx context.Context, httpAddr, sockscAddr string, log logging.FieldLogger) {
	proxy := goproxy.NewProxyHttpServer()

	dialer, err := socksDialer(sockscAddr)
	if err != nil {
		log.WithError(err).Error("Failed to parse socks address")
		return
	}
	// Every connection has to take the proxy: CONNECT does not use Tr.Proxy, and
	// an HTTPS_PROXY from the environment would divert it.
	proxy.Tr = &http.Transport{DialContext: dialer.DialContext}
	proxy.ConnectDial = nil

	log.Infof("Serving http proxy %v", httpAddr)
	httpProxySrv := &http.Server{
		Addr:              httpAddr,
		Handler:           proxy,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		<-ctx.Done()
		//nolint:errcheck
		httpProxySrv.Close() //nolint:errcheck,gosec
		log.Info("Stopping http proxy")
	}()

	if err := httpProxySrv.ListenAndServe(); err != nil {
		log.WithError(err).Error("Error serving http proxy")
	}
}

// Execute executes root CLI command.
func Execute() {
	if err := RootCmd.Execute(); err != nil {
		cmdutil.Fatal("Failed to execute command: ", err)
	}
}

func setAppPort(appCl *app.Client, log logging.FieldLogger, port routing.Port) {
	if err := appCl.SetAppPort(port); err != nil {
		log.WithError(err).WithField("port", port).Warn("Failed to set port")
	}
}

// localResolvers wraps the visor's resolving proxies, dialed via its own PK (see
// appnet/local_service.go). Failures are ignored and targets then go to the exit.
func localResolvers(appCl *app.Client, log logging.FieldLogger) *skysocks.LocalResolvers {
	if appCl == nil {
		return nil
	}
	svcs, err := appCl.LocalServices()
	if err != nil {
		log.WithError(err).Debug("Visor did not list its local services; mesh names will go to the exit")
		return nil
	}
	visorPK := appCl.Config().VisorPK
	return skysocks.NewLocalResolvers(svcs, func(port routing.Port) (net.Conn, error) {
		return appCl.Dial(appnet.Addr{Net: netType, PubKey: visorPK, Port: port})
	})
}
