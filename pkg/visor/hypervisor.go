// Package visor pkg/visor/hypervisor.go c3-vis-core
package visor

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"math/rand"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/0magnet/bottle/vnet"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsghttp"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/tpviz"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/visor/usermanager"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

const (
	httpTimeout = 30 * time.Second
)
const (
	statusStop = iota
	statusStart
)

type Conn struct {
	Addr  dmsg.Addr
	SrvPK cipher.PubKey
	API   visorapi.API
	PtyUI *dmsgPtyUI
}
type Hypervisor struct {
	c            visorconfig.HypervisorConfig
	visor        *Visor
	remoteVisors map[cipher.PubKey]Conn // connected remote visors to hypervisor
	dmsgC        *dmsg.Client
	users        *usermanager.UserManager
	mu           *sync.RWMutex
	vsMu         *sync.RWMutex
	selfConn     Conn
	logger       *logging.Logger
	tpvizServer  *tpviz.Server
	lanDmsg      *LANDmsgServer // embedded LAN DMSG server (nil if disabled)

	// links holds goodbyes and call back outcomes, see visorState.
	links linkTable
	// dialBack replaces callBack in tests.
	dialBack func(context.Context, cipher.PubKey) dialBackResult

	// wsMux holds the finished router (as a muxRef) so /ws can replay each
	// frame through the SAME handlers the HTTP surface uses — one API, two
	// transports. Written once at the end of makeMux, read per request.
	wsMux atomic.Value

	// summaryCache holds the most recent successful Summary per
	// remote visor PK so the UI can keep showing version / IP / etc
	// when the visor is briefly unreachable, instead of replacing
	// every field with "-". Cache hits are returned with Online=false
	// and OfflineSince/LastSeenAt set so the UI can dim them and
	// show a "last seen" timestamp. In-memory only — repopulates
	// from the next successful summary after a hypervisor restart.
	summaryCache   map[cipher.PubKey]cachedSummary
	summaryCacheMx sync.RWMutex

	// Runtime state for enable/disable toggle
	httpSrv        *http.Server // nil when the web UI isn't serving
	deskSrv        *http.Server // the desk's own listener (DeskAddr); nil when not serving
	srvCancel      context.CancelFunc
	enabled        bool      // DMSG RPC + managed-visor tracking active
	uiServing      bool      // web UI (HTTP) server active — independent of `enabled`
	tpvizStartOnce sync.Once // tpviz is start-once (its Stop closes a chan that can't be reopened)
	enableMu       sync.Mutex

	// attachedGraph* version the attached-visor transport graph
	// (hypervisor_attached_graph.go): the hash of the last ID set and
	// when it last changed.
	attachedGraphMu   sync.Mutex
	attachedGraphHash [32]byte
	attachedGraphAt   time.Time

	// knownMu guards knownWritten, the bytes of the last known visor file
	// write (hypervisor_known_visors.go).
	knownMu      sync.Mutex
	knownWritten []byte

	// vpnSavedMu guards vpnSaved, the VPN client pages' saved servers and
	// settings, nil until first read (hypervisor_vpn_saved.go).
	vpnSavedMu sync.Mutex
	vpnSaved   *ui2.VPNSaved

	// chat holds the chat tab's profile cache and sent read receipts
	// (hypervisor_handlers_ui2_chat.go).
	chat ui2ChatState

	// skychatRemoteTransport reaches a remote visor's skychat over dmsg
	// (hypervisor_handlers_skychat.go). Tests set it to a fake remote.
	skychatRemoteTransport http.RoundTripper
	skychatRemoteOnce      sync.Once
}

// cachedSummary is one entry in Hypervisor.summaryCache.
type cachedSummary struct {
	sum    *visorapi.Summary
	seenAt time.Time
}

func NewHypervisor(config visorconfig.HypervisorConfig, visor *Visor, dmsgC *dmsg.Client) (*Hypervisor, error) {
	config.Cookies.TLS = config.EnableTLS

	boltUserDB, err := usermanager.NewBoltUserStore(config.DBPath)
	if err != nil {
		return nil, err
	}

	singleUserDB := usermanager.NewSingleUserStore("admin", boltUserDB)

	selfConn := Conn{
		Addr:  dmsg.Addr{PK: config.PK, Port: config.DmsgPort},
		API:   visor,
		PtyUI: nil,
	}
	mLogger := logging.NewMasterLogger()
	if visor != nil {
		mLogger = visor.MasterLogger()
		visor.remoteVisors = make(map[cipher.PubKey]Conn)
	}

	hv := &Hypervisor{
		c:            config,
		visor:        visor,
		remoteVisors: make(map[cipher.PubKey]Conn),
		dmsgC:        dmsgC,
		users:        usermanager.NewUserManager(mLogger, singleUserDB, config.Cookies),
		mu:           new(sync.RWMutex),
		vsMu:         new(sync.RWMutex),
		selfConn:     selfConn,
		logger:       mLogger.PackageLogger("hypervisor"),
		summaryCache: make(map[cipher.PubKey]cachedSummary),
	}
	hv.loadKnownVisors()

	// tpviz is constructed whenever a hypervisor has a local visor — the
	// hvui's network-visualizer tab is always shown in the home top bar, so
	// gating the backend on a config flag just produced 404s on /tp-viz/ for
	// older configs. The TPViz config block still tunes SurveyDir and
	// CacheMaxAge. It is STARTED (and stopped) with the web UI in startUI/
	// stopUI, since it only backs UI routes.
	//
	// The mobile build is the one exception, and it is a build tag rather
	// than the config's TPViz.Enable because that field cannot express the
	// difference: FillDefaults only sets it inside the `DmsgDiscovery == ""`
	// branch, so a config that already names a discovery leaves it false and
	// an absent block is indistinguishable from an explicit false — reading
	// it is what produced those 404s. The phone ships no hvui at all (the
	// embedded assets are empty on this build), so nothing can ever call
	// /tp-viz/, while Start() costs a startup geoip+cache fetch, a ~4m30s
	// SD/DMSG cache refresh over dmsg-HTTP and a 2s websocket broadcast
	// ticker. Every use of hv.tpvizServer is already nil-guarded, including
	// the root /api/* routes it would otherwise mount — none of which the
	// phone app calls (its service-discovery lookups go through
	// /api/svc-fetch, not tpviz's root-mounted /api/services).
	if visor != nil && tpvizEnabled() {
		tpvizCfg := tpviz.DefaultConfig()
		if config.TPViz.SurveyDir != "" {
			tpvizCfg.SurveyDir = config.TPViz.SurveyDir
		}
		if config.TPViz.CacheMaxAge > 0 {
			tpvizCfg.CacheMaxAge = config.TPViz.CacheMaxAge
		}
		hv.tpvizServer = tpviz.NewServer(tpvizCfg)
		adapter := &visorAPIAdapter{v: visor}
		hv.tpvizServer.SetVisorAPI(adapter, visor.conf.PK.Hex())
		// Wire the on-demand CXO subscription manager so /api/services
		// (and future per-feed handlers) can serve from the local SD /
		// DMSG-D subscriber tree. cxoSubMgrAdapter forwards int
		// tab/feed identifiers from tpviz to the typed CXOTab /
		// CXOFeed values used by the manager — values match across
		// both sides by construction.
		hv.tpvizServer.SetCXOSubMgr(&cxoSubMgrAdapter{v: visor})
		// tpviz backs the web UI's network-visualizer tab, so it is
		// started/stopped with the UI (see startUI/stopUI) — and started
		// ASYNC there because Start() synchronously fetches geoip + refreshes
		// its TPD/SD caches over the (prod, HTTP) deployment URLs, which must
		// never block the hypervisor's control plane from coming up.
	}

	return hv, nil
}

