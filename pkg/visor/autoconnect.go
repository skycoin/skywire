// Package visor pkg/visor/autoconnect.go c3-vis-core
package visor

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/deployment/ar/arfeed"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/visor/visorcore"
)

// PublicServiceDelay defines the interval for checking service discovery and adding transports to public visors.
const PublicServiceDelay = 300 * time.Second

// initialAutoconnectDelay is the delay before the first autoconnect pass, enough for dmsg
// and transport clients to be up.
const initialAutoconnectDelay = 3 * time.Second

// browserAutoconnectRetry is the next pass delay for a browser visor below its swtr cap, so
// it does not sit on webrtc for minutes.
const browserAutoconnectRetry = 30 * time.Second

// ConnectFn provides a way to connect to remote service
type ConnectFn func(context.Context, cipher.PubKey) error

// Autoconnector continuously tries to connect to services
type Autoconnector interface {
	Run(context.Context, *Visor) error
}

type autoconnector struct {
	client         *servicedisc.HTTPClient
	maxConns       int
	log            *logging.Logger
	tm             *transport.Manager
	dmsgC          *dmsg.Client // for reachability probes
	visorIsPublic  bool
	clientPublicIP string

	// conn is the shared visorcore connector, which the wasm visor also uses.
	conn *visorcore.Connector
}

// MakeConnector returns a new connector that will try to connect to at most maxConns
// services
func MakeConnector(conf servicedisc.Config, maxConns int, tm *transport.Manager, dmsgC *dmsg.Client, httpC *http.Client, clientPublicIP string,
	log *logging.Logger, mLog *logging.MasterLogger) Autoconnector {
	// Extract just the IP from clientPublicIP (may include port)
	publicIP := clientPublicIP
	if host, _, err := net.SplitHostPort(publicIP); err == nil {
		publicIP = host
	}

	connector := &autoconnector{}
	connector.client = servicedisc.NewClient(log, mLog, conf, httpC, clientPublicIP)
	connector.maxConns = maxConns
	connector.log = log
	connector.tm = tm
	connector.dmsgC = dmsgC
	connector.clientPublicIP = publicIP
	connector.conn = &visorcore.Connector{
		Tm:    tm,
		DmsgC: dmsgC,
		Log:   log,
	}
	return connector
}

// isContextError reports whether err wraps context cancellation or deadline.
func isContextError(err error) bool {
	return errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded)
}

