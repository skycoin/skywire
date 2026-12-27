// Package visor pkg/visor/api_network.go c3-vis-core
// api_network.go contains network connection, port forwarding, and module reinitialization API methods.
package visor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/0magnet/bottle/vnet"
	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skynet"
	types "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/visor/accesslog"
	"github.com/skycoin/skywire/pkg/visor/logserver"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// buildReverseProxy proxies to a local app. preserveHost keeps Host for vhost backends, and
// Origin is rewritten only for WebSocket upgrades.
func buildReverseProxy(log *logging.Logger, target *url.URL, preserveHost bool) *httputil.ReverseProxy {
	proxy := &httputil.ReverseProxy{
		Transport: localTransport,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			// SetURL clears Out.Host, so set it in both branches.
			if preserveHost {
				r.Out.Host = r.In.Host
			} else {
				r.Out.Host = target.Host
			}
			// Rewrite Origin only for WebSocket upgrades (#2377). Plain HTTP backends need the real
			// Origin or they answer 403 or wrong CORS.
			if r.In.Header.Get("Origin") != "" && strings.EqualFold(r.In.Header.Get("Upgrade"), "websocket") {
				r.Out.Header.Set("Origin", target.Scheme+"://"+target.Host)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.WithError(err).
				WithField("path", r.URL.Path).
				WithField("upgrade", r.Header.Get("Upgrade")).
				Warn("port-80 reverse proxy: backend error")
			w.WriteHeader(http.StatusBadGateway)
		},
	}
	return proxy
}

// stampSkywireIdentity strips client X-Skywire-* headers and sets verified ones. The backend
// must be loopback only (docs/guides/skynet-website-auth.md).
func stampSkywireIdentity(out *http.Request, pk cipher.PubKey, havePK bool, transport string) {
	out.Header.Del("X-Skywire-Remote-PK")
	out.Header.Del("X-Skywire-Transport")
	if havePK {
		out.Header.Set("X-Skywire-Remote-PK", pk.Hex())
	}
	out.Header.Set("X-Skywire-Transport", transport)
}

func (v *Visor) servePKInjectedForward(conn net.Conn, target string, pk cipher.PubKey, havePK, preserveHost bool, visit accesslog.Visit) {
	u := &url.URL{Scheme: "http", Host: target}
	rp := buildReverseProxy(v.log, u, preserveHost)
	base := rp.Rewrite
	rp.Rewrite = func(r *httputil.ProxyRequest) {
		base(r)
		stampSkywireIdentity(r.Out, pk, havePK, visit.Transport)
	}
	// Serve HTTP on this one conn. ConnState closes the listener so Serve returns.
	lis := newSingleConnListener(conn)
	srv := &http.Server{
		ErrorLog:          logging.NewStdLogger(v.log),
		Handler:           v.forwardAccess.RequestHandler(visit, rp),
		ReadHeaderTimeout: 30 * time.Second,
		ConnState: func(_ net.Conn, s http.ConnState) {
			if s == http.StateClosed || s == http.StateHijacked {
				_ = lis.Close() //nolint:errcheck
			}
		},
	}
	_ = srv.Serve(lis) //nolint:errcheck
}