// Enable starts the hypervisor: the DMSG-RPC listener + managed-visor tracking
// (the secure, whitelist-gated surface that backs `hv ls`) always, and the web
// UI unless UIDisable is set. The UI can be toggled independently afterward via
// EnableUI/DisableUI without affecting the RPC/tracking.
func (hv *Hypervisor) Enable(ctx context.Context) error {
	hv.enableMu.Lock()
	defer hv.enableMu.Unlock()

	if hv.enabled {
		return nil
	}

	srvCtx, cancel := context.WithCancel(ctx)
	hv.srvCancel = cancel

	// Start DMSG RPC listener for remote visors (waits for DMSG to be ready).
	// This is the source of managed-visor data and is independent of the web UI.
	if hv.dmsgC != nil {
		go func() {
			<-hv.dmsgC.Ready()
			hv.logger.WithField("addr", fmt.Sprintf("%s:%d", hv.c.PK, hv.c.DmsgPort)).
				Info("Serving hypervisor RPC over DMSG")
			if err := hv.ServeRPC(srvCtx, hv.c.DmsgPort); err != nil && !errors.Is(err, dmsg.ErrEntityClosed) {
				hv.logger.WithError(err).Error("Hypervisor DMSG RPC stopped")
			}
		}()
	}

	// The web UI is optional and independent of the RPC/tracking above.
	if !hv.c.UIDisable {
		if err := hv.startUI(); err != nil {
			cancel()
			hv.srvCancel = nil
			return err
		}
	} else {
		hv.logger.Info("Hypervisor web UI disabled (ui_disable); DMSG-RPC + managed-visor tracking + hv ls active")
	}

	hv.enabled = true
	hv.logger.Info("Hypervisor enabled")
	return nil
}

// startUI starts the web UI HTTP server (and tpviz, which backs its
// network-visualizer tab). Caller must hold enableMu. No-op if already serving.
func (hv *Hypervisor) startUI() error {
	if hv.uiServing {
		return nil
	}
	h := hv.HTTPHandler()
	hv.httpSrv = &http.Server{
		Handler:           h,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      10 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
	}
	lis, err := vnet.Listen("tcp", hv.c.HTTPAddr)
	if err != nil {
		hv.httpSrv = nil
		return fmt.Errorf("hypervisor HTTP listen %s: %w", hv.c.HTTPAddr, err)
	}
	// srv is passed in because stopUI clears hv.httpSrv, possibly before this
	// goroutine runs.
	go func(srv *http.Server) {
		hv.logger.Infof("Hypervisor HTTP serving on %s", hv.c.HTTPAddr)
		var srvErr error
		if hv.c.EnableTLS {
			srvErr = srv.ServeTLS(lis, hv.c.TLSCertFile, hv.c.TLSKeyFile)
		} else {
			srvErr = srv.Serve(lis)
		}
		if srvErr != nil && !errors.Is(srvErr, http.ErrServerClosed) {
			hv.logger.WithError(srvErr).Error("Hypervisor HTTP server error")
		}
	}(hv.httpSrv)

	// The desk on its own listener, SAME handler: only the root differs (see
	// uiHandler). Not started when the build has no command module — there is
	// nothing to host a desk out of, and the dashboard on HTTPAddr is the
	// whole web UI then; logUIRoot says so once.
	if _, haveExec := hv.execModule(); haveExec && hv.c.EffectiveDeskAddr() != "" {
		deskAddr := hv.c.EffectiveDeskAddr()
		deskLis, derr := vnet.Listen("tcp", deskAddr)
		if derr != nil {
			hv.logger.WithError(derr).Warnf("Hypervisor desk listen %s failed; the desk is not served", deskAddr)
		} else {
			hv.deskSrv = &http.Server{
				Handler:           deskRootHandler(h),
				ReadTimeout:       5 * time.Second,
				WriteTimeout:      10 * time.Second,
				ReadHeaderTimeout: 5 * time.Second,
			}
			go func(srv *http.Server) {
				hv.logger.Infof("Hypervisor desk serving on %s", deskAddr)
				var serr error
				if hv.c.EnableTLS {
					serr = srv.ServeTLS(deskLis, hv.c.TLSCertFile, hv.c.TLSKeyFile)
				} else {
					serr = srv.Serve(deskLis)
				}
				if serr != nil && !errors.Is(serr, http.ErrServerClosed) {
					hv.logger.WithError(serr).Error("Hypervisor desk server error")
				}
			}(hv.deskSrv)
		}
	}

	// Optionally also serve the SAME handler over dmsg (opt-in DmsgUIPort), so a
	// browser dmsg client (the WASM hypervisor UI) can reach the fleet BY PUBLIC
	// KEY — no exposed HTTP port, end-to-end over dmsg. The handler's own
	// login/CSRF auth applies; the dmsg Noise layer additionally authenticates
	// the caller's PK. Best-effort + additive: a listen failure leaves the local
	// HTTP server serving normally.
	if hv.c.DmsgUIPort != 0 && hv.dmsgC != nil {
		dmsgUILis, derr := hv.dmsgC.Listen(hv.c.DmsgUIPort)
		if derr != nil {
			hv.logger.WithError(derr).Warnf("Hypervisor UI: dmsg listen on port %d failed", hv.c.DmsgUIPort)
		} else {
			dmsgUISrv := &http.Server{
				Handler:           h,
				ReadHeaderTimeout: 5 * time.Second,
			}
			go func() {
				hv.logger.Infof("Hypervisor HTTP also serving over dmsg on port %d", hv.c.DmsgUIPort)
				if derr := dmsgUISrv.Serve(dmsgUILis); derr != nil &&
					!errors.Is(derr, http.ErrServerClosed) && !errors.Is(derr, dmsg.ErrEntityClosed) {
					hv.logger.WithError(derr).Error("Hypervisor dmsg UI server error")
				}
			}()
		}
	}
	// tpviz fetches geoip + prod-HTTP TPD/SD caches synchronously — start async
	// so a slow/closed upstream can't block (see #3181). Start it AT MOST ONCE
	// for the hypervisor's lifetime: tpviz.Stop() closes a channel created in
	// NewServer that Start() doesn't recreate, so a stop+start cycle would panic
	// on a double close. It's a cheap background cache refresher, so leaving it
	// running across UI toggles (and until process exit) is fine.
	if hv.tpvizServer != nil {
		hv.tpvizStartOnce.Do(func() {
			// Give tpviz an HTTP-over-dmsg client so its deployment-discovery
			// fetches (notably /api/services → service-discovery, the source of
			// per-visor country/geo) resolve over dmsg instead of the dead
			// clearnet SD frontend. Without this the SD CXO feed is the only
			// source, and when it's empty the network view loses all country
			// grouping. Mirrors `cli tp viz` / the reward server.
			// The transport context outlives the hypervisor, so the timeout is
			// what bounds a fetch to a dmsg peer that accepts and then stalls.
			if hv.visor != nil && hv.visor.dmsgC != nil {
				hv.tpvizServer.SetDmsgHTTPClient(&http.Client{
					Transport: dmsghttp.MakeHTTPTransport(context.Background(), hv.visor.dmsgC),
					Timeout:   30 * time.Second,
				})
			}
			go hv.tpvizServer.Start()
		})
	}
	hv.uiServing = true
	return nil
}

// stopUI shuts down the web UI HTTP server. Caller must hold enableMu. tpviz is
// deliberately NOT stopped here — it's start-once (its Stop closes a one-shot
// channel) and a cheap background refresher, so it keeps running across UI
// toggles. The HTTP handler is what gates access; with the server down the
// tpviz routes are unreachable regardless.
func (hv *Hypervisor) stopUI() {
	if hv.httpSrv != nil {
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		if err := hv.httpSrv.Shutdown(shutdownCtx); err != nil {
			hv.logger.WithError(err).Warn("Hypervisor HTTP shutdown error")
		}
		hv.httpSrv = nil
	}
	if hv.deskSrv != nil {
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := hv.deskSrv.Shutdown(shutdownCtx); err != nil {
			hv.logger.WithError(err).Warn("Hypervisor desk shutdown error")
		}
		shutdownCancel()
		hv.deskSrv = nil
	}
	hv.uiServing = false
}

// EnableUI starts just the web UI, leaving the DMSG-RPC/tracking untouched.
// Requires the hypervisor to be enabled.
func (hv *Hypervisor) EnableUI() error {
	hv.enableMu.Lock()
	defer hv.enableMu.Unlock()
	if !hv.enabled {
		return fmt.Errorf("hypervisor not enabled; run 'skywire cli visor hv enable' first")
	}
	hv.c.UIDisable = false
	return hv.startUI()
}

// DisableUI stops just the web UI; the DMSG-RPC listener, managed-visor
// tracking, and `hv ls` keep working.
func (hv *Hypervisor) DisableUI() error {
	hv.enableMu.Lock()
	defer hv.enableMu.Unlock()
	hv.c.UIDisable = true
	hv.stopUI()
	return nil
}