// Run implements Autoconnector interface
func (a *autoconnector) Run(ctx context.Context, v *Visor) (err error) {
	// Run the first pass soon after boot so a client visor reaches the mesh quickly.
	publicServiceTimer := time.NewTimer(initialAutoconnectDelay)
	defer publicServiceTimer.Stop()

	for {
		select {
		case <-ctx.Done():
			return context.Canceled
		case <-publicServiceTimer.C:
			publicServiceTimer.Reset(PublicServiceDelay)

			// Under resource pressure, dial nothing new once the visor has the two
			// transports it needs to stay reachable.
			if v.pressure.busy.Load() && len(a.tm.GetTransportsByLabel(transport.LabelAutomatic)) >= 2 {
				a.log.Debug("Under resource pressure, skipping autoconnect")
				continue
			}

			if v.meter.lean.Load() {
				a.log.Debug("Metered network, skipping autoconnect")
				continue
			}

			a.log.Infoln("Fetching public visors")

			// fetch public visors
			var addrs []cipher.PubKey
			addrs, err = a.fetchPubAddresses(ctx, v)
			if err != nil {
				a.log.Errorf("Cannot fetch public visors from service discovery: %s", err)
				v.isServicesHealthy.unset()
				v.isAutoconnectHealthy.unset()
				continue
			}
			v.isServicesHealthy.set()
			v.isAutoconnectHealthy.set()

			if len(addrs) == 0 {
				a.log.Debugln("No public visors in service discovery, trying TPD fallback")
				// Fallback: query TPD per-key-stats for well-connected visors
				fallbackAddrs, err := a.fetchFallbackVisors(ctx, v)
				if err != nil {
					a.log.WithError(err).Debug("TPD fallback failed")
					continue
				}
				if len(fallbackAddrs) == 0 {
					a.log.Debugln("No fallback visors found either")
					continue
				}
				a.log.WithField("count", len(fallbackAddrs)).Debug("Using TPD fallback visors")
				addrs = fallbackAddrs
			}

			a.log.WithField("public visors", len(addrs)).Debugln("Found")

			absent1 := a.filterDuplicates(addrs, a.tm.GetTransportsByLabel(transport.LabelAutomatic))

			// Autoconnect makes only direct transports, so honor the creation policy here and skip
			// denied phases.
			localSupportsSUDPH := a.tm.KnownNetwork(tptypes.SUDPH) && a.tm.CanCreateTransport(tptypes.SUDPH)
			localSupportsSTCPR := a.tm.KnownNetwork(tptypes.STCPR) && a.tm.CanCreateTransport(tptypes.STCPR)
			localSupportsSQUICR := a.tm.KnownNetwork(tptypes.QUIC) && a.tm.CanCreateTransport(tptypes.QUIC)            // QUIC(squicr): 3rd distinct carrier family for route diversity
			localSupportsWEBRTC := a.tm.KnownNetwork(tptypes.WEBRTC) && a.tm.CanCreateTransport(tptypes.WEBRTC)        // NAT-traversing (ICE/STUN); reaches more NAT types than sudph hole-punch
			localSupportsWT := a.tm.KnownNetwork(tptypes.WT) && a.tm.CanCreateTransport(tptypes.WT)                    // WT(swtr): HTTP/3 carrier — one of the three a browser visor can dial
			localSupportsWS := a.tm.KnownNetwork(tptypes.WS) && a.tm.CanCreateTransport(tptypes.WS) && wsPageAllowed() // WS(swsr): WebSocket riding the peer's stcpr port — but an HTTPS page blocks ws:// as mixed content, so don't waste the dials there
			if !localSupportsSUDPH && !localSupportsSTCPR && !localSupportsSQUICR &&
				!localSupportsWT && !localSupportsWS && !localSupportsWEBRTC {
				a.log.Warn("No supported network types available locally — skipping autoconnect cycle")
				continue
			}

			// Check if this visor is configured as public
			// This uses the same config flag that initPublicVisor uses to decide whether to register in SD
			visorIsPublic := v.conf.Public
			a.visorIsPublic = visorIsPublic
			if visorIsPublic {
				a.log.Debug("This visor is configured as public")
			}

			a.log.WithField("public", len(absent1)).Debugln("Public visors to connect to")

			// Phases: 1 STCPR, 2 QUIC and 2b SUDPH to public visors, 3 SUDPH to others, 4 WebRTC as last
			// resort.

			// Per-type dial caps: transport.autoconnect.max_per_type, else the
			// built-in ones (0 = none).
			const maxPublicVisors = 5 // Connect to up to 5 public visors
			const maxWEBRTC = 20      // Max WebRTC transports to other (webrtc-capable) visors
			ac := v.conf.AutoconnectSettings()
			capSTCPR := ac.Cap(string(tptypes.STCPR), 0)
			capSUDPH := ac.Cap(string(tptypes.SUDPH), 0)
			capSQUICR := ac.Cap(string(tptypes.QUIC), 0) // squicr also has a per-cycle budget, below
			capSWSR := ac.Cap(string(tptypes.WS), maxPublicVisors)
			capWEBRTC := ac.Cap(string(tptypes.WEBRTC), maxWEBRTC)
			// A visor without stcpr (a browser) has swtr as its best carrier, so it
			// holds as many of those as webrtc rather than the native handful.
			builtinSWTR := maxPublicVisors
			if !localSupportsSTCPR {
				builtinSWTR = maxWEBRTC
			}
			capSWTR := ac.Cap(string(tptypes.WT), builtinSWTR)

			// Every automatic transport blocks a duplicate dial, but only ones we dialed count toward
			// caps.
			countSTCPR := 0
			countSUDPH := 0
			countSQUICR := 0
			countWEBRTC := 0
			countSWTR := 0
			countSWSR := 0
			existingByPK := make(map[cipher.PubKey]map[tptypes.Type]bool)
			for _, autoconnTP := range a.tm.GetTransportsByLabel(transport.LabelAutomatic) {
				remotePK := autoconnTP.Remote()
				if existingByPK[remotePK] == nil {
					existingByPK[remotePK] = make(map[tptypes.Type]bool)
				}
				existingByPK[remotePK][autoconnTP.Type()] = true
				if !autoconnTP.Initiator() {
					continue
				}
				switch autoconnTP.Type() {
				case tptypes.STCPR:
					countSTCPR++
				case tptypes.SUDPH:
					countSUDPH++
				case tptypes.QUIC:
					countSQUICR++
				case tptypes.WEBRTC:
					countWEBRTC++
				case tptypes.WT:
					countSWTR++
				case tptypes.WS:
					countSWSR++
				}
			}

			// What the address resolver knows about reaching each peer, per type
			// (autoconnect_reach.go). Read once per cycle.
			reach := a.loadReach(ctx, v)
			selfNAT := v.selfNAT()

			// limit returns a phase's maxCount from perCycle, the type cap and max_total, ok false when
			// the total is used up.
			used := func() int {
				return countSTCPR + countSUDPH + countSQUICR + countWEBRTC + countSWTR + countSWSR
			}
			limit := func(capT, count, perCycle int) (int, bool) {
				m := 0
				if perCycle > 0 {
					m = count + perCycle
				}
				if capT > 0 && (m == 0 || capT < m) {
					m = capT
				}
				if ac.MaxTotal > 0 {
					left := ac.MaxTotal - used()
					if left <= 0 {
						return 0, false
					}
					if m == 0 || count+left < m {
						m = count + left
					}
				}
				return m, true
			}

			// Track which public visors we connect to
			connectedPublicVisors := make([]cipher.PubKey, 0, maxPublicVisors)

			// Public visors are dialed in preference order, stcpr, squicr, then sudph. A black-holed
			// sudph must not stop a peer getting the others.
			autoTPs := a.tm.GetTransportsByLabel(transport.LabelAutomatic)
			// siteSkipped are the peers the site limit leaves to their siblings.
			siteSkipped := map[cipher.PubKey]bool{}

			// Phase 1: STCPR to every public visor that lacks one.
			if n, ok := limit(capSTCPR, countSTCPR, 0); localSupportsSTCPR && ok {
				a.log.Debug("Phase 1: Connecting to public visors via STCPR")
				phase1, err := a.connectByReach(ctx, v.conf.PK, a.filterDuplicatesOfType(addrs, tptypes.STCPR, autoTPs), tptypes.STCPR,
					existingByPK, reach, selfNAT, n, countSTCPR, 0, true)
				if err != nil {
					return err
				}
				countSTCPR += phase1.Count
				connectedPublicVisors = phase1.Connected
			} else {
				// Without stcpr (browser), every unreached public visor, even one on webrtc or dmsg, is a
				// WT/WS candidate dialed by reach verdict.
				direct := map[cipher.PubKey]bool{}
				for _, tp := range autoTPs {
					if t := tp.Type(); t != tptypes.WEBRTC && t != tptypes.DMSG {
						direct[tp.Remote()] = true
					}
				}
				for _, pk := range visorcore.ShufflePubKeys(addrs) {
					if pk != v.conf.PK && !direct[pk] {
						connectedPublicVisors = append(connectedPublicVisors, pk)
					}
				}
			}

			// Phase 2: QUIC to public visors that lack one, budgeted per cycle.
			if n, ok := limit(capSQUICR, countSQUICR, maxPublicVisors); localSupportsSQUICR && ok {
				a.log.Debug("Phase 2: Connecting to public visors via QUIC (squicr)")
				phase2, err := a.connectByReach(ctx, v.conf.PK, a.filterDuplicatesOfType(addrs, tptypes.QUIC, autoTPs), tptypes.QUIC,
					existingByPK, reach, selfNAT, n, countSQUICR, 0, false)
				if err != nil {
					return err
				}
				countSQUICR += phase2.Count
			}

			// Phase 2b: SUDPH to public visors that still have NO direct transport
			// after the stcpr and squicr phases (re-read: those phases just added some).
			if n, ok := limit(capSUDPH, countSUDPH, 0); localSupportsSUDPH && ok {
				a.log.Debug("Phase 2b: Connecting to direct-unreachable public visors via SUDPH")
				targets, skipped := a.filterBySite(v, tptypes.SUDPH, a.filterDuplicates(addrs, a.tm.GetTransportsByLabel(transport.LabelAutomatic)), reach)
				for pk := range skipped {
					siteSkipped[pk] = true
				}
				phase2b, err := a.connectByReach(ctx, v.conf.PK, targets, tptypes.SUDPH,
					existingByPK, reach, selfNAT, n, countSUDPH, reachExplorePerCycle, false)
				if err != nil {
					return err
				}
				countSUDPH += phase2b.Count
			}

			// Phase 3: SUDPH to other visors the reach feed lists. connectByReach drops unreachable NATs
			// and dials recent successes first.
			sudphPeers, skipped := a.filterBySite(v, tptypes.SUDPH, a.nonPublicPeers(v.conf.PK, reachPeers(reach, arfeed.TypeSUDPH), addrs), reach)
			for pk := range skipped {
				siteSkipped[pk] = true
			}
			if n, ok := limit(capSUDPH, countSUDPH, 0); localSupportsSUDPH && !visorIsPublic && len(sudphPeers) > 0 && ok {
				a.log.Debug("Phase 3: Connecting to other visors via SUDPH")
				phase3, err := a.connectByReach(ctx, v.conf.PK, sudphPeers, tptypes.SUDPH,
					existingByPK, reach, selfNAT, n, countSUDPH, reachExplorePerCycle, false)
				if err != nil {
					return err
				}
				countSUDPH += phase3.Count
			}

			// Phase 3b: WT then WS to public visors with no direct transport, the carriers a browser
			// visor can dial.
			if localSupportsWT || localSupportsWS {
				hasDirectTP := map[cipher.PubKey]bool{}
				hasLink := map[cipher.PubKey]bool{}
				for _, tp := range a.tm.GetTransportsByLabels(transport.LabelAutomatic, transport.LabelUser, transport.LabelSkycoin) {
					switch tp.Type() {
					case tptypes.WEBRTC, tptypes.DMSG:
						// below swtr, but a peer the visor already reaches is one
						// to move up
						hasLink[tp.Remote()] = true
					default:
						if tp.Entry.Label == transport.LabelAutomatic {
							hasDirectTP[tp.Remote()] = true
						}
					}
				}
				// Peers reached over webrtc or dmsg get their own pass first, or a browser visor's host
				// would rarely be picked.
				var known, wtwsTargets []cipher.PubKey
				for _, pk := range connectedPublicVisors {
					switch {
					case hasDirectTP[pk]:
					case hasLink[pk]:
						known = append(known, pk)
						wtwsTargets = append(wtwsTargets, pk)
					default:
						wtwsTargets = append(wtwsTargets, pk)
					}
				}
				if len(wtwsTargets) > 0 && localSupportsWT {
					a.log.Debug("Phase 3b: Connecting to direct-unreachable public visors via WT (swtr)")
					for _, targets := range [][]cipher.PubKey{known, wtwsTargets} {
						var pending []cipher.PubKey
						for _, pk := range targets {
							if !hasDirectTP[pk] {
								pending = append(pending, pk)
							}
						}
						if len(pending) == 0 {
							continue
						}
						n, ok := limit(capSWTR, countSWTR, 0)
						if !ok {
							break
						}
						phaseWT, err := a.connectByReach(ctx, v.conf.PK, pending, tptypes.WT,
							existingByPK, reach, selfNAT, n, countSWTR, reachExplorePerCycle, false)
						if err != nil {
							return err
						}
						countSWTR += phaseWT.Count
						for _, pk := range phaseWT.Connected {
							hasDirectTP[pk] = true
						}
					}
				}
				if localSupportsWS {
					var wsTargets []cipher.PubKey
					for _, pk := range wtwsTargets {
						if !hasDirectTP[pk] {
							wsTargets = append(wsTargets, pk)
						}
					}
					if n, ok := limit(capSWSR, countSWSR, 0); len(wsTargets) > 0 && ok {
						a.log.Debug("Phase 3c: Connecting to direct-unreachable public visors via WS (swsr)")
						phaseWS, err := a.connectByReach(ctx, v.conf.PK, wsTargets, tptypes.WS,
							existingByPK, reach, selfNAT, n, countSWSR, reachExplorePerCycle, false)
						if err != nil {
							return err
						}
						countSWSR += phaseWS.Count
					}
				}
			}

			// Phase 4: WebRTC, heavy, only for peers no direct carrier reached (dmsg does not count) and
			// that can pair with us (autoconnect_reach.go).
			if localSupportsWEBRTC {
				hasDirect := map[cipher.PubKey]bool{}
				hasWebRTC := map[cipher.PubKey]bool{}
				for _, tp := range a.tm.GetTransportsByLabel(transport.LabelAutomatic) {
					switch tp.Type() {
					case tptypes.WEBRTC:
						hasWebRTC[tp.Remote()] = true
					case tptypes.DMSG:
						// dmsg is the relay baseline, not a direct path — ignore
					default:
						hasDirect[tp.Remote()] = true
					}
				}
				var webrtcTargets []cipher.PubKey
				for _, pk := range connectedPublicVisors {
					if !hasDirect[pk] && !hasWebRTC[pk] && !siteSkipped[pk] {
						webrtcTargets = append(webrtcTargets, pk)
					}
				}
				for _, pk := range a.nonPublicPeers(v.conf.PK, reachPeers(reach, arfeed.TypeWEBRTC), addrs) {
					if !hasDirect[pk] && !hasWebRTC[pk] && !siteSkipped[pk] {
						webrtcTargets = append(webrtcTargets, pk)
					}
				}
				webrtcTargets, _ = a.filterBySite(v, tptypes.WEBRTC, webrtcTargets, reach)
				if n, ok := limit(capWEBRTC, countWEBRTC, 0); len(webrtcTargets) > 0 && ok {
					a.log.Debug("Phase 4: WebRTC fallback to direct-unreachable visors")
					phase4, err := a.connectByReach(ctx, v.conf.PK, webrtcTargets, tptypes.WEBRTC,
						existingByPK, reach, selfNAT, n, countWEBRTC, reachExplorePerCycle, false)
					if err != nil {
						return err
					}
					countWEBRTC += phase4.Count
				}
			}

			a.log.WithField("stcpr", countSTCPR).WithField("sudph", countSUDPH).
				WithField("squicr", countSQUICR).
				WithField("webrtc", countWEBRTC).
				WithField("swtr", countSWTR).WithField("swsr", countSWSR).
				WithField("public_visors", len(connectedPublicVisors)).
				Debug("Public autoconnect cycle completed")
			if !localSupportsSTCPR && localSupportsWT && (capSWTR == 0 || countSWTR < capSWTR) {
				publicServiceTimer.Reset(browserAutoconnectRetry)
			}
		}
	}
}