// refreshWebsiteHandler reapplies the logserver website handler at startup and on port 80
// changes, preferring rewards UI over a forwarded port.
func (v *Visor) refreshWebsiteHandler(log *logging.Logger) {
	v.initLock.RLock()
	lsAPI := v.logServer.api
	v.initLock.RUnlock()
	if lsAPI == nil {
		return // logserver not yet constructed
	}
	lsAPI.SetVhosts(v.vhostSites(log))
	lsAPI.SetWebsiteSites(nil)
	fp80 := v.forwardedPorts.Get(int(visorconfig.DmsgHTTPPort))
	lsAPI.SetSitesHidden(fp80 != nil && fp80.HideSites)

	// Rewards UI wins when configured — it's a global on/off switch.
	if rw := v.conf.Rewards; rw != nil && rw.Enable {
		if h := rewardsUIHandler(log, rw); h != nil {
			log.Info("Mounting reward system UI on port 80")
			lsAPI.SetWebsiteHandler(h)
			return
		}
	}

	// The logserver owns port 80, so forwarding it uses the reverse proxy, with local_port as
	// the target if proxy_addr is unset.
	if fp := v.forwardedPorts.Get(int(visorconfig.DmsgHTTPPort)); fp != nil {
		addr := fp.ProxyAddr
		if addr == "" && fp.LocalPort > 0 {
			addr = fmt.Sprintf("127.0.0.1:%d", fp.LocalPort)
			log.WithField("local_port", fp.LocalPort).
				Info("Port 80 has --local-port but no --proxy-addr; using localhost:LocalPort as reverse-proxy target")
		}
		if addr != "" {
			target, err := url.Parse("http://" + addr)
			if err != nil {
				log.WithError(err).Warn("Invalid forwarded port target; clearing website handler")
				lsAPI.SetWebsiteHandler(nil)
				return
			}
			log.WithField("addr", addr).
				WithField("preserve_host", fp.PreserveHost).
				Info("Reverse-proxying custom website (port 80)")
			lsAPI.SetWebsiteHandler(buildReverseProxy(log, target, fp.PreserveHost))
			// The website takes every name no vhost has, as a "*" vhost would.
			lsAPI.SetWebsiteSites(v.localSiteList(fp.PreserveHost, target.Hostname(), log))
			return
		}
	}

	// Default: clear the handler so the built-in landing page shows.
	lsAPI.SetWebsiteHandler(nil)
}

// ConnectRawTCP implements API, forwarding a local TCP port over "skynet" (default) or
// "dmsg". shared opens the port to the local network. It returns the ID for DisconnectRawTCP.
func (v *Visor) ConnectRawTCP(network string, remotePK cipher.PubKey, remotePort, localPort int, shared bool) (uuid.UUID, error) {
	if !isPortAvailable(v.log, localPort) {
		return uuid.UUID{}, fmt.Errorf(":%v local port already in use", localPort)
	}

	if network == "" {
		network = "skynet"
	}
	dial, err := v.rawTCPDialer(network, remotePK, remotePort)
	if err != nil {
		return uuid.UUID{}, err
	}
	// The first dial checks the remote accepts the port before the listener opens.
	first, err := dial()
	if err != nil {
		return uuid.UUID{}, err
	}
	forwardConn, err := appnet.NewRawTCPForwardConn(v.log, network, first, dial, remotePort, localPort, shared)
	if err != nil {
		_ = first.Close() //nolint:errcheck
		return uuid.UUID{}, err
	}
	forwardConn.Serve()
	saved := rawTCPForward{Network: network, RemotePK: remotePK, RemotePort: remotePort, LocalPort: localPort, LocalOnly: !shared}
	if err := v.rawTCPForwards.add(saved); err != nil {
		v.log.WithError(err).Warn("Failed to save the forward, it will be gone after a restart")
	}
	return forwardConn.ID, nil
}

// rawTCPDialer opens connections to remotePort of remotePK over network.
func (v *Visor) rawTCPDialer(network string, remotePK cipher.PubKey, remotePort int) (appnet.RawTCPForwardDialFunc, error) {
	switch network {
	case "skynet":
		return func() (net.Conn, error) { return v.rawTCPSkynetDial(remotePK, remotePort) }, nil
	case "dmsg":
		if remotePort < 1 || remotePort > 65535 {
			return nil, fmt.Errorf("invalid remote dmsg port %d", remotePort)
		}
		return func() (net.Conn, error) { return v.rawTCPDmsgDial(remotePK, uint16(remotePort)) }, nil //nolint:gosec // checked above
	default:
		return nil, fmt.Errorf("unsupported network %q (expected \"skynet\" or \"dmsg\")", network)
	}
}

