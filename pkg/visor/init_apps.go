// Package visor pkg/visor/init_apps.go c3-vis-core
// init_apps.go contains app launcher and CLI initialization logic.
package visor

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	nrpc "github.com/0magnet/gobrpc"

	"github.com/soheilhy/cmux"
	"golang.org/x/net/proxy"
	"google.golang.org/grpc"

	"github.com/0magnet/bottle/vnet"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/cipher"
	dmsgdisc "github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/proxyinterstitial"
	"github.com/skycoin/skywire/pkg/proxystatus"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skymail"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	"github.com/skycoin/skywire/pkg/visor/rpcgrpc"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
	"github.com/skycoin/skywire/pkg/vpn"
)

func initLauncher(_ context.Context, v *Visor, _ *logging.Logger) error {
	conf := v.conf.Launcher

	// Prepare proc manager.
	procM, err := appserver.NewProcManager(v.MasterLogger(), &v.serviceDisc, v.ebc, v.notifyHub, conf.ServerAddr, v.conf.LocalPath)
	if err != nil {
		err := fmt.Errorf("failed to start proc_manager: %w", err)
		return err
	}

	v.pushCloseStack("launcher.proc_manager", procM.Close)

	// Restore the operator's live app settings before any app starts (see
	// api_app_settings.go).
	v.restoreAppSettings(procM)

	// Give apps serving their own status host the visor's per-leg mux telemetry. The provider
	// is resolved lazily at call time.
	procM.SetProxyStatusFn(func(appName string) (proxystatus.Snapshot, bool) {
		if appName != skyenv.SkysocksClientName {
			return proxystatus.Snapshot{}, false
		}
		snap, err := v.proxyStatusProvider().StatusSnapshot(proxystatus.SurfaceSkysocks)
		if err != nil {
			return proxystatus.Snapshot{}, false
		}
		return snap, true
	})

	// Skychat reads the contact book so a contact named there shows by name
	// where the operator has not set a skychat nickname. No other app may.
	procM.SetContactNamesFn(v.appContactNames)
	// SkyDNS answers contact names as the resolving proxies do.
	procM.SetContactResolverNamesFn(v.appContactResolverNames)

	// The mailbox app seals and opens mail with the visor's key, which stays here.
	procM.SetMailHostFn(v.appMailHost)

	// Skychat parks 1:1 messages for offline contacts, sealed with the visor's key.
	procM.SetChatHostFn(v.appChatHost)

	// A browser visor's stored --srv was written by its own exit picker (#4415),
	// not by its user, so it is dropped once and a random live exit used.
	if runtime.GOOS == "js" {
		if dropped, err := v.conf.ProxyExitPinDropOnce(skyenv.SkysocksClientName); err != nil {
			v.log.WithError(err).Warn("could not drop the stored skysocks-client exit")
		} else if dropped != "" {
			v.log.WithField("exit", dropped).Info("Dropped the stored skysocks-client exit; a random live exit is chosen instead")
		}
	}

	// Synthesize Internal-app entries for launcher-managed subsystems (RFC #2775). An
	// explicit operator entry wins.
	apps := append([]appserver.AppConfig(nil), conf.Apps...)

	// pty uses RestartPolicy=Always, so stopping the app does nothing. Removing conf.Pty and
	// restarting is the only way to disable it.
	if v.dmsgPty != nil && !appsContains(apps, "pty") {
		apps = append(apps, appserver.AppConfig{
			Name:          "pty",
			Binary:        "", // internal — RunFunc registered by initDmsgpty
			AutoStart:     true,
			LauncherMode:  string(appcommon.RunModeInternal),
			RestartPolicy: string(appcommon.RestartAlways),
		})
	}

	// The embedded SOCKS5 proxies restart on failure but respect an operator stop. AutoStart
	// follows Enable.
	if v.embeddedDmsgWeb != nil && !appsContains(apps, "dmsgweb") {
		autostart := false
		if v.conf.DmsgWeb != nil {
			autostart = v.conf.DmsgWeb.Enable
		}
		apps = append(apps, appserver.AppConfig{
			Name:          "dmsgweb",
			AutoStart:     autostart,
			LauncherMode:  string(appcommon.RunModeInternal),
			RestartPolicy: string(appcommon.RestartOnFailure),
		})
	}
	if v.embeddedSkynetWeb != nil && !appsContains(apps, "skynetweb") {
		autostart := false
		if v.conf.SkynetWeb != nil {
			autostart = v.conf.SkynetWeb.Enable
		}
		apps = append(apps, appserver.AppConfig{
			Name:          "skynetweb",
			AutoStart:     autostart,
			LauncherMode:  string(appcommon.RunModeInternal),
			RestartPolicy: string(appcommon.RestartOnFailure),
		})
	}
	// The mailbox, on by default. Its enable lives in the mailbox's own
	// settings.json, so a live `cli mail` change survives a restart.
	if _, ok := launcher.GetApp(skymailApp); ok && !appsContains(apps, skymailApp) {
		enabled, _, err := skymailEffective(v.conf)
		if err != nil {
			v.log.WithError(err).Warn("mailbox: unreadable " + skymail.SettingsFile + "; using the config")
		}
		apps = append(apps, appserver.AppConfig{
			Name:          skymailApp,
			Args:          skymailArgs(v.conf),
			AutoStart:     enabled,
			LauncherMode:  string(appcommon.RunModeInternal),
			RestartPolicy: string(appcommon.RestartOnFailure),
		})
	}
	// One row per extra resolver, "resolver-<name>". Port conflict losers were already
	// dropped.
	for _, er := range v.embeddedResolvers {
		if appsContains(apps, er.appName) {
			continue
		}
		apps = append(apps, appserver.AppConfig{
			Name:          er.appName,
			AutoStart:     er.enable,
			LauncherMode:  string(appcommon.RunModeInternal),
			RestartPolicy: string(appcommon.RestartOnFailure),
		})
	}

	// skysocks-client would crash-loop without a server key, so defer autostart and pick an
	// exit from service discovery in the background.
	autoProxyClient := false
	pinnedProxy := false
	for i, ac := range apps {
		if ac.Name == skyenv.SkysocksClientName && ac.AutoStart {
			autoProxyClient = true
			srv := argValue(ac.Args, "--srv")
			if srv != "" {
				// The operator's pin: never rotated, its failure reported.
				// The visor's own choice is never written to the config.
				pinnedProxy = true
				v.pinnedProxyExit.Store(&srv)
			} else {
				apps[i].AutoStart = false
			}
		}
	}

	// Prepare launcher.
	launchConf := launcher.AppLauncherConfig{
		VisorPK:       v.conf.PK,
		Apps:          apps,
		ServerAddr:    conf.ServerAddr,
		BinPath:       conf.BinPath,
		LocalPath:     v.conf.LocalPath,
		DisplayNodeIP: conf.DisplayNodeIP,
	}

	launchLog := v.MasterLogger().PackageLogger("launcher")

	launch, err := launcher.NewLauncher(launchLog, launchConf, v.dmsgC, v.router, procM)
	if err != nil {
		err := fmt.Errorf("failed to start launcher: %w", err)
		return err
	}
	// Networkers are process wide. If left, the next visor after a reload would bind skynet
	// mirrors on this closed router.
	v.pushCloseStack("launcher.networkers", func() error {
		appnet.ClearNetworkers()
		return nil
	})

	// Set before the start of the apps, so the API works while one of them waits for the network.
	v.initLock.Lock()
	v.procM = procM
	v.appL = launch
	v.initLock.Unlock()

	launch.AutoStart(launcher.EnvMap{
		skyenv.VPNClientName: vpnEnvMaker(v.ctx, v.conf, v.dmsgC, v.dmsgDC, v.tpM.TransportRemoteAddrs, v.arUDPAddress),
		skyenv.VPNServerName: vpnEnvMaker(v.ctx, v.conf, v.dmsgC, v.dmsgDC, nil, nil),
	})

	if autoProxyClient {
		go v.autoStartProxyClient(v.MasterLogger().PackageLogger("proxy_client_auto"), pinnedProxy) //nolint:gosec // G118: uses v.ctx, outlives the init ctx by design
	}

	return nil
}