// SetAuth turns the web UI's login requirement on or off at runtime.
//
// EnableAuth is read while the router is BUILT, not per request, so setting
// the flag alone changes nothing on a server that is already serving. The
// change takes effect by rebuilding the mux, which is what this does: only the
// HTTP listener is cycled, in the same way EnableUI/DisableUI cycle it. The
// DMSG-RPC listener, managed-visor tracking and `hv ls` are untouched, and so
// is the visor — this is the "without restarting the visor" path.
//
// Sessions do not survive the switch (the router, and with it the session
// middleware, is new), so a browser tab open on the UI has to be reloaded.
func (hv *Hypervisor) SetAuth(enable bool) error {
	hv.enableMu.Lock()
	defer hv.enableMu.Unlock()

	if hv.c.EnableAuth == enable {
		return nil
	}
	hv.c.EnableAuth = enable
	hv.logger.WithField("enable_auth", enable).Info("Hypervisor UI auth changed")
	if !hv.uiServing {
		return nil
	}
	hv.stopUI()
	return hv.startUI()
}

// AuthEnabled reports whether the web UI currently requires a login.
func (hv *Hypervisor) AuthEnabled() bool {
	hv.enableMu.Lock()
	defer hv.enableMu.Unlock()
	return hv.c.EnableAuth
}

// UIServing reports whether the web UI HTTP server is currently serving.
func (hv *Hypervisor) UIServing() bool {
	hv.enableMu.Lock()
	defer hv.enableMu.Unlock()
	return hv.uiServing
}
func (hv *Hypervisor) Disable() error {
	hv.enableMu.Lock()
	defer hv.enableMu.Unlock()

	if !hv.enabled {
		return nil
	}

	// Stop the web UI (HTTP server + tpviz).
	hv.stopUI()

	// Cancel DMSG RPC context (stops listener)
	if hv.srvCancel != nil {
		hv.srvCancel()
		hv.srvCancel = nil
	}

	// Disconnect all remote visors
	hv.vsMu.Lock()
	for pk, conn := range hv.remoteVisors {
		if conn.API != nil {
			hv.logger.Infof("Disconnecting remote visor %s", pk)
		}
		delete(hv.remoteVisors, pk)
	}
	hv.vsMu.Unlock()

	hv.enabled = false
	hv.logger.Info("Hypervisor disabled")
	return nil
}

// Close disables the hypervisor and closes its user store, which the next
// hypervisor on the same users.db could not open while it is held.
func (hv *Hypervisor) Close() error {
	return errors.Join(hv.Disable(), hv.users.Close())
}

func (hv *Hypervisor) Enabled() bool {
	hv.enableMu.Lock()
	defer hv.enableMu.Unlock()
	return hv.enabled
}
func (hv *Hypervisor) ServeRPC(ctx context.Context, dmsgPort uint16) error {
	lis, err := hv.dmsgC.Listen(dmsgPort)
	if err != nil {
		return err
	}

	if hv.visor.isDTMReady() {
		// Track hypervisor node.
		if _, err := hv.visor.dmsgTracker.manager.ShouldGet(ctx, hv.visor.conf.PK); err != nil {
			hv.logger.WithField("addr", hv.c.DmsgDiscovery).WithError(err).Warn("Failed to dial tracker stream.")
		}
	}

	// Background poll loop — keeps summaryCache fresh + streams warm
	// independent of UI activity. Without this, the hypervisor only
	// fires Summary RPCs when the operator hits /api/visors-summary;
	// a closed-UI hypervisor goes silent, peer-side idleConn (#2856)
	// closes every served stream at 90s, the cache rots, and the
	// reopened UI takes one poll round per peer to repopulate.
	//
	// 30s cadence is faster than the 90s peer-side idle so each
	// Summary call resets the idle clock — peers stop cycling
	// redial+re-accept needlessly. It's slower than typical UI
	// poll cadence so we don't double-fire when both are active
	// (UI polls overlap-and-skip via summary's own goroutine).
	// The attached visors' transports become a local graph source for this
	// visor's route calculation (#4750).
	if hv.visor != nil {
		hv.visor.SetLocalGraphSource(hv.AttachedTransportEntries)
	}
	go hv.runBackgroundSummaryPoll(ctx)

	// setup local PTY using direct connection (bypasses DMSG for local visor)
	hv.mu.Lock()
	if hv.visor != nil && hv.visor.conf.Pty != nil && hv.visor.conf.Pty.CLINet != "" {
		hv.selfConn.PtyUI = setupLocalPtyUI(hv.visor.conf.Pty.CLINet, hv.visor.conf.Pty.CLIAddr)
	} else {
		// Fallback to DMSG if local CLI config not available
		hv.selfConn.PtyUI = setupDmsgPtyUI(hv.dmsgC, hv.c.PK)
	}
	hv.mu.Unlock()

	// Skynet mirror of the RPC accept loop at the same port. A
	// remote visor that can only reach us over the skywire router
	// (no dmsg path) still gets hypervisor RPC. The Conn shape
	// downstream keys on Addr.PK, which we fill from the skynet
	// addr's PubKey via remotePK; SrvPK stays zero (skynet has no
	// equivalent of dmsg's relaying server PK — the router selects
	// the transport per-conn).
	goServeSkynetMirror(ctx, hv.visor.conf.PK, dmsgPort, "hypervisor_rpc", hv.logger,
		func(skyLis net.Listener) {
			for {
				conn, err := skyLis.Accept()
				if err != nil {
					if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
						return
					}
					hv.logger.WithError(err).Debug("Skynet hypervisor RPC accept error")
					return
				}
				peerPK, ok := remotePK(conn.RemoteAddr())
				if !ok {
					hv.logger.Warn("Skynet hypervisor RPC: unable to identify peer; rejecting")
					_ = conn.Close() //nolint:errcheck
					continue
				}
				log := hv.visor.MasterLogger().PackageLogger(fmt.Sprintf("rpc_client_sky:%s", peerPK))
				visorConn := &Conn{
					Addr:  dmsg.Addr{PK: peerPK, Port: dmsgPort},
					SrvPK: cipher.PubKey{},
					API:   visorapi.NewRPCClient(log, conn, visorapi.RPCPrefix, skyenv.RPCTimeout),
					PtyUI: setupDmsgPtyUI(hv.dmsgC, peerPK),
				}
				if hv.visor.isDTMReady() {
					if _, err := hv.visor.dmsgTracker.manager.ShouldGet(ctx, peerPK); err != nil {
						log.WithField("addr", hv.c.DmsgDiscovery).WithError(err).
							Warn("Failed to dial tracker stream.")
					}
				}
				log.Debug("Accepted (skynet).")
				hv.mu.Lock()
				hv.visor.remoteVisors[peerPK] = *visorConn
				hv.remoteVisors[peerPK] = *visorConn
				hv.mu.Unlock()
				hv.linkUp(peerPK)
				go hv.watchGoodbye(peerPK, visorConn.API)

				// Warm-cache: see comment in the dmsg accept path
				// below — same intent, same one-shot Summary.
				go hv.warmSummaryCache(peerPK, visorConn.API)

				// Push this hypervisor's own hypervisors so the visor
				// trusts them transitively (pty + RPC) up the chain.
				go hv.pushHypervisorWhitelist(visorConn.API)
				if hv.lanDmsg != nil {
					discoveryURL := hv.c.LANDmsgServer.PublicDiscoveryURL
					if discoveryURL == "" {
						discoveryURL = hv.discoveryURLForVisor()
					}
					go func(vc *Conn) {
						if err := vc.API.SetLANDmsgServer(visorapi.LANDmsgServerInfo{
							Enabled:       true,
							PK:            hv.lanDmsg.PK,
							Address:       hv.lanDmsg.Address,
							PublicAddress: hv.lanDmsg.PublicAddress,
							DiscoveryURL:  discoveryURL,
						}); err != nil {
							hv.logger.WithError(err).Debug("Failed to push LAN DMSG server info to skynet visor")
						}
					}(visorConn)
				}
			}
		})

	for {
		conn, err := lis.AcceptStream()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, dmsg.ErrEntityClosed) {
				return nil
			}
			hv.visor.MasterLogger().PackageLogger("hypervisor").WithError(err).Warn("Failed to accept dmsg stream, continuing...")
			continue
		}

		addr := conn.RawRemoteAddr()
		log := hv.visor.MasterLogger().PackageLogger(fmt.Sprintf("rpc_client:%s", addr.PK))

		visorConn := &Conn{
			Addr:  addr,
			SrvPK: conn.ServerPK(),
			API:   visorapi.NewRPCClient(log, conn, visorapi.RPCPrefix, skyenv.RPCTimeout),
			PtyUI: setupDmsgPtyUI(hv.dmsgC, addr.PK),
		}
		if hv.visor.isDTMReady() {
			if _, err := hv.visor.dmsgTracker.manager.ShouldGet(ctx, addr.PK); err != nil {
				log.WithField("addr", hv.c.DmsgDiscovery).WithError(err).Warn("Failed to dial tracker stream.")
			}
		}

		log.Debug("Accepted.")

		hv.mu.Lock()
		hv.visor.remoteVisors[addr.PK] = *visorConn
		hv.remoteVisors[addr.PK] = *visorConn
		hv.mu.Unlock()
		hv.linkUp(addr.PK)
		go hv.watchGoodbye(addr.PK, visorConn.API)

		// Eager-warm the summaryCache so the next UI poll renders
		// this peer's row immediately instead of waiting for its
		// own Summary RPC to complete inside getAllVisorsSummary
		// (which is bounded by the outer 5s cap and would otherwise
		// fall through to "no cache entry → row dropped"). One
		// Summary call per accept is cheap and runs in parallel
		// across N peers, so a freshly-restarted hypervisor goes
		// from "list slowly fills as polls land" to "list is
		// populated as fast as peers redial". Independent of the
		// LAN DMSG goroutine below — they don't share state.
		go hv.warmSummaryCache(addr.PK, visorConn.API)

		// Push this hypervisor's own hypervisors so the visor trusts
		// them transitively (pty + RPC) up the chain.
		go hv.pushHypervisorWhitelist(visorConn.API)

		// Push LAN DMSG server info to the connected visor
		if hv.lanDmsg != nil {
			discoveryURL := hv.c.LANDmsgServer.PublicDiscoveryURL
			if discoveryURL == "" {
				discoveryURL = hv.discoveryURLForVisor()
			}
			go func() {
				if err := visorConn.API.SetLANDmsgServer(visorapi.LANDmsgServerInfo{
					Enabled:       true,
					PK:            hv.lanDmsg.PK,
					Address:       hv.lanDmsg.Address,
					PublicAddress: hv.lanDmsg.PublicAddress,
					DiscoveryURL:  discoveryURL,
				}); err != nil {
					hv.logger.WithError(err).Debug("Failed to push LAN DMSG server info to visor")
				} else {
					hv.logger.WithField("visor", addr.PK.String()).
						Info("Pushed LAN DMSG server info to visor")
				}
			}()
		}
	}
}