// rawTCPSkynetDial dials the remote sky-forwarding server and runs the port
// handshake, returning a conn that carries one forwarded TCP session.
func (v *Visor) rawTCPSkynetDial(remotePK cipher.PubKey, remotePort int) (net.Conn, error) {
	connApp := appnet.Addr{
		Net:    appnet.TypeSkynet,
		PubKey: remotePK,
		Port:   routing.Port(skyenv.SkyForwardingServerPort),
	}
	conn, err := appnet.Dial(connApp)
	if err != nil {
		return nil, err
	}
	// Close the dialed skynet conn (a full route group) on ANY early-return
	// below, including the routine server-reject reply.
	cleanup := conn
	defer func() {
		if cleanup != nil {
			_ = cleanup.Close() //nolint:errcheck
		}
	}()
	remoteConn, err := appnet.WrapConn(conn)
	if err != nil {
		return nil, err
	}
	cleanup = remoteConn // closing the wrapper closes the embedded conn

	// The server sends one ready byte (0x00) before anything else. Unread, it
	// was parsed as the start of the JSON reply and every connect failed.
	if _, err := io.ReadFull(remoteConn, make([]byte, 1)); err != nil {
		return nil, fmt.Errorf("read ready signal: %w", err)
	}

	cMsg := clientMsg{Port: remotePort}
	clientMsgBytes, err := json.Marshal(cMsg)
	if err != nil {
		return nil, err
	}
	if _, err = remoteConn.Write(clientMsgBytes); err != nil {
		return nil, err
	}
	v.log.Debugf("Raw TCP msg sent %s", clientMsgBytes)

	sReply, err := skynet.ServerReplyRead(remoteConn)
	if err != nil {
		return nil, err
	}
	v.log.Debugf("Received: %v", sReply)

	if sReply.Error != nil {
		sErr := *sReply.Error
		v.log.WithError(fmt.Errorf("%s", sErr)).Error("Server closed with error")
		return nil, fmt.Errorf("%s", sErr)
	}
	cleanup = nil
	return remoteConn, nil
}