// argsContain reports whether an app's args include the given flag.
func argsContain(args []string, flag string) bool {
	return slices.Contains(args, flag)
}

// argValue returns the value of a string flag in an app's args, in any form,
// or "" when the flag is absent or has no value.
func argValue(args []string, flag string) string {
	return visorconfig.AppArgValue(args, flag)
}

// PinnedProxyExit returns the skysocks-client --srv key from config at boot, or "" if it
// did not autostart on one. This tells it apart from later switches.
func (v *Visor) PinnedProxyExit() string {
	if pk := v.pinnedProxyExit.Load(); pk != nil {
		return *pk
	}
	return ""
}

// proxyClientTakenOver reports, logging once, whether the operator has taken over
// skysocks-client. The auto-exit loop must then never stop or re-point it.
func (v *Visor) proxyClientTakenOver(log *logging.Logger, want string, expectRunning bool) bool {
	configured := v.GetSkysocksClientAddress()
	running := false
	if v.procM != nil {
		proc, ok := v.procM.ProcByName(skyenv.SkysocksClientName)
		running = ok && proc != nil
	}
	if !proxyExitTakenOver(configured, want, running, expectRunning) {
		return false
	}
	log.WithField("configured_exit", configured).WithField("loop_exit", want).
		Info("proxy client re-pointed by the operator; auto-exit rotation stands down")
	return true
}

// proxyExitTakenOver is the pure decision behind proxyClientTakenOver. want is "" until
// the loop has set an exit.
func proxyExitTakenOver(configured, want string, running, expectRunning bool) bool {
	if want != "" && configured != "" && configured != want {
		return true
	}
	return running && !expectRunning
}

// proxyExitRecheckInterval is how often a verified exit is re-probed. It is slow to avoid
// extra traffic and rotating off a working exit.
const proxyExitRecheckInterval = 30 * time.Minute

// proxyVerifyReadLimit bounds the verification read. It must pass the interstitial's
// mesh-boot wrapper, about 3 KiB in.
const proxyVerifyReadLimit = 4096

// verifyProxyExit fetches a page through the local skysocks-client, retrying, and checks
// the reply was relayed, since a dead tunnel makes the client answer itself.
func (v *Visor) verifyProxyExit(ctx context.Context, log *logging.Logger) bool {
	ok, _ := v.verifyProxyExitErr(ctx, log) //nolint:errcheck
	return ok
}

// verifyProxyExitErr is verifyProxyExit that also returns the last probe error.
func (v *Visor) verifyProxyExitErr(ctx context.Context, log *logging.Logger) (bool, error) {
	var lastErr error
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(10 * time.Second):
		}
		sd, err := proxy.SOCKS5("tcp", skyenv.SkysocksClientAddr, nil, vnetProxyDialer{})
		if err != nil {
			lastErr = err
			continue
		}
		conn, err := sd.Dial("tcp", "neverssl.com:80")
		if err != nil {
			lastErr = err
			log.WithError(err).Debug("proxy verify: CONNECT failed; retrying within window")
			continue
		}
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second)) //nolint:errcheck
		// neverssl.com answers 403 without a User-Agent.
		_, _ = conn.Write([]byte("GET / HTTP/1.0\r\nHost: neverssl.com\r\nUser-Agent: skywire-visor\r\nConnection: close\r\n\r\n")) //nolint:errcheck
		// Read a bounded prefix, enough for the headers and the interstitial's marker about 3 KiB
		// in.
		head := make([]byte, proxyVerifyReadLimit)
		n, rerr := io.ReadFull(conn, head)
		_ = conn.Close() //nolint:errcheck
		if n > 0 && relayedResponseOK(head[:n]) {
			// An exit can relay plain HTTP by name and still fail HTTPS or a
			// connection to an address, which is what browsers and guests use.
			if err := tlsThroughExit(sd, proxyVerifyTLSAddr); err != nil {
				lastErr = err
				log.WithError(err).Debug("proxy verify: HTTP relayed but TLS to an address did not; retrying within window")
				continue
			}
			return true, nil
		}
		lastErr = rerr
		if lastErr == nil {
			lastErr = errNoRelayedResponse
		}
		log.WithError(rerr).WithField("bytes", n).
			Debug("proxy verify: no relayed HTTP response (locally synthesized or malformed); retrying within window")
	}
	return false, lastErr
}

// errNoRelayedResponse means the local client synthesized the reply instead of relaying
// it.
var errNoRelayedResponse = errors.New("no relayed HTTP response through the exit")

// relayedResponseOK reports whether raw is an HTTP/1.x reply relayed from the exit and
// not the client's interstitial. The status code is deliberately ignored.
func relayedResponseOK(raw []byte) bool {
	line, _, ok := bytes.Cut(raw, []byte("\r\n"))
	if !ok || !bytes.HasPrefix(line, []byte("HTTP/1.")) {
		return false
	}
	f := bytes.Fields(line)
	if len(f) < 2 {
		return false
	}
	code, err := strconv.Atoi(string(f[1]))
	if err != nil || code < 100 || code >= 600 {
		return false
	}
	return !proxyinterstitial.SyntheticResponse(raw)
}