// hypervisorBackgroundPollInterval is the cadence of the background
// summaryCache refresh loop spawned from ServeRPC. Tuned against the
// visor-side hypervisorRPCIdleTimeout (90s, see rpc_client_serve.go):
// 30s gives every served stream a Summary RPC three times per idle
// window so peer-side idleConn never fires from "no UI traffic"
// alone. Also tuned against the 3-minute cacheFreshWindow in
// hypervisor_handlers_visors.go: 30s is well inside the window so
// the cache is always-fresh from the UI's perspective.
const hypervisorBackgroundPollInterval = 30 * time.Second

// cacheFreshWindow is how recently a remote visor must have answered a
// Summary RPC (tracked via summaryCache.seenAt) to count as currently
// connected. Sized to span the 2-minute dmsg.StreamIdleTimeout plus
// the peer's redial → hypervisor-accept → next-poll cycle, so a peer
// whose stream just idle-closed isn't flagged disconnected mid-cycle.
// Used both by the UI summary handler and by getDmsgSummary to scope
// the dmsg round-trip tracker to live connections only.
const cacheFreshWindow = 3 * time.Minute

// runBackgroundSummaryPoll keeps hv.summaryCache fresh independent of
// UI activity. Spawned once from ServeRPC; runs until ctx cancels.
// Iterates every entry in remoteVisors, fires Summary() in parallel
// goroutines (one per peer), updates the cache on success. Failures
// are silent — the UI-driven getAllVisorsSummary handler still does
// its own per-peer Summary against the same conns and will surface
// real failures via the deadVisors eviction path. The background
// poll is purely a cache-warmer + stream-keepalive.
//
// Why this matters operationally: pre-this-change, the hypervisor
// only fired Summary RPCs when the operator hit /api/visors-summary.
// A closed-UI hypervisor went silent — peer-side idleConn (90s, per
// #2856) closed every served stream every 90s, peer redialed,
// hypervisor re-accepted, repeat. Plus the summaryCache rotted, so
// when the operator reopened the UI it took one poll round per peer
// to repopulate (visible "list slowly fills" symptom).
//
// With this loop running, streams are reset every 30s by the
// Summary call's wire traffic, peer-side idle never fires
// gratuitously, and the cache is always-warm — UI reopen renders
// every peer instantly from cache.
func (hv *Hypervisor) runBackgroundSummaryPoll(ctx context.Context) {
	ticker := time.NewTicker(hypervisorBackgroundPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			hv.pollAllForCache(ctx)
			hv.checkLinks(ctx, time.Now())
			hv.saveKnownVisors()
		}
	}
}

// pollAllForCache snapshots remoteVisors under the read lock, then
// fans out one goroutine per peer to call Summary() concurrently.
// Successful calls write to summaryCache; failures are dropped on
// the floor (the UI-driven path handles eviction). Bounded by the
// inner RPC timeout (skyenv.RPCTimeout, 20s); a tick that takes
// longer than the next tick interval is fine — Go's ticker drops
// elapsed ticks, so we don't pile up goroutines on a slow round.
func (hv *Hypervisor) pollAllForCache(ctx context.Context) {
	hv.mu.RLock()
	remotes := make(map[cipher.PubKey]visorapi.API, len(hv.remoteVisors))
	for pk, c := range hv.remoteVisors {
		remotes[pk] = c.API
	}
	hv.mu.RUnlock()

	if len(remotes) == 0 {
		return
	}

	var wg sync.WaitGroup
	wg.Add(len(remotes))
	for pk, api := range remotes {
		go func(pk cipher.PubKey, api visorapi.API) {
			defer wg.Done()
			if ctx.Err() != nil {
				return
			}
			hv.warmSummaryCache(pk, api)
		}(pk, api)
	}
	wg.Wait()
}

// pushHypervisorWhitelist tells a freshly-connected visor to also
// trust this hypervisor's OWN configured hypervisors, so a
// super-hypervisor that manages this hypervisor can reach the visor
// transitively (pty + RPC) without being listed on the visor itself.
// No-op when this hypervisor has no hypervisors configured. The
// caller spawns it in a goroutine; failures are logged at debug and
// the next reconnect retries.
func (hv *Hypervisor) pushHypervisorWhitelist(api visorapi.API) {
	if api == nil {
		return
	}
	hvPKs := hv.visor.conf.Hypervisors
	if len(hvPKs) == 0 {
		return
	}
	if err := api.AddPtyWhitelist(hvPKs); err != nil {
		hv.logger.WithError(err).Debug("Failed to push transitive hypervisor whitelist to visor")
	}
}

// warmSummaryCache fires a Summary() RPC against a freshly-accepted
// peer and stores the result in hv.summaryCache. Runs synchronously
// (the caller spawns it in a goroutine). Failures are silent —
// the next getAllVisorsSummary poll will retry the Summary call
// itself and surface whatever it finds. Idempotent; concurrent calls
// for the same PK race on the cache lock and the last writer wins.
func (hv *Hypervisor) warmSummaryCache(pk cipher.PubKey, api visorapi.API) {
	if api == nil {
		return
	}
	sum, err := api.Summary()
	if err != nil || sum == nil {
		return
	}
	now := time.Now().UTC()
	cached := *sum
	hv.summaryCacheMx.Lock()
	hv.summaryCache[pk] = cachedSummary{sum: &cached, seenAt: now}
	hv.summaryCacheMx.Unlock()
}

type MockConfig struct {
	Visors            int
	MaxTpsPerVisor    int
	MaxRoutesPerVisor int
	EnableAuth        bool
}
type elementResponse struct {
	Success bool   `json:"success"`
	Error   string `json:"error"`
}

func (hv *Hypervisor) AddMockData(config MockConfig) error {
	r := rand.New(rand.NewSource(time.Now().UnixNano())) // nolint:gosec

	for i := 0; i < config.Visors; i++ {
		pk, client, err := visorapi.NewMockRPCClient(r, config.MaxTpsPerVisor, config.MaxRoutesPerVisor)
		if err != nil {
			return err
		}

		hv.mu.Lock()
		hv.remoteVisors[pk] = Conn{
			Addr: dmsg.Addr{
				PK:   pk,
				Port: uint16(i), //nolint: gosec
			},
			API: client,
		}
		hv.mu.Unlock()
	}

	hv.c.EnableAuth = config.EnableAuth

	return nil
}
func (hv *Hypervisor) HTTPHandler() http.Handler {
	return hv.makeMux()
}