func (a *autoconnector) fetchPubAddresses(ctx context.Context, v *Visor) ([]cipher.PubKey, error) {
	// Use the CXO snapshot of SD first. AcquireFor starts its cycle and the grace period lets
	// the next tick reuse it.
	if mgr := v.CXOSubMgr(); mgr != nil {
		mgr.AcquireFor(TabAutoconnect)
		defer mgr.ReleaseFor(TabAutoconnect)
		if pks := pubVisorsFromCXOSnapshot(mgr); len(pks) > 0 {
			a.log.WithField("count", len(pks)).Debug("Autoconnect: resolved public visors from CXO snapshot")
			return pks, nil
		}
	}

	// HTTP SD is only a fallback. With none configured there is no client, so return.
	if !a.client.Configured() {
		a.log.Debug("Autoconnect: HTTP service discovery not configured; relying on CXO snapshot only")
		return nil, nil
	}
	var services []servicedisc.Service
	// Keep retries bounded. The default retries forever, so a dead SD would wedge the whole
	// autoconnect loop.
	retrier := netutil.NewRetrier(a.log, time.Second, 5*time.Second, 3, netutil.DefaultFactor)
	fetch := func() (err error) {
		fctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		services, err = a.client.Services(fctx, a.maxConns, "", "")
		return err
	}
	if err := retrier.Do(ctx, fetch); err != nil {
		return nil, err
	}
	pks := make([]cipher.PubKey, len(services))
	for i, service := range services {
		pks[i] = service.Addr.PubKey()
	}
	return pks, nil
}