// vnetProxyDialer adapts bottle/vnet to proxy.Dialer, so the probe reaches the listener
// on this build's loopback.
type vnetProxyDialer struct{}

func (vnetProxyDialer) Dial(network, addr string) (net.Conn, error) {
	return vnet.DialTimeout(network, addr, 10*time.Second)
}

// appsContains reports whether apps has an entry named name, so an operator's entry is
// not synthesized over.
func appsContains(apps []appserver.AppConfig, name string) bool {
	for _, ac := range apps {
		if ac.Name == name {
			return true
		}
	}
	return false
}

// vpnDirectDmsgAddr returns the dmsg server address the vpn-client must route around the
// tunnel, or false for skynet sessions, whose remote is not an IP.
func vpnDirectDmsgAddr(ses interface {
	Carrier() string
	CarrierAddr() string
	RemoteTCPAddr() net.Addr
}) (string, bool) {
	if c := ses.Carrier(); c == dmsg.CarrierSkynet || c == dmsg.CarrierInProcess {
		return "", false
	}
	remote := ses.RemoteTCPAddr().String()
	if _, _, err := net.SplitHostPort(remote); err == nil {
		return remote, true
	}
	u, err := url.Parse(ses.CarrierAddr())
	if err != nil || u.Hostname() == "" {
		return "", false
	}
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "ws" || u.Scheme == "http" {
			port = "80"
		}
	}
	return net.JoinHostPort(u.Hostname(), port), true
}

// arUDPAddress is the address resolver's sudph UDP address, or "" when unknown.
func (v *Visor) arUDPAddress() string {
	if r, ok := v.arClient.(addrresolver.UDPAddressReporter); ok {
		return r.UDPAddress()
	}
	return ""
}

// vpnEnvMaker makes the env for the vpn apps, the addresses the tunnel must route around. It
// waits for a dmsg server until ctx ends. arUDPAddress gives the resolver's sudph UDP address.
func vpnEnvMaker(ctx context.Context, conf *visorconfig.V1, dmsgC, dmsgDC *dmsg.Client, tpRemoteAddrs func() []string, arUDPAddress func() string) launcher.EnvMaker {
	return func() ([]string, error) {
		var envCfg vpn.DirectRoutesEnvConfig

		if conf.Dmsg != nil {
			envCfg.DmsgDiscovery = conf.Dmsg.Discovery

			log := conf.MasterLogger().PackageLogger("vpn_env_maker")
			r := netutil.NewRetrier(log, 1*time.Second, 10*time.Second, 0, 1)
			err := r.Do(ctx, func() error {
				sessions := dmsgC.AllSessions()
				if len(sessions) == 0 {
					return errors.New("no dmsg servers found")
				}
				if dmsgDC != nil {
					sessions = append(sessions, dmsgDC.AllSessions()...)
				}
				for _, ses := range sessions {
					if addr, ok := vpnDirectDmsgAddr(ses); ok {
						envCfg.DmsgServers = append(envCfg.DmsgServers, addr)
					}
				}
				return nil
			})

			if err != nil {
				return nil, fmt.Errorf("error getting Dmsg servers: %w", err)
			}
		}

		if conf.Transport != nil {
			envCfg.TPDiscovery = conf.Transport.Discovery
			envCfg.AddressResolver = conf.Transport.AddressResolver
		}
		// A dmsg:// resolver names no IP, but sudph dials its UDP address directly.
		if ip, _, err := vpn.ParseIP(envCfg.AddressResolver); (err != nil || !ip.IsValid()) && arUDPAddress != nil {
			if udp := arUDPAddress(); udp != "" {
				envCfg.AddressResolver = udp
			}
		}

		if conf.Routing != nil {
			envCfg.RF = conf.Routing.RouteFinder
		}

		if conf.STCP != nil && len(conf.STCP.PKTable) != 0 {
			envCfg.STCPTable = conf.STCP.PKTable
		}

		if tpRemoteAddrs != nil {
			envCfg.TPRemoteIPs = tpRemoteAddrs()
		}

		envMap := vpn.AppEnvArgs(envCfg)
		// The vpn-client refuses to start on an absent count, so send one even when every session
		// is skynet-carried.
		if conf.Dmsg != nil {
			envMap[vpn.DmsgAddrsCountEnvKey] = strconv.Itoa(len(envCfg.DmsgServers))
		}

		envs := make([]string, 0, len(envMap))
		for k, v := range envMap {
			envs = append(envs, fmt.Sprintf("%s=%s", k, v))
		}

		return envs, nil
	}
}

// cliRPCStats tracks CLI RPC connection statistics for diagnostics
type cliRPCStats struct {
	mu            sync.Mutex
	activeConns   int32
	totalConns    uint64
	totalErrors   uint64
	lastError     string
	lastErrorTime time.Time
	peakConns     int32
	connSemaphore chan struct{}
	maxConns      int
}

func (s *cliRPCStats) acquire() bool {
	select {
	case s.connSemaphore <- struct{}{}:
		s.mu.Lock()
		s.activeConns++
		if s.activeConns > s.peakConns {
			s.peakConns = s.activeConns
		}
		s.totalConns++
		s.mu.Unlock()
		return true
	default:
		return false
	}
}

func (s *cliRPCStats) release() {
	s.mu.Lock()
	s.activeConns--
	s.mu.Unlock()
	<-s.connSemaphore
}

func (s *cliRPCStats) recordError(err string) {
	s.mu.Lock()
	s.totalErrors++
	s.lastError = err
	s.lastErrorTime = time.Now()
	s.mu.Unlock()
}

func (s *cliRPCStats) snapshot() (active int32, total uint64, errors uint64, peak int32, lastErr string, lastErrTime time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeConns, s.totalConns, s.totalErrors, s.peakConns, s.lastError, s.lastErrorTime
}

// visorPingAdapter wraps a Visor as rpcgrpc.VisorAPI. It is shared by both PingServers,
// so its counters cover both transports.
type visorPingAdapter struct {
	v *Visor
}

// IncGroupStreamSend implements rpcgrpc.VisorAPI. It counts successful data sends for
// GroupInfo.StreamSendCount, not Subscribed sentinels.
func (a *visorPingAdapter) IncGroupStreamSend() {
	a.v.groupStreamSendCounter.Add(1)
}