func (v *Visor) rawTCPDmsgDial(remotePK cipher.PubKey, remotePort uint16) (net.Conn, error) {
	if v.dmsgC == nil {
		return nil, errors.New("dmsg client not available")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	stream, err := v.dmsgC.DialStream(ctx, dmsg.Addr{PK: remotePK, Port: remotePort})
	if err != nil {
		return nil, fmt.Errorf("dial dmsg stream: %w", err)
	}
	return stream, nil
}

// DisconnectRawTCP implements API.
func (v *Visor) DisconnectRawTCP(id uuid.UUID) error {
	forwardConn := appnet.GetRawTCPForwardConn(id)
	if forwardConn == nil {
		return fmt.Errorf("raw TCP forward connection not found: %s", id)
	}
	if err := v.rawTCPForwards.remove(forwardConn.LocalPort); err != nil {
		v.log.WithError(err).Warn("Failed to forget the saved forward, it will be back after a restart")
	}
	return forwardConn.Close()
}

// ListRawTCP implements API.
func (v *Visor) ListRawTCP() (map[uuid.UUID]*appnet.RawTCPForwardConn, error) {
	return appnet.GetAllRawTCPForwardConns(), nil
}

// RegisterTCPPort implements API (legacy — wraps RegisterForwardedPort with skynet-only defaults).
func (v *Visor) RegisterTCPPort(localPort int) error {
	return v.RegisterForwardedPort(visorapi.ForwardedPort{
		Port:          localPort,
		Skynet:        true,
		ShowOnLanding: true,
	})
}

// DeregisterTCPPort implements API.
func (v *Visor) DeregisterTCPPort(localPort int) error {
	fp := v.forwardedPorts.Get(localPort)
	if fp == nil {
		return fmt.Errorf("port :%v not registered", localPort)
	}
	// Stop DMSG listener if running.
	v.stopDmsgForwarder(localPort)
	// Clear faithful-UDP datagram intent so new inbound datagram routes
	// to this port stop building siblings (#2607).
	if fp.UDP && v.router != nil {
		v.router.UnregisterDatagramPort(routing.Port(fp.Port)) //nolint:gosec // port fits routing.Port
	}
	// Remove from both the rich store and legacy allowed map.
	v.allowed.mu.Lock()
	delete(v.allowed.ports, localPort)
	v.allowed.mu.Unlock()
	if err := v.forwardedPorts.Deregister(localPort); err != nil {
		return err
	}
	v.forwardConns.closeRefused(localPort, func(cipher.PubKey) bool { return false })
	v.forwardPeers.forget(localPort)
	if localPort == int(visorconfig.DmsgHTTPPort) {
		v.refreshWebsiteHandler(v.log)
	}
	return nil
}

// ListTCPPorts implements API (legacy — returns port numbers only).
func (v *Visor) ListTCPPorts() ([]int, error) {
	ports := v.forwardedPorts.AllSkynetPorts()
	// Also include legacy allowed ports not yet in forwardedPorts
	v.allowed.mu.RLock()
	for p := range v.allowed.ports {
		found := slices.Contains(ports, p)
		if !found {
			ports = append(ports, p)
		}
	}
	v.allowed.mu.RUnlock()
	return ports, nil
}

// RegisterForwardedPort registers a port with full metadata.
func (v *Visor) RegisterForwardedPort(p visorapi.ForwardedPort) error {
	if err := v.forwardedPorts.Register(p); err != nil {
		return err
	}
	v.forwardedPortApply(p)
	// Mark datagram intent so the router accepts inbound datagram routes to this port (#2607).
	if p.UDP && v.router != nil {
		v.router.RegisterDatagramPort(routing.Port(p.Port)) //nolint:gosec // port fits routing.Port
	}
	return nil
}

// forwardedPortApply makes the live listeners match a stored entry, so a
// network switched off for a port stops reaching it at once.
func (v *Visor) forwardedPortApply(p visorapi.ForwardedPort) {
	defer v.forwardConns.closeRefused(p.Port, func(pk cipher.PubKey) bool { return v.isPeerAllowed(p.Port, pk) })
	v.allowed.mu.Lock()
	if p.Skynet {
		v.allowed.ports[p.Port] = true
	} else {
		delete(v.allowed.ports, p.Port)
	}
	v.allowed.mu.Unlock()
	// The logserver holds port 80 itself, and its entry only sets the website.
	if p.Port == int(visorconfig.DmsgHTTPPort) {
		v.refreshWebsiteHandler(v.log)
		return
	}
	if p.DMSG {
		v.startDmsgForwarder(p.Port)
	} else {
		v.stopDmsgForwarder(p.Port)
	}
}

// UpdateForwardedPort updates metadata for an existing forwarded port.
func (v *Visor) UpdateForwardedPort(p visorapi.ForwardedPort) error {
	if v.forwardedPorts.Get(p.Port) == nil {
		return fmt.Errorf("port %d not registered", p.Port)
	}
	if err := v.forwardedPorts.Register(p); err != nil {
		return err
	}
	v.forwardedPortApply(p)
	return nil
}

// ListForwardedPorts returns all forwarded ports with metadata.
func (v *Visor) ListForwardedPorts() ([]visorapi.ForwardedPort, error) {
	ports := v.forwardedPorts.List()
	for i := range ports {
		ports[i].Peers = v.forwardPeers.list(ports[i].Port)
	}
	return ports, nil
}

// isPeerAllowed reports whether pk may use port, which is open if it has no entry or an
// empty whitelist.
func (v *Visor) isPeerAllowed(port int, pk cipher.PubKey) bool {
	fp := v.forwardedPorts.Get(port)
	if fp == nil || len(fp.Whitelist) == 0 {
		return true
	}
	return slices.Contains(fp.Whitelist, pk)
}

func isPortAvailable(log *logging.Logger, port int) bool {
	timeout := time.Second
	conn, err := net.DialTimeout("tcp", fmt.Sprintf(":%v", port), timeout)
	if err != nil {
		return true
	}
	if conn != nil {
		defer closeConn(log, conn)
		return false
	}
	return true
}

func isPortRegistered(port int, v *Visor) bool {
	ports, err := v.ListTCPPorts()
	if err != nil {
		return false
	}
	return slices.Contains(ports, port)
}

// ReinitiateModule implements API.
func (v *Visor) ReinitiateModule(module string) error {
	ctx := context.Background()
	ctx = context.WithValue(ctx, runtimeErrsKey, v.runtimeErrors)
	switch module {
	case "dmsg":
		return reinitiateDmsg(ctx, v)
	case "stcpr":
		reinitiateStpcr(ctx, v)
		return nil
	default:
		return fmt.Errorf("this module no allowed to reinitiate")
	}
}

func reinitiateStpcr(ctx context.Context, v *Visor) {
	v.tpM.InitClient(ctx, types.STCPR, 0)
}

func reinitiateDmsg(ctx context.Context, v *Visor) error {
	v.log.Info("Starting dmsg reinitialization with new client...")

	if err := shutdownDmsgDependentComponents(v, v.log); err != nil {
		v.log.WithError(err).Warn("Error during dependent components shutdown, continuing...")
	}

	if err := initDmsg(ctx, v, v.log); err != nil {
		return fmt.Errorf("failed to initialize new dmsg client: %w", err)
	}

	if err := initDmsgCtrl(ctx, v, v.log); err != nil {
		return fmt.Errorf("failed to reinitialize dmsg ctrl: %w", err)
	}

	if err := initDmsgTrackers(ctx, v, v.log); err != nil {
		return fmt.Errorf("failed to reinitialize dmsg trackers: %w", err)
	}

	if err := initDmsgHTTPLogServer(ctx, v, v.log); err != nil {
		return fmt.Errorf("failed to reinitialize dmsg http log server: %w", err)
	}

	if err := initDmsgpty(ctx, v, v.log); err != nil {
		return fmt.Errorf("failed to reinitialize dmsgpty: %w", err)
	}

	v.log.Info("Dmsg reinitialization completed successfully with new client")
	return nil
}

func shutdownDmsgDependentComponents(v *Visor, log *logging.Logger) error {
	// Order matters: close dependents first, then dmsg client itself
	components := []string{
		"router.serve", // a.k.a. dmsgpty
		"dmsghttp.logserver",
		"dmsg_tracker_manager",
		"dmsgctrl",
		"dmsg", // Close the dmsg client last, after all dependents
	}

	v.closeMu.Lock()
	defer v.closeMu.Unlock()

	var errs []error
	newCloseStack := make([]closer, 0, len(v.closeStack))

	for _, c := range v.closeStack {
		shouldClose := slices.Contains(components, c.src)

		if shouldClose {
			if err := c.fn(); err != nil {
				log.WithError(err).WithField("component", c.src).Warn("Failed to close component")
				errs = append(errs, err)
			} else {
				log.WithField("component", c.src).Debug("Successfully closed component")
			}
		} else {
			newCloseStack = append(newCloseStack, c)
		}
	}

	v.closeStack = newCloseStack

	v.closeMu.Unlock()
	v.initLock.Lock()
	v.dmsgTracker.ready = make(chan struct{})
	v.dmsgTracker.readyOnce = sync.Once{}
	v.initLock.Unlock()
	v.closeMu.Lock()

	if len(errs) > 0 {
		return fmt.Errorf("encountered %d errors during shutdown", len(errs))
	}
	return nil
}

// startDmsgForwarder forwards a port over both dmsg and skynet to its local target.
func (v *Visor) startDmsgForwarder(port int) {
	if v.dmsgC == nil {
		return
	}

	v.dmsgFwdMu.Lock()
	defer v.dmsgFwdMu.Unlock()

	// Already running for this port.
	if _, ok := v.dmsgFwdListeners[port]; ok {
		return
	}

	lis, err := v.dmsgC.Listen(uint16(port)) //nolint:gosec
	if err != nil {
		v.log.WithError(err).WithField("port", port).Warn("Failed to create DMSG listener for forwarded port")
		return
	}

	// Accept does not watch ctx, so stopping closes both listeners.
	ctx, cancel := context.WithCancel(context.Background())
	mirror := make(chan net.Listener, 1)
	v.dmsgFwdListeners[port] = func() {
		cancel()
		_ = lis.Close() //nolint:errcheck
		select {
		case skyLis := <-mirror:
			_ = skyLis.Close() //nolint:errcheck
		default:
		}
	}

	serveForward := func(lis net.Listener, transport string) {
		defer lis.Close() //nolint:errcheck
		log := v.log.WithField("fwd", port).WithField("transport", transport)
		log.Info("Forwarder started")
		for {
			conn, err := lis.Accept()
			if err != nil {
				select {
				case <-ctx.Done():
					log.Debug("Forwarder stopped")
					return
				default:
				}
				log.WithError(err).Debug("Forwarder accept error")
				return
			}
			if !v.forwardedPorts.DMSGAllowed(port) {
				log.Warn("Rejected: port is not forwarded over dmsg")
				_ = conn.Close() //nolint:errcheck
				continue
			}
			go v.serveForwardConn(conn, port, transport, log)
		}
	}

	go serveForward(lis, "dmsg")

	// The skynet mirror uses the same port, handler and whitelist as dmsg.
	goServeSkynetMirror(ctx, v.conf.PK, uint16(port), "fwd", v.log, //nolint:gosec
		func(skyLis net.Listener) {
			mirror <- skyLis
			// Stopped while binding: the stop saw no mirror to close.
			if ctx.Err() != nil {
				_ = skyLis.Close() //nolint:errcheck
				return
			}
			serveForward(skyLis, "skynet")
		})
}

// stopDmsgForwarder closes the port's dmsg listener and its skynet mirror.
func (v *Visor) stopDmsgForwarder(port int) {
	v.dmsgFwdMu.Lock()
	defer v.dmsgFwdMu.Unlock()
	if cancel, ok := v.dmsgFwdListeners[port]; ok {
		cancel()
		delete(v.dmsgFwdListeners, port)
	}
}

// localDialTimeout bounds a dial to a forwarded local service.
const localDialTimeout = 10 * time.Second

// dialLocal reaches the local service behind a forwarded port: the real
// loopback natively and the page's vnet loopback in a browser visor.
func dialLocal(_ context.Context, network, addr string) (net.Conn, error) {
	return vnet.DialTimeout(network, addr, localDialTimeout)
}

// localTransport is the reverse proxies' transport, dialing through dialLocal.
var localTransport = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = dialLocal
	return t
}()