// logRequests logs each request at debug level once it is served.
func (hv *Hypervisor) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &httputil.StatusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		hv.logger.WithFields(logging.Fields{
			"method":  r.Method,
			"path":    r.URL.Path,
			"status":  sw.Status(),
			"bytes":   sw.BytesWritten(),
			"elapsed": time.Since(start).Round(time.Microsecond),
		}).Debug("HTTP request")
	})
}

func (hv *Hypervisor) makeMux() *httputil.Router {
	r := httputil.NewRouter()

	r.Use(httputil.RequestID)
	r.Use(httputil.RealIP)

	if hv.visor != nil {
		if hv.visor.MasterLogger().GetLevel() == logging.DebugLevel || hv.visor.MasterLogger().GetLevel() == logging.TraceLevel {
			r.Use(hv.logRequests)
			r.Use(httputil.Recoverer)
		}
	}

	r.Use(httputil.SetLoggerMiddleware(hv.logger))

	r.Route("/", func(r *httputil.Router) {
		r.Route("/api", func(r *httputil.Router) {
			r.Use(httputil.Timeout(httpTimeout))

			// The /api surface is JSON, most of it list-shaped and
			// re-sent on every UI poll (the node list refreshes every
			// 10s by default). /visors-tree-summary alone measured
			// 8.8 MB on a nine-visor deployment; gzip takes it to
			// 1.5 MB. SSE (/log and /notify) is never compressed, and
			// the websocket upgrades under /visors/{pk}/... pass through.
			r.Use(httputil.CompressMin(httputil.CompressMinBytes, 5))

			r.Get("/ping", hv.getPong())

			r.Get("/csrf", hv.getCsrf())

			// Browser-side error sink: the hvui forwards window
			// errors / unhandled rejections / console.error+warn here
			// so client-side failures land in the visor log. Public
			// (a broken or pre-login page must still report) but
			// rate-limited + size-capped — see postClientLog.
			r.Post("/client-log", hv.postClientLog())

			r.Get("/user-exists", hv.users.UserExists())

			// Unauthenticated pubkey-discovery route used by
			// skybian's first-boot autoconfig. SW-Public header
			// gates it as a soft "looks like another visor"
			// check. Off by default — only registered when the
			// operator (typically the skybian / Arch-ARM image
			// build) sets EnablePKEndpoint=true.
			if hv.c.EnablePKEndpoint {
				r.Get("/pk", hv.getPK())
			}

			if hv.c.EnableAuth {
				r.Group(func(r *httputil.Router) {
					r.Post("/create-account", hv.users.CreateAccount())
					r.Post("/login", hv.users.Login())
					r.Post("/logout", hv.users.Logout())
				})
			}

			r.Group(func(r *httputil.Router) {
				if hv.c.EnableAuth {
					r.Use(hv.users.Authorize)
				}
				// Every write below needs a CSRF token or a same-origin browser, see
				// csrfGuard. visorCtx still asks the routes it serves for the token.
				r.Use(hv.csrfGuard)

				r.Get("/user", hv.users.UserInfo())
				r.Post("/change-password", hv.users.ChangePassword())
				r.Get("/about", hv.getAbout())
				// The host bridge of the local visor, used by the /hostbridge/ page.
				r.Get("/hostbridge/status", hv.hostBridgeStatusHandler())
				r.Get("/hostbridge/builds", hv.hostBridgeBuilds())
				r.Post("/hostbridge/{action}", hv.hostBridgeAction())
				r.Get("/dmsg", hv.getDmsg())
				r.Get("/service-health", hv.getServiceHealth())
				// Generic deployment-service proxy: fetches /<path> on the
				// chosen service via the visor's existing FetchServiceData.
				// Powers the service-health drill-down + per-visor UT
				// sub-rows (?service=tpd&path=/uptimes, etc.).
				r.Get("/svc-fetch", hv.getSvcFetch())
				r.Get("/route-setup-nodes/stats", hv.getRSNRemoteStats())
				r.Get("/network/transports", hv.getNetworkTransports())
				r.Get("/network/visor-uptime", hv.getNetworkVisorUptime())
				r.Get("/dmsg/sessions", hv.getDmsgSessions())
				r.Post("/dmsg/connect-all", hv.postDmsgConnectAll())
				r.Post("/dmsg/reconnect", hv.postDmsgReconnect())
				r.Post("/network", hv.postNetwork())
				r.Put("/dmsg/sessions-count", hv.putDmsgSessionsCount())

				r.Get("/lan-dmsg-server", hv.getLANDmsgServer())
				r.Get("/visors", hv.getVisors())
				r.Get("/visors-summary", hv.getAllVisorsSummary())
				r.Delete("/visors/{pk}/known", hv.deleteKnownVisor())
				r.Get("/visors-tree-summary", hv.getVisorsTreeSummary())
				r.Get("/network-view", hv.getNetworkView())
				r.Get("/log", hv.getLog())
				r.Get("/reward-rules", hv.getRewardRules())
				r.Get("/reward-xpub-addresses", hv.getRewardXpubAddresses())
				r.Get("/visors/{pk}", hv.getVisor())
				r.Get("/visors/{pk}/summary", hv.getVisorSummary())
				r.Get("/visors/{pk}/health", hv.getHealth())
				r.Get("/visors/{pk}/uptime", hv.getUptime())
				hv.mailRoutes(r)
				hv.alertsRoutes(r)
				hv.contactsRoutes(r)
				r.Get("/visors/{pk}/apps", hv.getApps())
				r.Post("/visors/{pk}/apps", hv.postApp())
				r.Get("/visors/{pk}/apps/catalog", hv.getAppCatalog())
				r.Get("/visors/{pk}/apps/{app}", hv.getApp())
				r.Put("/visors/{pk}/apps/{app}", hv.putApp())
				r.Delete("/visors/{pk}/apps/{app}", hv.deleteApp())
				r.Get("/visors/{pk}/apps/{app}/help", hv.appHelp())
				r.Get("/visors/{pk}/apps/{app}/flags", hv.appFlags())
				r.Get("/visors/{pk}/router-settings", hv.getRouterSettings())
				r.Put("/visors/{pk}/router-settings", hv.putRouterSettings())
				r.Get("/visors/{pk}/apps/{app}/logs", hv.appLogsSince())
				r.Get("/visors/{pk}/apps/{app}/stats", hv.getAppStats())
				r.Get("/visors/{pk}/apps/{app}/connections", hv.appConnections())
				r.Get("/visors/{pk}/transport-types", hv.getTransportTypes())
				r.Get("/visors/{pk}/transports", hv.getTransports())
				r.Post("/visors/{pk}/transports", hv.postTransport())
				r.Get("/visors/{pk}/transports/{tid}", hv.getTransport())
				r.Delete("/visors/{pk}/transports/{tid}", hv.deleteTransport())
				r.Delete("/visors/{pk}/transports/", hv.deleteTransports())
				r.Put("/visors/{pk}/public-autoconnect", hv.putPublicAutoconnect())
				r.Get("/visors/{pk}/routes", hv.getRoutes())
				r.Post("/visors/{pk}/routes", hv.postRoute())
				r.Get("/visors/{pk}/routes/{rid}", hv.getRoute())
				r.Put("/visors/{pk}/routes/{rid}", hv.putRoute())
				r.Delete("/visors/{pk}/routes/{rid}", hv.deleteRoute())
				r.Delete("/visors/{pk}/routes/", hv.deleteRoutes())
				r.Get("/visors/{pk}/routegroups", hv.getRouteGroups())
				r.Get("/visors/{pk}/route-mux", hv.getRouteMux())
				r.Get("/visors/{pk}/routing-policies", hv.getRoutingPolicies())
				r.Post("/visors/{pk}/shutdown", hv.shutdown())
				r.Post("/visors/{pk}/restart", hv.restart())
				r.Get("/visors/{pk}/runtime-logs", hv.getRuntimeLogs())
				r.Get("/visors/{pk}/runtime-stats", hv.getRuntimeStats())
				r.Get("/visors/{pk}/host-stats", hv.getHostStats())
				r.Post("/visors/{pk}/min-hops", hv.postMinHops())
				r.Get("/visors/{pk}/skyenv", hv.getSkyenv())
				r.Put("/visors/{pk}/skyenv", hv.putSkyenv())
				r.Get("/visors/{pk}/persistent-transports", hv.getPersistentTransports())
				r.Put("/visors/{pk}/persistent-transports", hv.putPersistentTransports())
				r.Get("/visors/{pk}/reward", hv.getRewardAddress())
				r.Get("/visors/{pk}/reward/exposure", hv.getRewardAddressExposure())
				r.Put("/visors/{pk}/reward", hv.putRewardAddress())
				r.Delete("/visors/{pk}/reward", hv.deleteRewardAddress())
				r.Put("/visors/{pk}/public", hv.putIsPublic())
				r.Get("/visors/{pk}/public", hv.getIsPublic())
				r.Get("/visors/{pk}/runtime-config", hv.getRuntimeConfig())
				r.Put("/visors/{pk}/runtime-config", hv.putRuntimeConfig())
				r.Get("/visors/{pk}/local-transport-stats", hv.getLocalTransportStats())
				r.Get("/visors/{pk}/local-uptime-stats", hv.getLocalUptimeStats())
				r.Get("/visors/{pk}/ports", hv.getPorts())

				// Resolving proxy controls
				r.Get("/visors/{pk}/proxies", hv.getProxies())
				r.Post("/visors/{pk}/proxies/set", hv.postProxyEnabled())
				r.Post("/visors/{pk}/proxies/upstream", hv.postProxyUpstream())

				// In-UI virtual browser (the native analog of the wasm-visor's
				// skywireVisor.fetchDmsg / fetchClearnet): fetch a dmsg/skynet site,
				// or a clearnet URL through a skysocks exit, via the local visor.
				// (This group is already under r.Route("/api"), so these resolve to
				// /api/browse/* — the launcher calls those full paths.)
				r.Post("/browse/fetch", hv.postBrowseFetch())
				r.Post("/browse/clearnet", hv.postBrowseClearnet())

				// Skynet port forwarding (legacy simple)
				r.Get("/visors/{pk}/skynet-ports", hv.getSkynetPorts())
				r.Post("/visors/{pk}/skynet-ports/register", hv.postRegisterSkynetPort())
				r.Post("/visors/{pk}/skynet-ports/deregister", hv.postDeregisterSkynetPort())

				// Rich port forwarding with metadata
				r.Get("/visors/{pk}/forwarded-ports", hv.getForwardedPorts())
				r.Post("/visors/{pk}/forwarded-ports/register", hv.postRegisterForwardedPort())
				r.Post("/visors/{pk}/forwarded-ports/update", hv.postUpdateForwardedPort())

				// Skynet reverse proxy (connect remote port to local)
				r.Get("/visors/{pk}/skynet-forwards", hv.getSkynetForwards())
				r.Post("/visors/{pk}/skynet-forwards/connect", hv.postSkynetConnect())
				r.Post("/visors/{pk}/skynet-forwards/disconnect", hv.postSkynetDisconnect())

				// Per-visor DMSG settings (used by the per-visor DMSG
				// tab in the hvui — supersedes the home-level
				// /api/dmsg/* endpoints which were local-visor-only).
				r.Get("/visors/{pk}/dmsg/sessions", hv.getVisorDmsgSessions())
				r.Post("/visors/{pk}/dmsg/connect-all", hv.postVisorDmsgConnectAll())
				r.Put("/visors/{pk}/dmsg/sessions-count", hv.putVisorDmsgSessionsCount())

				// Reachability tab: skywire-route ping + dmsg ping +
				// remote /health fetch over dmsg. Each handler atomically
				// orchestrates the underlying RPC sequence (Dial → Ping →
				// Stop) so the UI gets a single round-trip.
				r.Post("/visors/{pk}/ping-target", hv.postPingTarget())
				r.Post("/visors/{pk}/dmsg-ping-target", hv.postDmsgPingTarget())
				r.Get("/visors/{pk}/health-fetch", hv.getHealthFetch())

				// Routing toolkit: route-finder query + local route
				// enumeration. Both call existing visor-side machinery
				// (routefinder client, local route calc) and serialize
				// to a JSON-array result for the Routing tab forms.
				r.Post("/visors/{pk}/route-find", hv.postRouteFind())
				r.Post("/visors/{pk}/route-calc", hv.postRouteCalc())

				// Skychat password management.
				r.Get("/visors/{pk}/skychat/password", hv.getSkychatPassword())
				r.Put("/visors/{pk}/skychat/password", hv.putSkychatPassword())
				r.Delete("/visors/{pk}/skychat/password", hv.deleteSkychatPassword())
				// Skychat reverse-proxy: forward all calls under
				// /skychat/proxy/* to the local skychat HTTP server.
				r.HandleFunc("/visors/{pk}/skychat/proxy/{rest...}", hv.skychatProxyHandler())
				// Skychat GROUP chat: bridge the hvui group panel to the
				// local visor's group RPC (native counterpart to the wasm
				// visor's skychatGroup* JS hooks).
				r.Get("/visors/{pk}/skychat/groups", hv.getGroups())
				r.Post("/visors/{pk}/skychat/groups", hv.postGroupCreate())
				r.Post("/visors/{pk}/skychat/groups/join", hv.postGroupJoin())
				r.Post("/visors/{pk}/skychat/groups/send", hv.postGroupSend())
				r.Get("/visors/{pk}/skychat/groups/messages", hv.getGroupMessages())
				r.Post("/visors/{pk}/skychat/groups/add-member", hv.postGroupAddMember())
				// Admission control: the approval queue plus the admin
				// commands that decide who is in and who may speak.
				r.Get("/visors/{pk}/skychat/groups/requests", hv.getGroupJoinRequests())
				r.Post("/visors/{pk}/skychat/groups/requests/approve", hv.postGroupApproveJoin())
				r.Post("/visors/{pk}/skychat/groups/requests/deny", hv.postGroupDenyJoin())
				r.Post("/visors/{pk}/skychat/groups/remove-member", hv.postGroupRemoveMember())
				r.Post("/visors/{pk}/skychat/groups/ban", hv.postGroupBanMember())
				r.Post("/visors/{pk}/skychat/groups/unban", hv.postGroupUnbanMember())
				r.Post("/visors/{pk}/skychat/groups/mute", hv.postGroupMuteMember())
				r.Post("/visors/{pk}/skychat/groups/unmute", hv.postGroupUnmuteMember())
				r.Post("/visors/{pk}/skychat/groups/read-only", hv.postGroupReadOnly())
				r.Post("/visors/{pk}/skychat/groups/rotate-key", hv.postGroupRotateKey())
				r.Post("/visors/{pk}/skychat/groups/peer-backfill", hv.postGroupPeerBackfill())
				r.Post("/visors/{pk}/skychat/groups/join-pow", hv.postGroupJoinPoW())
				r.Get("/visors/{pk}/skychat/groups/invite", hv.getGroupInvite())
				r.Post("/visors/{pk}/skychat/groups/leave", hv.postGroupLeave())
				r.Post("/visors/{pk}/skychat/groups/delete", hv.postGroupDelete())
				// Skychat VOICE calls: bridge the hvui skychat panel to the
				// local visor's voice surface (native counterpart to the
				// wasm visor's skychatVoice* JS hooks).
				r.Get("/visors/{pk}/skychat/voice/active", hv.getVoiceActive())
				r.Get("/visors/{pk}/skychat/voice/incoming", hv.getVoiceIncoming())
				r.Get("/visors/{pk}/skychat/voice/dialing", hv.getVoiceDialing())
				r.Get("/visors/{pk}/skychat/voice/ringback", hv.getVoiceDialRingback())
				r.Post("/visors/{pk}/skychat/voice/call", hv.postVoiceCall())
				r.Post("/visors/{pk}/skychat/voice/answer", hv.postVoiceAnswer())
				r.Post("/visors/{pk}/skychat/voice/decline", hv.postVoiceDecline())
				r.Post("/visors/{pk}/skychat/voice/hangup", hv.postVoiceHangup())
				r.Post("/visors/{pk}/skychat/voice/mute", hv.postVoiceMute())
				r.Get("/visors/{pk}/skychat/voice/levels", hv.getVoiceLevels())
				r.Get("/visors/{pk}/skychat/voice/audio", hv.getVoiceAudio())
			})
		})

		// Reward system proxy — fetches from the reward system via the visor's
		// DMSG client (or HTTP fallback), avoiding CORS issues and ensuring
		// DMSG-first access pattern.
		r.Get("/api/rewards/{rest...}", hv.proxyRewardSystem())

		// dmsg-discovery proxy. Visors can be configured to point their
		// dmsg-discovery URL at this hypervisor; entry GETs for PKs
		// currently sessioned with the embedded dmsg server are served
		// from local registry, everything else proxies to upstream.
		// Routes live outside /api/ because they have to match the path
		// pattern dmsg-discovery clients hit ("/dmsg-discovery/...").
		// No auth — managed visors don't authenticate against the
		// hypervisor's HTTP layer; access is gated by network reach.
		if hv.lanDmsg != nil {
			upstreamRP := hv.upstreamDiscProxy()
			r.Route("/dmsg-discovery", func(r *httputil.Router) {
				r.Get("/entry/{pk}", hv.discProxyEntryGet(upstreamRP))
				r.Post("/entry", hv.discProxyForward(upstreamRP))
				r.Post("/entry/", hv.discProxyForward(upstreamRP))
				r.Put("/entry", hv.discProxyForward(upstreamRP))
				r.Put("/entry/", hv.discProxyForward(upstreamRP))
				r.Delete("/entry", hv.discProxyForward(upstreamRP))
				r.Delete("/entry/", hv.discProxyForward(upstreamRP))
				r.Get("/available_servers", hv.discProxyForward(upstreamRP))
				r.Get("/all_servers", hv.discProxyForward(upstreamRP))
				r.Get("/all_clients_by_server", hv.discProxyForward(upstreamRP))
				r.Get("/clients_by_server/{pk}", hv.discProxyForward(upstreamRP))
				// Local-only inspection — never falls through.
				r.Get("/local/entry/{pk}", hv.discLocalEntryGet())
				r.Get("/local/all", hv.discLocalAll())
				r.Get("/local/pks", hv.localPKsJSONHandler())
			})
		}

		// Notification stream for a host application (the Android foreground
		// service; later the manager UI's bell). Registered here rather than
		// inside the /api group on purpose: that group applies
		// httputil.Timeout(httpTimeout), a 30s deadline on the whole
		// request, which severs a long-lived SSE response — the same reason
		// /pty sits out here. Auth is opted into explicitly instead.
		r.Route("/api/notifications", func(r *httputil.Router) {
			if hv.c.EnableAuth {
				r.Use(hv.users.Authorize)
			}

			r.Get("/stream", hv.getNotifyStream())
		})

		// A browse frame's WebSockets, relayed through the browse proxy
		// (api_browse_ws.go). Out of the /api group for the same reason as the
		// stream above: its timeout would sever a long-lived connection.
		r.Route("/api/browse-ws", func(r *httputil.Router) {
			if hv.c.EnableAuth {
				r.Use(hv.users.Authorize)
			}
			r.Get("/", hv.visor.serveBrowseWS)
		})
		// A browse frame's requests, streamed (api_browse_stream.go); out here
		// so a long download is not cut at the /api timeout.
		r.Route("/api/browse-stream", func(r *httputil.Router) {
			if hv.c.EnableAuth {
				r.Use(hv.users.Authorize)
			}
			r.Post("/", hv.visor.serveBrowseStream)
		})

		// A call's audio, for a visor whose device belongs to the app that
		// started it (Android) — see hypervisor_handlers_voice_audio.go.
		//
		// Out here for the same reason the notification stream is, and it cost
		// a debugging session to find out: inside /api these carry
		// httputil.Timeout(httpTimeout), which cancels the request context
		// 30 s in. The symptom is not an error anywhere — the microphone
		// stream simply broke and silently reopened every 30 seconds, for the
		// whole call.
		//
		// The path shape differs from the sibling /api/visors/{pk}/skychat/
		// voice/* routes because it has to; {pk} is kept so the same
		// withCtx(visorCtx) auth + CSRF + local-visor checks apply.
		r.Route("/api/voice-audio", func(r *httputil.Router) {
			if hv.c.EnableAuth {
				r.Use(hv.users.Authorize)
			}

			r.Post("/{pk}/mic", hv.postVoiceMic())
			r.Get("/{pk}/speaker", hv.getVoiceSpeaker())
		})

		// we don't enable `dmsgpty` endpoints for Windows
		r.Route("/pty", func(r *httputil.Router) {
			if hv.c.EnableAuth {
				r.Use(hv.users.Authorize)
			}

			r.Get("/{pk}", hv.getPty())
		})

		// /ws — the /api surface as a message transport, for a UI that talks to
		// its visor over a socket instead of same-origin XHR. Out here beside
		// /pty rather than under /api: that group's 30s Timeout would cut
		// a long-lived connection. Auth is opted into explicitly, as /pty does. Replayed
		// requests still traverse /api and pick that middleware up per request.
		r.Group(func(r *httputil.Router) {
			if hv.c.EnableAuth {
				r.Use(hv.users.Authorize)
			}

			r.Get("/ws", hv.getAPIWebSocket())
		})

		// /tp/ws — a skywire TRANSPORT handshake over a WebSocket on this port.
		// A page this hypervisor serves knows exactly one address for the visor
		// behind it: its own origin. It dials the WS transport here with no
		// address-resolver lookup, no forwarded port and nothing published about
		// itself. The transport authenticates itself by key in its own handshake,
		// so this sits outside the session-auth group — the pairing gate is on
		// the RPC the transport carries, not on the socket. Beside /ws for the
		// reason /ws is: /api's timeout middleware is not an http.Hijacker.
		r.Get("/tp/ws", hv.getTransportWS())

		// /pair — pairing for a tab that has no session yet: its own standing,
		// and the one-time-code fallback to `skywire cli visor hv pair`. See
		// hypervisor_handlers_pair.go.
		r.Get("/pair/status", hv.getPairStatus())
		r.Post("/pair", hv.postPair())

		// Mount tp-viz UI if enabled.
		//
		// Inside its own authenticated group: these paths sit OUTSIDE the
		// r.Route("/api") group above, so before this they carried no session
		// check at all — including the two POSTs that add and remove transports
		// on the visor. Registering them here with the same Authorize middleware
		// the rest of the hypervisor uses keeps every path identical while
		// putting them behind the session.
		// The status page of the hypervisor and its visors, behind the session.
		r.Group(func(r *httputil.Router) {
			if hv.c.EnableAuth {
				r.Use(hv.users.Authorize)
			}
			r.Get("/status", (&hvStatus{hv: hv}).ServeHTTP)
		})

		if hv.tpvizServer != nil {
			r.Group(func(r *httputil.Router) {
				if hv.c.EnableAuth {
					r.Use(hv.users.Authorize)
				}

				r.Mount("/tp-viz", http.StripPrefix("/tp-viz", hv.tpvizServer.Handler()))
				// tp-viz bundle.js uses absolute paths like /api/health, /api/transports etc.
				// Mount the tp-viz handler at root to serve those paths too.
				tpvHandler := hv.tpvizServer.Handler()
				r.Get("/api/health", tpvHandler.ServeHTTP)
				r.Get("/api/transports", tpvHandler.ServeHTTP)
				r.Get("/api/uptimes", tpvHandler.ServeHTTP)
				r.Get("/api/services", tpvHandler.ServeHTTP)
				r.Get("/api/ip-groups", tpvHandler.ServeHTTP)
				r.Get("/api/local-visor", tpvHandler.ServeHTTP)
				r.Get("/api/tps/status", tpvHandler.ServeHTTP)
				r.Post("/api/tps/add-transport", tpvHandler.ServeHTTP)
				r.Post("/api/tps/remove-transport", tpvHandler.ServeHTTP)
				r.Get("/api/tps/refresh-transports", tpvHandler.ServeHTTP)
				r.Post("/api/local/add-transport", tpvHandler.ServeHTTP)
				r.Get("/api/dmsg/servers", tpvHandler.ServeHTTP)
				r.Get("/api/dmsg/entries", tpvHandler.ServeHTTP)
				r.Get("/api/dmsg/health", tpvHandler.ServeHTTP)
			})
		}

		// Route visualizer: a self-contained static page (no Angular build)
		// that live-renders an app's active route group(s) per-leg from the
		// /api/visors/{pk}/route-mux endpoint. Mounted before the SPA catch-all
		// so /route-viz is claimed here; the page fetches the authed /api same
		// origin. See docs/design/route-visualizer.md.
		r.Get("/route-viz", hv.getRouteViz())
		r.Get("/route-viz/", hv.getRouteViz())

		// The server rendered htmx pages (pkg/visor/ui2), before the catch-all.
		hv.ui2Routes(r)

		// HV-served skycoin wallet: embedded /wallet/ static + node API proxied
		// over the visor's dmsg client — no skycoin-web process/port, the native
		// equivalent of the wasm visor's /wallet/. Mounted before the UI
		// catch-all so /wallet/* is claimed here. See
		// docs/design/gui-app-serving-modes.md.
		// The node proxy fetches any URL the caller names, so it needs a session.
		r.Group(func(r *httputil.Router) {
			if hv.c.EnableAuth {
				r.Use(hv.users.Authorize)
			}
			r.Handle("/wallet/{rest...}", hv.walletHandler())
		})
		// The host bridge page: the bridge builds embedded in a browser visor, and
		// the form that connects the visor to one. See hypervisor_hostbridge.go.
		r.Group(func(r *httputil.Router) {
			if hv.c.EnableAuth {
				r.Use(hv.users.Authorize)
			}
			r.Get("/hostbridge/", hv.hostBridgePage())
			r.Get("/hostbridge/download/{file}", hv.hostBridgeDownload())
		})
		// The dashboard wallet's cipher, at the paths its route loads relative to
		// the page.
		r.Get("/assets/scripts/wasm_exec.js", hv.walletCipherHandler())
		r.Get("/assets/scripts/skycoin-lite.wasm", hv.walletCipherHandler())

		// Serve the dashboard UI, with the skynet/clearnet browse engine + native
		// launcher injected into index.html (and the browse.js / launcher assets).
		r.Get("/api/ui-version", hv.getUIVersion())
		hv.logUIRoot()
		r.Handle("/{rest...}", hv.uiHandler())
	})

	// Hand the finished router to the /ws transport, which replays each frame
	// through it so the socket and the HTTP surface can never drift apart.
	// Stored rather than closed over because the routes above are registered
	// while r is still being built; /ws only reads this at request time.
	hv.wsMux.Store(muxRef{h: r})

	return r
}