func (a *visorPingAdapter) DialPing(conf rpcgrpc.PingConf) error {
	// Convert rpcgrpc.RouteHopInfo to RouteHopInfo
	var forwardHops, reverseHops []visorapi.RouteHopInfo
	for _, h := range conf.ForwardHops {
		forwardHops = append(forwardHops, visorapi.RouteHopInfo{
			TpID:   h.TpID,
			From:   h.From,
			To:     h.To,
			TpType: h.TpType,
		})
	}
	for _, h := range conf.ReverseHops {
		reverseHops = append(reverseHops, visorapi.RouteHopInfo{
			TpID:   h.TpID,
			From:   h.From,
			To:     h.To,
			TpType: h.TpType,
		})
	}
	return a.v.DialPing(visorapi.PingConfig{
		PK:           conf.PK,
		Tries:        conf.Tries,
		PcktSize:     conf.PcktSize,
		LocalRoute:   conf.LocalRoute,
		TransportID:  conf.TransportID,
		ForwardHops:  forwardHops,
		ReverseHops:  reverseHops,
		RouteIndex:   conf.RouteIndex,
		MinHops:      conf.MinHops,
		SetupTimeout: time.Duration(conf.SetupTimeoutNs),
	})
}

func (a *visorPingAdapter) PingOnce(conf rpcgrpc.PingConf) (time.Duration, error) {
	return a.v.PingOnce(visorapi.PingConfig{
		PK:         conf.PK,
		Tries:      conf.Tries,
		PcktSize:   conf.PcktSize,
		LocalRoute: conf.LocalRoute,
		RouteIndex: conf.RouteIndex,
		MinHops:    conf.MinHops,
		Timeout:    conf.Timeout,
	})
}

func (a *visorPingAdapter) StopPing(pk cipher.PubKey) error {
	return a.v.StopPing(pk)
}

// StopPingRoute converts the rpcgrpc PingRouteRef to the visor one, which keeps rpcgrpc
// free of pkg/visor imports.
func (a *visorPingAdapter) StopPingRoute(ref rpcgrpc.PingRouteRef) error {
	return a.v.StopPingRoute(PingRouteRef{PK: ref.PK, Index: ref.Index})
}

func (a *visorPingAdapter) GetPingRoute(pk cipher.PubKey) []cipher.PubKey {
	return a.v.GetPingRoute(pk)
}

func (a *visorPingAdapter) GetPingRouteDetails(pk cipher.PubKey) []rpcgrpc.RouteHopInfo {
	return convertHopInfos(a.v.GetPingRouteDetails(pk))
}

// GetPingRouteDetailsAt is the per-route variant used by mux-bw.
// See StopPingRoute for the type conversion.
func (a *visorPingAdapter) GetPingRouteDetailsAt(ref rpcgrpc.PingRouteRef) []rpcgrpc.RouteHopInfo {
	return convertHopInfos(a.v.GetPingRouteDetailsAt(PingRouteRef{PK: ref.PK, Index: ref.Index}))
}

// convertHopInfos is the router.RouteHopInfo → rpcgrpc.RouteHopInfo
// projection shared by the two GetPingRouteDetails* paths.
func convertHopInfos(details []router.RouteHopInfo) []rpcgrpc.RouteHopInfo {
	if details == nil {
		return nil
	}
	out := make([]rpcgrpc.RouteHopInfo, len(details))
	for i, d := range details {
		out[i] = rpcgrpc.RouteHopInfo{
			TpID:   d.TpID,
			From:   d.From,
			To:     d.To,
			TpType: d.TpType,
		}
	}
	return out
}

func (a *visorPingAdapter) GetLastRouteCalcTime() time.Duration {
	return a.v.GetLastRouteCalcTime()
}

func (a *visorPingAdapter) DialDmsgPing(pk cipher.PubKey) error {
	return a.v.DialDmsgPing(pk)
}

func (a *visorPingAdapter) DmsgPingOnce(conf rpcgrpc.PingConf) (time.Duration, error) {
	return a.v.DmsgPingOnce(visorapi.PingConfig{
		PK:       conf.PK,
		Tries:    conf.Tries,
		PcktSize: conf.PcktSize,
	})
}

func (a *visorPingAdapter) PingOnceWithEcho(conf rpcgrpc.PingConf, echoFull bool) (bytesSent, bytesReceived uint64, latency time.Duration, err error) {
	return a.v.PingOnceWithEcho(visorapi.PingConfig{
		PK:         conf.PK,
		Tries:      conf.Tries,
		PcktSize:   conf.PcktSize,
		LocalRoute: conf.LocalRoute,
		RouteIndex: conf.RouteIndex,
		MinHops:    conf.MinHops,
	}, echoFull)
}

func (a *visorPingAdapter) DmsgPingOnceWithEcho(conf rpcgrpc.PingConf, echoFull bool) (bytesSent, bytesReceived uint64, latency time.Duration, err error) {
	return a.v.DmsgPingOnceWithEcho(visorapi.PingConfig{
		PK:       conf.PK,
		Tries:    conf.Tries,
		PcktSize: conf.PcktSize,
	}, echoFull)
}

func (a *visorPingAdapter) StopDmsgPing(pk cipher.PubKey) error {
	return a.v.StopDmsgPing(pk)
}

func (a *visorPingAdapter) DialDmsgPingViaServer(pk cipher.PubKey, serverPK cipher.PubKey) error {
	return a.v.DialDmsgPingViaServer(pk, serverPK)
}

func (a *visorPingAdapter) GetDmsgPingServerPK(pk cipher.PubKey) (cipher.PubKey, error) {
	return a.v.GetDmsgPingServerPK(pk)
}

func (a *visorPingAdapter) GetRemoteDmsgServers(pk cipher.PubKey) ([]cipher.PubKey, error) {
	return a.v.GetRemoteDmsgServers(pk)
}

func (a *visorPingAdapter) SubscribeLogs(f logging.Filter, capacity int) (<-chan *logging.Entry, func() uint64) {
	return a.v.SubscribeLogs(f, capacity)
}

// SubscribeGroupMessages forwards the group inbox to an rpcgrpc channel, which closes
// after cancel unsubscribes.
func (a *visorPingAdapter) SubscribeGroupMessages(capacity int) (<-chan rpcgrpc.GroupMessageData, func() uint64) {
	src, cancel := a.v.SubscribeGroupMessages(capacity)
	if src == nil {
		return nil, cancel
	}
	out := make(chan rpcgrpc.GroupMessageData, capacity)
	go func() {
		defer close(out)
		for m := range src {
			out <- rpcgrpc.GroupMessageData{
				TimestampNs: m.TS.UnixNano(),
				GroupID:     m.GroupID,
				SenderPK:    m.SenderPK.Hex(),
				Body:        m.Text,
			}
		}
	}()
	return out, cancel
}

