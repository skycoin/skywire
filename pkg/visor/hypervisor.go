// Package visor pkg/visor/hypervisor.go c3-vis-core
package visor

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"math/rand"
	"net"
	"net/http"
	"os"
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

// bootstrapSecretEnv names a variable that, when set, requires X-Bootstrap-Secret to
// create the first account, so another local app cannot take the visor over.
const bootstrapSecretEnv = "SKYWIRE_BOOTSTRAP_SECRET"

// bootstrapAccountHeader carries the bootstrap secret on
// POST /api/create-account.
const bootstrapAccountHeader = "X-Bootstrap-Secret"

// gateCreateAccount gates account creation on the bootstrap secret. It passes through
// when the variable is unset or an admin exists.
func (hv *Hypervisor) gateCreateAccount(next http.HandlerFunc) http.HandlerFunc {
	secret := os.Getenv(bootstrapSecretEnv)
	if secret == "" {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if hv.users.AdminExists() {
			next(w, r)
			return
		}
		provided := r.Header.Get(bootstrapAccountHeader)
		if subtle.ConstantTimeCompare([]byte(provided), []byte(secret)) != 1 {
			hv.logger.WithField("remote", r.RemoteAddr).
				Warn("create-account refused: missing or wrong bootstrap secret")
			httputil.WriteJSON(w, r, http.StatusForbidden,
				"bootstrap secret required to create the first account")
			return
		}
		next(w, r)
	}
}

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
	c     visorconfig.HypervisorConfig
	visor *Visor
	// ptyFsFiles are the pty fs documents the app has open.
	ptyFsFiles   ptyFsOpenFiles
	fileSessions fileSessions           // of the Files tab
	remoteVisors map[cipher.PubKey]Conn // connected remote visors to hypervisor
	dmsgC        *dmsg.Client
	users        *usermanager.UserManager
	mu           *sync.RWMutex
	vsMu         *sync.RWMutex
	selfConn     Conn
	updater      hostUpdater // nil where the visor cannot update itself
	logger       *logging.Logger
	tpvizServer  *tpviz.Server
	lanDmsg      *LANDmsgServer // embedded LAN DMSG server (nil if disabled)

	// links holds goodbyes and call back outcomes, see visorState.
	links linkTable
	// voiceAudioHold says who streams a bridged call's audio, an app or a page
	// (hypervisor_handlers_voice_audio.go).
	voiceAudioHold voiceAudioHolders
	// dialBack replaces callBack in tests.
	dialBack func(context.Context, cipher.PubKey) dialBackResult

	// wsMux holds the finished router so /ws replays frames through the same handlers as
	// HTTP. It is written once at the end of makeMux.
	wsMux atomic.Value

	// summaryCache keeps the last good Summary per remote visor, so the UI can show an
	// unreachable visor as offline with its data. It is in memory only.
	summaryCache   map[cipher.PubKey]cachedSummary
	summaryCacheMx sync.RWMutex

	// roundTrips is each visor's RPC round trip for the visor list
	// (hypervisor_round_trip.go).
	roundTrips roundTripTable

	// Runtime state for enable/disable toggle
	httpSrv        *http.Server // nil when the web UI isn't serving
	deskSrv        *http.Server // the desk's own listener (DeskAddr); nil when not serving
	srvCancel      context.CancelFunc
	enabled        bool      // DMSG RPC + managed-visor tracking active
	uiServing      bool      // web UI (HTTP) server active — independent of `enabled`
	tpvizStartOnce sync.Once // tpviz is start-once (its Stop closes a chan that can't be reopened)
	enableMu       sync.Mutex

	// attachedGraph* version the attached-visor transport graph by the hash of the last ID
	// set and when it changed.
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
	hv.updater = hv.hostUpdaterNew()
	hv.loadKnownVisors()

	// tpviz is built for any local visor, because gating it on config gave 404s on /tp-viz/.
	// Mobile excludes it by build tag since it ships no hvui and Start is costly.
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
		// Let /api/services and other handlers read from the local CXO subscriber tree.
		// The adapter's tab and feed values match CXOTab and CXOFeed.
		hv.tpvizServer.SetCXOSubMgr(&cxoSubMgrAdapter{v: visor})
		// tpviz is started and stopped with the UI, and started async because Start() fetches
		// over HTTP and must not block the control plane.
	}

	return hv, nil
}