// hashedUIAsset matches Angular's content-hashed build artifacts
// (e.g. main.3a56986fe6b1bd52.js, styles.<hash>.css, hashed fonts/images).
// Their content is immutable for a given filename, so they are safe to
// cache indefinitely.
var hashedUIAsset = regexp.MustCompile(`\.[0-9a-f]{8,}\.(js|css|woff2?|ttf|eot|otf|svg|png|jpe?g|gif|ico|webp)$`)

// uiCacheControl wraps the embedded-UI file server with sane cache headers.
// Content-hashed bundles are cached long-term (immutable); everything else
// — index.html, the i18n JSON, SPA routes — is served no-cache so the
// browser always revalidates. Without this the visor sent NO Cache-Control
// at all, so browsers heuristically cached index.html and kept loading a
// stale bundle hash after a UI redeploy (the "UI changes don't show until a
// hard refresh" symptom).
func uiCacheControl(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hashedUIAsset.MatchString(r.URL.Path) {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		next.ServeHTTP(w, r)
	})
}
func (hv *Hypervisor) log(r *http.Request) logging.FieldLogger {
	return httputil.GetLogger(r)
}

type Csrf struct {
	Token string `json:"csrf_token"`
}
type About struct {
	PubKey        cipher.PubKey   `json:"public_key"` // The hypervisor's public key.
	Build         *buildinfo.Info `json:"build"`
	DmsgConnected bool            `json:"dmsg_connected"` // Whether the DMSG client is connected to servers.
	DmsgSessions  int             `json:"dmsg_sessions"`  // Number of active DMSG server sessions.
}