// SnapshotGroupMessagesAfterNs adapts Visor.SnapshotGroupMessagesAfter to rpcgrpc types.
// It is empty when grouping is not initialized.
func (a *visorPingAdapter) SnapshotGroupMessagesAfterNs(sinceNs int64) []rpcgrpc.GroupMessageData {
	since := time.Unix(0, sinceNs)
	src := a.v.SnapshotGroupMessagesAfter(since)
	if len(src) == 0 {
		return nil
	}
	out := make([]rpcgrpc.GroupMessageData, 0, len(src))
	for _, m := range src {
		out = append(out, rpcgrpc.GroupMessageData{
			TimestampNs: m.TS.UnixNano(),
			GroupID:     m.GroupID,
			SenderPK:    m.SenderPK.Hex(),
			Body:        m.Text,
		})
	}
	return out
}

// SnapshotGroupHistoryAfterNs adapts Visor.SnapshotGroupHistoryAfter. Nil means no
// history backfill, so the handler uses the inbox only.
func (a *visorPingAdapter) SnapshotGroupHistoryAfterNs(groupID string, sinceNs int64) []rpcgrpc.GroupMessageData {
	since := time.Unix(0, sinceNs)
	src := a.v.SnapshotGroupHistoryAfter(groupID, since)
	if len(src) == 0 {
		return nil
	}
	out := make([]rpcgrpc.GroupMessageData, 0, len(src))
	for _, m := range src {
		out = append(out, rpcgrpc.GroupMessageData{
			TimestampNs: m.TS.UnixNano(),
			GroupID:     m.GroupID,
			SenderPK:    m.SenderPK.Hex(),
			Body:        m.Text,
		})
	}
	return out
}

func (a *visorPingAdapter) LocalPK() cipher.PubKey {
	return a.v.LocalPK()
}

func (a *visorPingAdapter) FetchAllTransportEntries(ctx context.Context) ([]*transport.Entry, error) {
	return a.v.FetchAllTransportEntries(ctx)
}

func (a *visorPingAdapter) GetTransportLatencyByRemotePK(remotePK cipher.PubKey) float64 {
	return a.v.GetTransportLatencyByRemotePK(remotePK)
}

// RouteGroupMuxInfo copies the visor's mux info into rpcgrpc types for
// StreamRouteGroupMuxInfo.
func (a *visorPingAdapter) RouteGroupMuxInfo(appName string) ([]rpcgrpc.RouteGroupMuxInfoData, error) {
	infos, err := a.v.RouteGroupMuxInfo(appName)
	if err != nil {
		return nil, err
	}
	out := make([]rpcgrpc.RouteGroupMuxInfoData, 0, len(infos))
	for _, info := range infos {
		g := rpcgrpc.RouteGroupMuxInfoData{
			MuxEnabled:  info.MuxEnabled,
			SACKEnabled: info.SACKEnabled,
			Legs:        make([]rpcgrpc.RouteGroupMuxLegData, 0, len(info.Legs)),
		}
		for _, leg := range info.Legs {
			g.Legs = append(g.Legs, rpcgrpc.RouteGroupMuxLegData{
				Index:       leg.Index,
				TransportID: leg.TransportID,
				TpType:      leg.TpType,
				RemotePK:    leg.RemotePK,
				LatencyMS:   leg.LatencyMS,
				SentBytes:   leg.SentBytes,
				SentPackets: leg.SentPackets,
				RecvBytes:   leg.RecvBytes,
				RecvPackets: leg.RecvPackets,
				Retransmits: leg.Retransmits,
				Alive:       leg.Alive,
				Standby:     leg.Standby,
			})
		}
		out = append(out, g)
	}
	return out, nil
}

func (a *visorPingAdapter) DialDmsgRPC(pk cipher.PubKey) (net.Conn, error) {
	return a.v.DialDmsgRPC(pk)
}