// pubVisorsFromCXOSnapshot returns visor PKs from the SD snapshot, nil if missing (use HTTP)
// and empty if it has none.
func pubVisorsFromCXOSnapshot(mgr *CXOSubscriptionManager) []cipher.PubKey {
	var pks []cipher.PubKey
	mgr.Walk(FeedSDServices, "services/visor/", func(path string, body []byte) bool {
		// Batched per-type leaf: services/visor/all.
		if strings.HasSuffix(path, "/all") {
			for _, svc := range decodeServicesBatch(body) {
				pks = append(pks, svc.Addr.PubKey())
			}
			return true
		}
		// Legacy per-service leaf: services/visor/<pk>/entry.
		if !strings.HasSuffix(path, "/entry") {
			return true
		}
		core := strings.TrimSuffix(strings.TrimPrefix(path, "services/visor/"), "/entry")
		if core == "" {
			return true
		}
		var pk cipher.PubKey
		if err := pk.Set(core); err != nil {
			return true
		}
		pks = append(pks, pk)
		return true
	})
	return pks
}

// return public keys from pks that are absent in given list of transports
func (a *autoconnector) filterDuplicates(pks []cipher.PubKey, trs []*transport.ManagedTransport) []cipher.PubKey {
	var absent []cipher.PubKey
	for _, pk := range pks {
		found := false
		for _, tr := range trs {
			if tr.Entry.ContainsEdge(pk) {
				found = true
				break
			}
		}
		if !found {
			absent = append(absent, pk)
		}
	}
	return absent
}