// vhostSites are the port 80 entry's vhosts as sites the logserver serves by
// Host, each reverse-proxied to its local service as a port 80 forward is.
func (v *Visor) vhostSites(log *logging.Logger) []logserver.Vhost {
	fp := v.forwardedPorts.Get(int(visorconfig.DmsgHTTPPort))
	if fp == nil {
		return nil
	}
	var sites []logserver.Vhost
	for _, vh := range fp.Vhosts {
		if vh.VisorPages && vh.Name != "" && vh.Name != logserver.AnyVhost {
			sites = append(sites, logserver.Vhost{Name: vh.Name, Names: vh.Names(), Whitelist: vh.Whitelist, VisorPages: true})
			continue
		}
		target, err := url.Parse("http://" + vh.ProxyAddr)
		if err != nil || vh.Name == "" || target.Host == "" {
			log.WithField("vhost", vh.Name).WithField("proxy_addr", vh.ProxyAddr).Warn("Skipping an invalid vhost")
			continue
		}
		sites = append(sites, logserver.Vhost{
			Name:      vh.Name,
			Names:     vh.Names(),
			Handler:   buildReverseProxy(log, target, vh.PreserveHost),
			Whitelist: vh.Whitelist,
			Sites:     v.vhostSiteList(vh, target.Hostname(), log),
		})
	}
	if len(sites) > 0 {
		log.WithField("vhosts", len(sites)).Info("Serving vhosts on port 80")
	}
	return sites
}