func initCLI(ctx context.Context, v *Visor, log *logging.Logger) error {
	// An empty cli_addr disables only the local TCP surface. The dmsg and transport RPC
	// surfaces must still come up, so do not return early.
	cliLocal := v.conf.CLIAddr != ""
	if !cliLocal {
		v.log.Debug("'cli_addr' is not configured; local RPC disabled (dmsg/transport RPC surfaces unaffected)")
	}

	// pingAdapter and grpcLog also feed the dmsg gRPC server rebuilt on Resume, so they are
	// outside the once-only guard.
	pingAdapter := &visorPingAdapter{v: v}
	grpcLog := v.MasterLogger().PackageLogger("cli_grpc")

	// The local RPC surface is set up once and survives Suspend, so Resume can be called.
	// Only the dmsg and transport surfaces are rebuilt.
	var cliL net.Listener
	var rpcS *nrpc.Server
	var grpcServer *grpc.Server
	if cliLocal && !v.cliLocalUp {
		var err error
		cliL, err = vnet.Listen("tcp", v.conf.CLIAddr)
		if err != nil {
			return err
		}
		v.pushCloseStack("cli.listener", cliL.Close)

		// The dmsg bridge shares CLIAddr through cmux, see pkg/visor/dmsg_bridge.go.

		rpcS, err = newFullRPCServer(v, "CLI")
		if err != nil {
			return fmt.Errorf("failed to start rpc server for cli: %w", err)
		}

		// Create gRPC server for streaming operations
		grpcServer = grpc.NewServer()
		rpcgrpc.RegisterPingServiceServer(grpcServer, rpcgrpc.NewPingServer(pingAdapter, grpcLog))

		v.pushCloseStack("cli.grpc", func() error {
			grpcServer.GracefulStop()
			return nil
		})
	}

	// Start gRPC server on DMSG for remote access (gotop, stats, etc.)
	// Access is restricted to hypervisor PKs and dmsgpty whitelist PKs.
	if v.dmsgC != nil {
		dmsgGRPCLog := v.MasterLogger().PackageLogger("dmsg_grpc")
		dmsgGRPCServer := grpc.NewServer()
		dmsgPingServer := rpcgrpc.NewPingServer(pingAdapter, dmsgGRPCLog)
		rpcgrpc.RegisterPingServiceServer(dmsgGRPCServer, dmsgPingServer)

		// Build authorized PK set: hypervisor PKs + dmsgpty whitelist
		authorizedPKs := make(map[cipher.PubKey]bool)
		for _, pk := range v.conf.Hypervisors {
			authorizedPKs[pk] = true
		}
		if v.conf.Pty != nil {
			for _, pk := range v.conf.Pty.Whitelist {
				authorizedPKs[pk] = true
			}
		}

		if len(authorizedPKs) == 0 {
			dmsgGRPCLog.Info("No hypervisor PKs or dmsgpty whitelist configured; DMSG gRPC server disabled")
		} else if dmsgGRPCL, err := v.dmsgC.Listen(skyenv.DmsgGRPCPort); err != nil {
			log.WithError(err).Warn("Failed to listen on DMSG gRPC port")
		} else {
			// Wrap listener with access control
			authL := &authorizedDmsgListener{
				Listener:  dmsgGRPCL,
				whitelist: v.managerWhitelist(),
				sessions:  &v.peerSessions,
				log:       dmsgGRPCLog,
			}

			v.pushCloseStack("dmsg.grpc.listener", dmsgGRPCL.Close)
			v.pushCloseStack("dmsg.grpc.server", func() error {
				dmsgGRPCServer.GracefulStop()
				return nil
			})

			go func() {
				dmsgGRPCLog.Infof("DMSG gRPC server listening on port %d (%d authorized PKs)", skyenv.DmsgGRPCPort, len(authorizedPKs))
				if err := dmsgGRPCServer.Serve(authL); err != nil {
					if !errors.Is(err, net.ErrClosed) &&
						!strings.Contains(err.Error(), "closed") {
						dmsgGRPCLog.WithError(err).Error("DMSG gRPC server error")
					}
				}
			}()

			// Skynet mirror of the gRPC server, with the same whitelist.
			goServeSkynetMirror(ctx, v.conf.PK, skyenv.DmsgGRPCPort, "dmsg_grpc", dmsgGRPCLog,
				func(skyLis net.Listener) {
					authSky := &authorizedDmsgListener{
						Listener:  skyLis,
						whitelist: v.managerWhitelist(),
						sessions:  &v.peerSessions,
						log:       dmsgGRPCLog,
					}
					if err := dmsgGRPCServer.Serve(authSky); err != nil &&
						!errors.Is(err, net.ErrClosed) &&
						!strings.Contains(err.Error(), "closed") {
						dmsgGRPCLog.WithError(err).Debug("Skynet gRPC server exited")
					}
				})
		}
	}

	// Visor RPC over transports (VisorRPCPacket). The mux serves outbound calls and accepts
	// from whitelisted peers.
	if v.tpM != nil {
		tpRPCLog := v.MasterLogger().PackageLogger("transport_rpc")
		// One VStreamMux handles all inbound and outbound VisorRPCPacket frames. TransportRPCCall
		// must share it, as the manager routes to only one handler.
		v.transportRPCMux = transport.NewVStreamMux(v.tpM, routing.VisorRPCPacket, tpRPCLog)
		v.tpM.SetVisorRPCHandler(v.transportRPCMux.HandlePacket)
		v.pushCloseStack("transport_rpc.mux", v.transportRPCMux.Close)

		whitelistPKs := append([]cipher.PubKey{}, v.conf.Hypervisors...)
		if v.conf.Pty != nil {
			whitelistPKs = append(whitelistPKs, v.conf.Pty.Whitelist...)
		}
		// Always serve. The whitelist is checked per stream, so runtime approval needs no
		// restart, and refused peers are recorded as pending.
		tpRPCS, tpRPCErr := newRPCServer(v, "TransportRPC")
		if tpRPCErr != nil {
			log.WithError(tpRPCErr).Warn("Failed to create transport RPC server")
		} else {
			tpRPCSrv := NewTransportRPCServer(tpRPCLog, tpRPCS, v.managerWhitelist(), v.transportRPCMux)
			tpRPCSrv.sessions = &v.peerSessions
			tpRPCSrv.SetRejectedHook(func(pk cipher.PubKey) { v.notePendingHypervisor(pk, "rpc") })
			v.pushCloseStack("transport_rpc.server", tpRPCSrv.Close)
			go tpRPCSrv.Serve()
			tpRPCLog.WithField("whitelist_pks", len(whitelistPKs)).
				Info("Transport RPC server started (VisorRPCPacket on route ID 0)")
		}
	}

	// net/rpc over dmsg and skynet on DmsgVisorRPCPort, gated on hypervisor PKs and the
	// dmsgpty whitelist.
	if v.dmsgC != nil {
		dmsgRPCLog := v.MasterLogger().PackageLogger("dmsg_visor_rpc")

		authorizedPKs := make(map[cipher.PubKey]bool)
		for _, pk := range v.conf.Hypervisors {
			authorizedPKs[pk] = true
		}
		if v.conf.Pty != nil {
			for _, pk := range v.conf.Pty.Whitelist {
				authorizedPKs[pk] = true
			}
		}

		if len(authorizedPKs) == 0 {
			dmsgRPCLog.Info("No hypervisor PKs or dmsgpty whitelist; dmsg visor-RPC server disabled")
		} else {
			dmsgRPCS, dmsgRPCErr := newRPCServer(v, "DmsgRPC")
			if dmsgRPCErr != nil {
				log.WithError(dmsgRPCErr).Warn("Failed to create dmsg visor-RPC server")
			} else if dmsgRPCL, err := v.dmsgC.Listen(skyenv.DmsgVisorRPCPort); err != nil {
				dmsgRPCLog.WithError(err).Warn("Failed to listen on dmsg visor-RPC port")
			} else {
				authL := &authorizedDmsgListener{
					Listener:  dmsgRPCL,
					whitelist: v.managerWhitelist(),
					sessions:  &v.peerSessions,
					log:       dmsgRPCLog,
				}
				v.pushCloseStack("dmsg.visor_rpc.listener", dmsgRPCL.Close)

				go func() {
					dmsgRPCLog.Infof("Dmsg visor-RPC server listening on port %d (%d authorized PKs)", skyenv.DmsgVisorRPCPort, len(authorizedPKs))
					for {
						conn, err := authL.Accept()
						if err != nil {
							if errors.Is(err, net.ErrClosed) ||
								strings.Contains(err.Error(), "closed") {
								return
							}
							dmsgRPCLog.WithError(err).Debug("dmsg visor-RPC accept error")
							continue
						}
						go func(c net.Conn) {
							defer c.Close() //nolint:errcheck,gosec
							dmsgRPCS.ServeConn(c)
						}(conn)
					}
				}()

				// Skynet mirror of the visor RPC server, with the same whitelist.
				goServeSkynetMirror(ctx, v.conf.PK, skyenv.DmsgVisorRPCPort, "dmsg_visor_rpc", dmsgRPCLog,
					func(skyLis net.Listener) {
						authSky := &authorizedDmsgListener{
							Listener:  skyLis,
							whitelist: v.managerWhitelist(),
							sessions:  &v.peerSessions,
							log:       dmsgRPCLog,
						}
						for {
							conn, err := authSky.Accept()
							if err != nil {
								if errors.Is(err, net.ErrClosed) ||
									strings.Contains(err.Error(), "closed") {
									return
								}
								dmsgRPCLog.WithError(err).Debug("skynet visor-RPC accept error")
								continue
							}
							go func(c net.Conn) {
								defer c.Close() //nolint:errcheck,gosec
								dmsgRPCS.ServeConn(c)
							}(conn)
						}
					})
			}
		}
	}

	// These goroutines drive the local cliL listener, so skip them on Resume and without
	// cli_addr, where cliL, rpcS and grpcServer are nil.
	if cliLocal && !v.cliLocalUp {
		// cmux shares the port between gRPC, the dmsg bridge (magic prefix) and net/rpc.
		mux := cmux.New(cliL)
		grpcL := mux.MatchWithWriters(cmux.HTTP2MatchHeaderFieldSendSettings("content-type", "application/grpc"))
		bridgeL := mux.Match(cmux.PrefixMatcher(bridgeMagic))
		ptyL := mux.Match(cmux.PrefixMatcher(pty.VisorRPCMagic))
		rpcL := mux.Match(cmux.Any()) // All other connections go to standard RPC
		go rpcPtyServe(ctx, v.MasterLogger().PackageLogger("rpc_pty"), ptyL, v)

		// The bridge serves --via dmsg://<pk> and skynet://<pk>, so the CLI uses the visor's
		// identity and whitelist. See rpc_bridge.go.
		bridgeLog := v.MasterLogger().PackageLogger("rpc_bridge")
		go serveRPCBridge(ctx, bridgeLog, bridgeL, v)
		bridgeLog.WithField("addr", v.conf.CLIAddr).
			Info("RPC bridge multiplexed onto CLI RPC port (dmsg + skynet schemes)")

		// Connection limiting and stats for standard RPC
		const maxConcurrentConns = 50
		stats := &cliRPCStats{
			connSemaphore: make(chan struct{}, maxConcurrentConns),
			maxConns:      maxConcurrentConns,
		}

		// Start gRPC server
		go func() {
			grpcLog.Infof("CLI gRPC server listening on %s (multiplexed)", v.conf.CLIAddr)
			if err := grpcServer.Serve(grpcL); err != nil {
				if !errors.Is(err, net.ErrClosed) &&
					!strings.Contains(err.Error(), "mux: listener closed") {
					grpcLog.WithError(err).Error("gRPC server error")
				}
			}
		}()

		// Run standard RPC accept loop with panic recovery, connection limiting, and logging
		go func() {
			rpcLog := v.MasterLogger().PackageLogger("cli_rpc")
			rpcLog.Infof("CLI RPC server listening on %s (max %d concurrent connections, multiplexed)", v.conf.CLIAddr, maxConcurrentConns)

			// Periodic stats logging
			go func() {
				ticker := time.NewTicker(30 * time.Second)
				defer ticker.Stop()
				for range ticker.C {
					active, total, errors, peak, lastErr, lastErrTime := stats.snapshot()
					if total > 0 {
						rpcLog.Debugf("CLI RPC stats: active=%d, total=%d, errors=%d, peak=%d", active, total, errors, peak)
						if lastErr != "" && time.Since(lastErrTime) < time.Minute {
							rpcLog.Debugf("CLI RPC last error (%s ago): %s", time.Since(lastErrTime).Round(time.Second), lastErr)
						}
					}
				}
			}()

			var connID uint64
			for {
				conn, err := rpcL.Accept()
				if err != nil {
					// Check if listener was closed (normal shutdown)
					if errors.Is(err, net.ErrClosed) ||
						strings.Contains(err.Error(), "mux: listener closed") {
						rpcLog.Debug("CLI RPC listener closed")
						return
					}
					stats.recordError(fmt.Sprintf("accept: %v", err))
					rpcLog.WithError(err).Warn("CLI RPC accept error, continuing...")
					continue
				}

				connID++
				thisConnID := connID

				// Try to acquire connection slot
				if !stats.acquire() {
					stats.recordError("connection limit reached")
					active, _, _, _, _, _ := stats.snapshot()
					rpcLog.Warnf("CLI RPC connection limit reached (%d/%d), rejecting connection", active, maxConcurrentConns)
					conn.Close() //nolint:errcheck,gosec
					continue
				}

				rpcLog.Debugf("CLI RPC conn #%d accepted from %s (active: %d)", thisConnID, conn.RemoteAddr(), stats.activeConns)

				// Handle each connection in a goroutine with panic recovery
				go func(c net.Conn, id uint64) {
					startTime := time.Now()
					defer func() {
						if r := recover(); r != nil {
							stats.recordError(fmt.Sprintf("panic: %v", r))
							rpcLog.Errorf("CLI RPC conn #%d panic recovered: %v", id, r)
						}
						c.Close() //nolint:errcheck,gosec
						stats.release()
						rpcLog.Debugf("CLI RPC conn #%d closed after %s (active: %d)", id, time.Since(startTime).Round(time.Millisecond), stats.activeConns)
					}()

					// Set keepalive and a deadline, so a hung RPC does not hold a connection slot forever.
					if tc, ok := c.(*net.TCPConn); ok {
						tc.SetKeepAlive(true)                   //nolint:errcheck,gosec
						tc.SetKeepAlivePeriod(30 * time.Second) //nolint:errcheck,gosec
					}
					c.SetDeadline(time.Now().Add(5 * time.Minute)) //nolint:errcheck,gosec

					rpcS.ServeConn(c)
				}(conn, thisConnID)
			}
		}()

		// Start cmux - this must be called after setting up all listeners
		go func() {
			if err := mux.Serve(); err != nil {
				if !errors.Is(err, net.ErrClosed) &&
					!strings.Contains(err.Error(), "mux: listener closed") {
					v.log.WithError(err).Error("cmux serve error")
				}
			}
		}()

		v.cliLocalUp = true
	}

	return nil
}