type dmsgSessionsCountRequest struct {
	Count int `json:"count"`
}
type Health struct {
	Status int `json:"status"`
	*visorapi.HealthInfo
}

func makeSummaryResp(online, hyper bool, sum *visorapi.Summary) visorapi.Summary {
	sum.Online = online
	sum.Hypervisor = hyper
	return *sum
}

type LogsRes struct {
	LastLogTimestamp string   `json:"last_log_timestamp"`
	Logs             []string `json:"logs"`
}
type publicAutoconnectReq struct {
	PublicAutoconnect bool `json:"public_autoconnect"`
}

func makeRoutingRuleResp(key routing.RouteID, rule routing.Rule, summary bool) visorapi.RoutingRuleResp {
	resp := visorapi.RoutingRuleResp{
		Key:  key,
		Rule: hex.EncodeToString(rule),
	}

	if summary {
		resp.Summary = rule.Summary()
	}

	return resp
}

type routeGroupResp struct {
	ConsumeRuleID routing.RouteID               `json:"consume_rule_id"`
	FwdRuleID     routing.RouteID               `json:"fwd_rule_id"`
	Desc          routing.RouteDescriptorFields `json:"desc"`
	FwdNextTpID   string                        `json:"fwd_next_tp_id,omitempty"`
	Initiator     bool                          `json:"initiator"`
	Hops          []visorapi.RouteHopInfo       `json:"hops,omitempty"`
}