// forwardCountTimeout bounds the wait for a closed connection's last bytes,
// which only its access line needs.
const forwardCountTimeout = time.Second

// serveForwardConn bridges one caller of a forwarded port to its local target,
// applying the port's whitelist and, when set, the caller-key header.
func (v *Visor) serveForwardConn(conn net.Conn, port int, transport string, log logging.FieldLogger) {
	defer conn.Close() //nolint:errcheck
	// Identify the peer once, for the whitelist and the X-Skywire-Remote-PK header.
	fp := v.forwardedPorts.Get(port)
	if fp == nil {
		log.Warn("Rejected: port is no longer forwarded")
		return
	}
	pk, pkOK := remotePK(conn.RemoteAddr())
	// Before the check, so a whitelist changed in between closes conn.
	defer v.forwardConns.opened(port, pk, conn)()
	visit := accesslog.Visit{Port: port, Peer: accesslog.PeerName(pk, pkOK), Transport: transport}
	// Per-port PK whitelist applies regardless of transport;
	// fail closed if we can't identify the caller.
	if len(fp.Whitelist) > 0 && (!pkOK || !v.isPeerAllowed(port, pk)) {
		v.forwardAccess.Refused(visit)
		return
	}
	if pkOK {
		defer v.forwardPeers.opened(port, pk)()
	}
	if fp.VisorPages {
		v.serveOwnPages(conn, visit)
		return
	}
	if fp.ModelKeyFile != "" {
		v.serveModelKey(conn, fp.ModelKeyFile, pk, pkOK)
		return
	}
	target := fp.DialTarget()
	// HTTP mode stamps the verified caller PK into a header instead of splicing bytes.
	if fp.InjectPK {
		v.servePKInjectedForward(conn, target, pk, pkOK, fp.PreserveHost, visit)
		return
	}
	local, err := dialLocal(context.Background(), "tcp", target)
	if err != nil {
		log.WithError(err).Debug("Failed to dial local port")
		return
	}
	defer local.Close() //nolint:errcheck
	start := time.Now()
	var bytesIn, bytesOut atomic.Int64
	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn, copied *atomic.Int64) {
		buf := make([]byte, 32*1024)
		for {
			n, rErr := src.Read(buf)
			if n > 0 {
				if _, wErr := dst.Write(buf[:n]); wErr != nil {
					break
				}
				copied.Add(int64(n))
			}
			if rErr != nil {
				break
			}
		}
		done <- struct{}{}
	}
	go pipe(local, conn, &bytesIn)
	go pipe(conn, local, &bytesOut)
	<-done
	// Closing both ends the other direction, whose last bytes count too.
	_ = conn.Close()  //nolint:errcheck
	_ = local.Close() //nolint:errcheck
	select {
	case <-done:
	case <-time.After(forwardCountTimeout):
	}
	v.forwardAccess.ConnEnded(visit, bytesIn.Load(), bytesOut.Load(), time.Since(start))
}

// selfDialForwarded serves this visor's own request for a forwarded port in
// process, as its own key, so the resolving proxy reaches it like a visitor.
func (v *Visor) selfDialForwarded(port uint16) (net.Conn, error) {
	fp := v.forwardedPorts.Get(int(port))
	if fp == nil || (!fp.DMSG && !fp.Skynet) {
		return nil, fmt.Errorf("no local service registered on port %d", port)
	}
	clientEnd, serverEnd := net.Pipe()
	log := v.log.WithField("fwd", port).WithField("transport", transportSelf)
	go v.serveForwardConn(&pkAddrConn{Conn: serverEnd, remote: dmsg.Addr{PK: v.conf.PK, Port: port}}, int(port), transportSelf, log)
	return clientEnd, nil
}