func initHypervisors(_ context.Context, v *Visor, _ *logging.Logger) error {

	hvErrs := make(map[cipher.PubKey]chan error, len(v.conf.Hypervisors))
	for _, hv := range v.conf.Hypervisors {
		hvErrs[hv] = make(chan error, 1)
	}

	for hvPK, hvErrs := range hvErrs {
		log := v.MasterLogger().PackageLogger("hypervisor_client").WithField("hypervisor_pk", hvPK)

		addr := dmsg.Addr{PK: hvPK, Port: skyenv.DmsgHypervisorPort}
		rpcS, link, err := newHypervisorRPCServer(v, addr.PK)
		if err != nil {
			err := fmt.Errorf("failed to start RPC server for hypervisor %s: %w", hvPK, err)
			return err
		}

		ctx, cancel := context.WithCancel(context.Background()) //nolint:gosec // cancel is called in pushCloseStack
		wg := new(sync.WaitGroup)
		wg.Add(1)

		go func(hvPK cipher.PubKey, cancel context.CancelFunc, hvErrs chan error) {
			defer wg.Done()
			// Register the cancel so RemoveHypervisor can also remove config-loaded connections.
			defer func() {
				v.initLock.Lock()
				delete(v.connectedHypervisors, hvPK)
				delete(v.hypervisorCancels, hvPK)
				v.initLock.Unlock()
			}()
			v.initLock.Lock()
			v.connectedHypervisors[hvPK] = true
			v.hypervisorCancels[hvPK] = cancel
			v.initLock.Unlock()
			ServeRPCClient(ctx, log, v.tpM, v.dmsgC, rpcS, link, addr, hvErrs)
		}(hvPK, cancel, hvErrs)

		// Probe the hypervisor and make a stcpr or sudph transport in the background. It is on
		// unless transport.hypervisor_autoconnect is false.
		if v.conf.Transport == nil || v.conf.Transport.HypervisorAutoconnect == nil || *v.conf.Transport.HypervisorAutoconnect {
			go v.autoUpgradeHypervisorTransport(ctx,
				hvPK,
				v.MasterLogger().PackageLogger("hypervisor_transport").WithField("hypervisor_pk", hvPK),
			)
		}

		v.pushCloseStack("hypervisor."+hvPK.String()[:shortHashLen], func() error {
			cancel()
			wg.Wait()
			return nil
		})

		// Auto-discover LAN DMSG server from this hypervisor
		go v.discoverLANDmsgServer() //nolint:gosec
	}

	return nil
}