// Enable always starts the DMSG-RPC listener and visor tracking, and the web UI unless
// UIDisable is set. EnableUI and DisableUI toggle the UI alone.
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
		ErrorLog:          logging.NewStdLogger(hv.logger),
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

	// The desk listener uses the same handler with a different root. Without a command module
	// there is no desk to host, and HTTPAddr serves the whole UI.
	if _, haveExec := hv.execModule(); haveExec && hv.c.EffectiveDeskAddr() != "" {
		deskAddr := hv.c.EffectiveDeskAddr()
		deskLis, derr := vnet.Listen("tcp", deskAddr)
		if derr != nil {
			hv.logger.WithError(derr).Warnf("Hypervisor desk listen %s failed; the desk is not served", deskAddr)
		} else {
			hv.deskSrv = &http.Server{
				ErrorLog:          logging.NewStdLogger(hv.logger),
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

	// Optionally serve the same handler over dmsg (DmsgUIPort) so a browser dmsg client can
	// reach it by public key. Login auth still applies, and a listen failure is not fatal.
	if hv.c.DmsgUIPort != 0 && hv.dmsgC != nil {
		dmsgUILis, derr := hv.dmsgC.Listen(hv.c.DmsgUIPort)
		if derr != nil {
			hv.logger.WithError(derr).Warnf("Hypervisor UI: dmsg listen on port %d failed", hv.c.DmsgUIPort)
		} else {
			dmsgUISrv := &http.Server{
				ErrorLog:          logging.NewStdLogger(hv.logger),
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
	// Start tpviz async (#3181) and at most once, because Stop closes a channel that Start
	// does not recreate and a second stop would panic.
	if hv.tpvizServer != nil {
		hv.tpvizStartOnce.Do(func() {
			// Give tpviz an HTTP-over-dmsg client for discovery, or the network view loses country
			// grouping when the SD CXO feed is empty. The timeout bounds a stalled peer.
			if hv.visor != nil && hv.visor.dmsgC != nil {
				hv.tpvizServer.SetDmsgHTTPClient(&http.Client{
					Transport: hv.visor.dmsgURLTransport(),
					Timeout:   30 * time.Second,
				})
			}
			go hv.tpvizServer.Start()
		})
	}
	hv.uiServing = true
	return nil
}

// stopUI shuts down the web UI server. Caller must hold enableMu. tpviz is not stopped,
// because its Stop closes a one-shot channel.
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

// SetAuth turns the UI login on or off by rebuilding the mux, since EnableAuth is read at
// build time. Only the HTTP listener cycles, and browser sessions are lost.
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

	// The background poll keeps summaryCache fresh and RPC streams alive with no UI open. The
	// attached visors' transports also feed local route calculation (#4750).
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

	// Mirror the RPC accept loop on skynet for visors with no dmsg path.
	// Addr.PK comes from the skynet address and SrvPK stays zero.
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

		// Warm summaryCache now, so the next UI poll shows this peer without waiting for its own
		// Summary call.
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

// hypervisorBackgroundPollInterval is the cache refresh period. It must stay well under
// the peer's 90s idle timeout and the 3 minute cacheFreshWindow.
const hypervisorBackgroundPollInterval = 30 * time.Second

// cacheFreshWindow is how recently a visor must have answered to count as connected. It
// spans the 2 minute dmsg.StreamIdleTimeout plus redial and next poll.
const cacheFreshWindow = 3 * time.Minute

// runBackgroundSummaryPoll refreshes summaryCache until ctx ends, which also keeps peers
// from idling out. Failures are silent and left to getAllVisorsSummary.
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

// pollAllForCache calls Summary() on every peer concurrently and caches successes.
// A slow round does not pile up, since the ticker drops missed ticks.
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

// pushHypervisorWhitelist tells a new visor to trust this hypervisor's own hypervisors,
// so a super-hypervisor can reach it. It does nothing when there are none.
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

// warmSummaryCache calls Summary() on a new peer and caches the result. It runs
// synchronously, and failures are left to the next poll.
func (hv *Hypervisor) warmSummaryCache(pk cipher.PubKey, api visorapi.API) {
	if api == nil {
		return
	}
	// Before Summary, so the small reply does not queue behind its large one.
	hv.roundTripMeasure(pk, api)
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
	r.Use(hv.hostGuard)
	r.Use(frameGuard)
	loginLimited := loginLimit()

	if hv.visor != nil {
		if hv.visor.MasterLogger().GetLevel() == logging.DebugLevel || hv.visor.MasterLogger().GetLevel() == logging.TraceLevel {
			r.Use(hv.logRequests)
		}
	}
	r.Use(httputil.Recoverer)

	r.Use(httputil.SetLoggerMiddleware(hv.logger))

	r.Route("/", func(r *httputil.Router) {
		r.Route("/api", func(r *httputil.Router) {
			r.Use(httputil.Timeout(httpTimeout))

			// The /api routes are the JSON API of the Android app, the CLI, the
			// desk shell and the e2e tests. ui2 pages call ctx.API directly.
			r.Use(httputil.CompressMin(httputil.CompressMinBytes, 5))

			r.Get("/ping", hv.getPong())

			r.Get("/csrf", hv.getCsrf())

			r.Get("/user-exists", hv.users.UserExists())

			// Unauthenticated public key discovery for skybian first-boot autoconfig, gated softly by
			// the SW-Public header. It is registered only with EnablePKEndpoint.
			if hv.c.EnablePKEndpoint {
				r.Get("/pk", hv.getPK())
			}

			if hv.c.EnableAuth {
				r.Group(func(r *httputil.Router) {
					r.Use(hv.csrfGuard, loginLimited)
					r.Post("/create-account", hv.gateCreateAccount(hv.users.CreateAccount()))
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
				r.Get("/service-health", hv.getServiceHealth())
				// Proxy to a deployment service through FetchServiceData.
				r.Get("/svc-fetch", hv.getSvcFetch())
				r.Post("/network", hv.postNetwork())

				r.Get("/visors", hv.getVisors())
				r.Get("/visors-summary", hv.getAllVisorsSummary())
				r.Get("/network-view", hv.getNetworkView())
				r.Get("/visors/{pk}", hv.getVisor())
				r.Get("/visors/{pk}/summary", hv.getVisorSummary())
				r.Get("/visors/{pk}/health", hv.getHealth())
				hv.mailRoutes(r)
				hv.contactsRoutes(r)
				hv.ptyFsRoutes(r)
				hv.ptyWhitelistRoutes(r)
				r.Get("/visors/{pk}/apps", hv.getApps())
				r.Get("/visors/{pk}/apps/{app}", hv.getApp())
				r.Put("/visors/{pk}/apps/{app}", hv.putApp())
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
				r.Get("/visors/{pk}/routes", hv.getRoutes())
				r.Get("/visors/{pk}/route-mux", hv.getRouteMux())
				r.Get("/visors/{pk}/route-mux/apps", hv.getRouteMuxApps())
				r.Post("/visors/{pk}/restart", hv.restart())
				r.Get("/visors/{pk}/runtime-logs", hv.getRuntimeLogs())
				r.Get("/visors/{pk}/reward", hv.getRewardAddress())
				r.Put("/visors/{pk}/reward", hv.putRewardAddress())
				r.Delete("/visors/{pk}/reward", hv.deleteRewardAddress())

				// Skychat voice calls for the Android app, and the call levels for ui2.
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
			})
		})

		// dmsg-discovery proxy for visors pointed at this hypervisor. It is outside /api/ to
		// match the client paths, and has no auth because visors do not log in.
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

		// The notification stream is outside /api because that group's 30s timeout would cut a
		// long-lived SSE response. Auth is opted into explicitly.
		r.Route("/api/notifications", func(r *httputil.Router) {
			if hv.c.EnableAuth {
				r.Use(hv.users.Authorize)
			}

			r.Get("/stream", hv.getNotifyStream())
		})

		// Skychat reverse proxy, out of the /api group because its SSE live
		// feed is long-lived and the group's timeout cut it every 30 s.
		r.Group(func(r *httputil.Router) {
			if hv.c.EnableAuth {
				r.Use(hv.users.Authorize)
			}
			r.Use(hv.csrfGuard)
			r.HandleFunc("/api/visors/{pk}/skychat/proxy/{rest...}", hv.skychatProxyHandler())
		})

		// The browse-ws relay (api_browse_ws.go) is outside /api to avoid its timeout.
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
			r.Use(hv.csrfGuard)
			r.Post("/", hv.visor.serveBrowseStream)
		})

		// Call audio is outside /api, whose 30s timeout silently broke the stream. {pk} stays in
		// the path so the same auth and local-visor checks apply.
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

		// /ws carries the /api surface as messages. It is outside /api to avoid the 30s timeout,
		// and replayed requests still pass through /api's middleware.
		r.Group(func(r *httputil.Router) {
			if hv.c.EnableAuth {
				r.Use(hv.users.Authorize)
			}

			r.Get("/ws", hv.getAPIWebSocket())
		})

		// /tp/ws is a WebSocket skywire transport for pages served here. It authenticates by key
		// itself, and /api's timeout middleware is not an http.Hijacker.
		r.Get("/tp/ws", hv.getTransportWS())

		// /pair lets a tab without a session pair, with `skywire cli visor hv pair` as the one
		// time code fallback. See hypervisor_handlers_pair.go.
		r.Get("/pair/status", hv.getPairStatus())
		r.Post("/pair", hv.postPair())

		// tp-viz paths are outside /api, so give them Authorize here, since they can add and
		// remove transports. The status page is also behind the session.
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

		// Route visualizer page, mounted before the SPA catch-all.
		// See docs/design/route-visualizer.md.
		r.Get("/route-viz", hv.getRouteViz())
		r.Get("/route-viz/", hv.getRouteViz())

		// The server rendered htmx pages (pkg/visor/ui2), before the catch-all.
		hv.ui2Routes(r)

		// Embedded wallet and node proxy over dmsg, mounted before the UI catch-all. The proxy
		// fetches any URL, so it needs a session. See docs/design/gui-app-serving-modes.md.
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

		// Serve the dashboard UI, with the skynet/clearnet browse engine + native
		// launcher injected into index.html (and the browse.js / launcher assets).
		r.Get("/api/ui-version", hv.getUIVersion())
		hv.logUIRoot()
		r.Handle("/{rest...}", hv.uiHandler())
	})

	// /ws replays frames through this router. It is stored because routes are still being
	// registered when r is built.
	hv.wsMux.Store(muxRef{h: r})

	return r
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
	// SkynetFirstUIDialer tries skynet before dmsg, so the pty can ride a direct transport.
	// The remote visor listens for dmsgpty on both.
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