// fetchFallbackVisors finds visors with at least minFallbackTransports in TPD stats when SD
// has no public visors.
func (a *autoconnector) fetchFallbackVisors(ctx context.Context, v *Visor) ([]cipher.PubKey, error) {
	const minFallbackTransports = 5 // Visors with >= 5 transports are considered well-connected

	tpD := v.tpDiscClient()
	if tpD == nil {
		return nil, errors.New("transport discovery client not available")
	}

	perKeyStats, err := tpD.GetAllTransportsPerKeyStats(ctx)
	if err != nil {
		return nil, err
	}

	var candidates []cipher.PubKey
	for pkHex, counts := range perKeyStats {
		total, ok := counts["total"]
		if !ok || total < minFallbackTransports {
			continue
		}

		// Skip self
		var pk cipher.PubKey
		if err := pk.UnmarshalText([]byte(pkHex)); err != nil {
			continue
		}
		if pk == v.conf.PK {
			continue
		}

		candidates = append(candidates, pk)
	}

	a.log.WithField("candidates", len(candidates)).
		Debug("Found fallback visor candidates from TPD per-key-stats")

	return candidates, nil
}

// nonPublicPeers drops public visors, this visor and peers that already have an automatic
// transport.
func (a *autoconnector) nonPublicPeers(self cipher.PubKey, candidates map[cipher.PubKey]struct{}, public []cipher.PubKey) []cipher.PubKey {
	if len(candidates) == 0 {
		return nil
	}
	skip := make(map[cipher.PubKey]struct{}, len(public)+1)
	skip[self] = struct{}{}
	for _, pk := range public {
		skip[pk] = struct{}{}
	}
	pks := make([]cipher.PubKey, 0, len(candidates))
	for pk := range candidates {
		if _, s := skip[pk]; !s {
			pks = append(pks, pk)
		}
	}
	return a.filterDuplicates(pks, a.tm.GetTransportsByLabel(transport.LabelAutomatic))
}

// filterDuplicatesOfType returns the pks that have no transport of type t in trs.
func (a *autoconnector) filterDuplicatesOfType(pks []cipher.PubKey, t tptypes.Type, trs []*transport.ManagedTransport) []cipher.PubKey {
	var absent []cipher.PubKey
	for _, pk := range pks {
		found := false
		for _, tr := range trs {
			if tr.Entry.Type == t && tr.Entry.ContainsEdge(pk) {
				found = true
				break
			}
		}
		if !found {
			absent = append(absent, pk)
		}
	}
	return absent
}