func initHypervisor(ctx context.Context, v *Visor, log *logging.Logger) error {
	if v.conf.Hypervisor == nil {
		v.log.Debug("hypervisor config not present, skipping")
		return nil
	}

	conf := *v.conf.Hypervisor
	conf.PK = v.conf.PK
	conf.SK = v.conf.SK
	conf.DmsgDiscovery = v.conf.Dmsg.Discovery

	// The dmsg client feeds remote-visor RPC ingest. Mobile passes nil unless
	// hypervisor.dmsg_ingest is set.
	hv, err := NewHypervisor(conf, v, v.hypervisorIngestClient(&conf))
	if err != nil {
		return fmt.Errorf("failed to start hypervisor: %w", err)
	}

	// Store instance on visor for runtime enable/disable via RPC
	v.hvInstance = hv

	// Start LAN DMSG server if configured
	if conf.LANDmsgServer != nil && conf.LANDmsgServer.Enable {
		lanServer, err := startLANDmsgServer(conf.LANDmsgServer, v.conf, v.MasterLogger())
		if err != nil {
			v.log.WithError(err).Warn("Failed to start LAN DMSG server")
		} else {
			hv.lanDmsg = lanServer
			v.log.WithField("pk", lanServer.PK).WithField("addr", lanServer.Address).Info("LAN DMSG server started")
			v.pushCloseStack("lan_dmsg_server", func() error {
				return lanServer.Server.Close()
			})

			go func() {
				lanEntry := &dmsgdisc.Entry{
					Static: lanServer.PK,
					Server: &dmsgdisc.Server{
						Address:           lanServer.Address,
						AvailableSessions: 100,
					},
				}
				if err := v.dmsgC.EnsureSession(ctx, lanEntry); err != nil {
					v.log.WithError(err).Warn("Failed to connect hypervisor DMSG client to LAN server")
				} else {
					v.log.Info("Hypervisor DMSG client connected to LAN DMSG server")
				}
			}()
		}
	}

	// Needed for modern browsers (correct MIME type for JavaScript).
	if err := mime.AddExtensionType(".js", "application/javascript"); err != nil {
		log.WithError(err).Warn("Unable to register js mime type")
	}

	// Pushed before Enable so a Close during startup still stops the UI.
	v.pushCloseStack("hypervisor", hv.Close)

	// Enable the hypervisor if configured to auto-start
	if conf.Enable {
		if err := hv.Enable(ctx); err != nil {
			return fmt.Errorf("failed to enable hypervisor: %w", err)
		}
	} else {
		v.log.Info("Hypervisor configured but not enabled (use 'skywire cli visor hv enable' to start)")
	}

	return nil
}

// authorizedDmsgListener rejects conns from PKs not in authorizedPKs. It wraps both the
// dmsg and skynet listeners.
type authorizedDmsgListener struct {
	net.Listener
	whitelist pty.Whitelist
	sessions  *pty.PeerSessions
	log       *logging.Logger
}

func (l *authorizedDmsgListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}

		pk, ok := remotePK(conn.RemoteAddr())
		if !ok {
			// Fall back to the dmsg-specific RawRemoteAddr() for older
			// listener types that don't surface PK via RemoteAddr.
			type dmsgAddrProvider interface {
				RawRemoteAddr() dmsg.Addr
			}
			if stream, dmsgOK := conn.(dmsgAddrProvider); dmsgOK {
				pk = stream.RawRemoteAddr().PK
				ok = true
			}
		}
		if !ok {
			l.log.Warn("Rejected gRPC connection: unable to determine remote PK")
			conn.Close() //nolint:errcheck,gosec
			continue
		}
		tracked := &peerSessionConn{Conn: conn}
		tracked.forget = l.sessions.Add(pk, func() { _ = conn.Close() }) //nolint:errcheck
		if ok, err := l.whitelist.Get(pk); err != nil || !ok {
			tracked.forget()
			l.log.WithField("remote_pk", pk).Warn("Rejected unauthorized gRPC connection")
			conn.Close() //nolint:errcheck,gosec
			continue
		}
		l.log.WithField("remote_pk", pk).Debug("Accepted authorized gRPC connection")
		return tracked, nil
	}
}

// proxyVerifyTLSAddr is an address, not a name, so the probe also covers an
// exit that only relays connections it resolved itself.
const proxyVerifyTLSAddr = "1.1.1.1:443"

// tlsThroughExit completes a TLS handshake with addr through d. It proves the
// exit relays both ways on 443; the certificate is not what is being tested.
func tlsThroughExit(d proxy.Dialer, addr string) error {
	conn, err := d.Dial("tcp", addr)
	if err != nil {
		return fmt.Errorf("connect %s: %w", addr, err)
	}
	defer conn.Close()                                                                                            //nolint:errcheck
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))                                                        //nolint:errcheck
	host, _, _ := net.SplitHostPort(addr)                                                                         //nolint:errcheck
	tc := tls.Client(conn, &tls.Config{ServerName: host, InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}) //nolint:gosec
	if err := tc.Handshake(); err != nil {
		return fmt.Errorf("tls to %s: %w", addr, err)
	}
	return nil
}