func makeRouteGroupResp(info visorapi.RouteGroupInfo) routeGroupResp {
	return routeGroupResp(info)
}

type isPublicResp struct {
	Public bool `json:"is_public"`
}
type httpCtx struct {
	// Hypervisor
	Conn

	// remote is true when the request targets a remote visor (not the local hypervisor).
	remote bool

	// App
	App *appserver.AppState

	// Transport
	Tp *visorapi.TransportSummary

	// Route
	RtKey routing.RouteID

	// rec records the calls for a managed visor that is offline, to be left on
	// its inbox when the request succeeds. See hypervisor_park.go.
	rec *visorapi.CallRecorder
}
type (
	valuesFunc  func(w http.ResponseWriter, r *http.Request) (*httpCtx, bool)
	handlerFunc func(w http.ResponseWriter, r *http.Request, ctx *httpCtx)
)

const remoteVisorTimeout = 15 * time.Second

type timeoutResponseWriter struct {
	header     http.Header
	body       []byte
	statusCode int
	written    bool
}

func newTimeoutResponseWriter() *timeoutResponseWriter {
	return &timeoutResponseWriter{header: make(http.Header), statusCode: http.StatusOK}
}
func (tw *timeoutResponseWriter) Header() http.Header  { return tw.header }
func (tw *timeoutResponseWriter) WriteHeader(code int) { tw.statusCode = code; tw.written = true }
func (tw *timeoutResponseWriter) Write(b []byte) (int, error) {
	tw.body = append(tw.body, b...)
	tw.written = true
	return len(b), nil
}
func (tw *timeoutResponseWriter) copyTo(w http.ResponseWriter) {
	maps.Copy(w.Header(), tw.header)
	w.WriteHeader(tw.statusCode)
	w.Write(tw.body) //nolint:errcheck,gosec
}
func pkFromParam(r *http.Request) (cipher.PubKey, error) {
	pk := cipher.PubKey{}
	err := pk.UnmarshalText([]byte(r.PathValue("pk")))

	return pk, err
}
func uuidFromParam(r *http.Request, key string) (uuid.UUID, error) {
	return uuid.Parse(r.PathValue(key))
}
func ridFromParam(r *http.Request, key string) (routing.RouteID, error) {
	rid, err := strconv.ParseUint(r.PathValue(key), 10, 32)
	if err != nil {
		return 0, errors.New("invalid route ID provided")
	}

	return routing.RouteID(rid), nil
}
func strSliceFromQuery(r *http.Request, key string, defaultVal []string) []string {
	slice, ok := r.URL.Query()[key]
	if !ok {
		return defaultVal
	}

	return slice
}
func pkSliceFromQuery(r *http.Request, key string, defaultVal []cipher.PubKey) ([]cipher.PubKey, error) {
	qPKs, ok := r.URL.Query()[key]
	if !ok {
		return defaultVal, nil
	}

	pks := make([]cipher.PubKey, len(qPKs))

	for i, qPK := range qPKs {
		pk := cipher.PubKey{}
		if err := pk.UnmarshalText([]byte(qPK)); err != nil {
			return nil, err
		}

		pks[i] = pk
	}

	return pks, nil
}

type dmsgPtyUI struct {
	PtyUI *pty.UI
}

func setupDmsgPtyUI(dmsgC *dmsg.Client, visorPK cipher.PubKey) *dmsgPtyUI {
	// SkynetFirstUIDialer tries appnet.Dial(skynet) before falling
	// back to dmsg. The remote visor dual-listens for dmsgpty on
	// dmsg + skynet at the same port (init_dmsg_skywire.go's
	// startSkywirePtyListener), so the skynet path lets the pty
	// stream ride a stcpr / sudph transport when one exists between
	// us and the visor.
	ptyDialer := SkynetFirstUIDialer(dmsgC, dmsg.Addr{PK: visorPK, Port: skyenv.DmsgPtyPort})
	return &dmsgPtyUI{
		PtyUI: pty.NewUI(ptyDialer, pty.DefaultUIConfig()),
	}
}
func setupLocalPtyUI(cliNet, cliAddr string) *dmsgPtyUI {
	ptyDialer := pty.NetUIDialer(cliNet, cliAddr)
	return &dmsgPtyUI{
		PtyUI: pty.NewUI(ptyDialer, pty.DefaultUIConfig()),
	}
}
