// Package visor pkg/visor/cxo_subscription_manager.go c3-vis-core
// Visor shim over pkg/cxo/cxosub, re-exporting its types under visor names and wiring in the
// dmsg client and feed resolver.
package visor

import (
	"errors"
	"fmt"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxosub"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcurl"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// Re-exported types so existing pkg/visor callers keep working.
type (
	// CXOFeed identifies one upstream CXO publisher feed.
	CXOFeed = cxosub.Feed
	// CXOTab identifies a consumer of one or more CXO feeds.
	CXOTab = cxosub.Tab
	// CXOSubscriptionManager is the visor's alias for cxosub.Manager.
	CXOSubscriptionManager = cxosub.Manager
)

// Re-exported feed constants.
const (
	FeedTPDMetrics           = cxosub.FeedTPDMetrics
	FeedTPDUptime            = cxosub.FeedTPDUptime
	FeedSDServices           = cxosub.FeedSDServices
	FeedDMSGDClientsByServer = cxosub.FeedDMSGDClientsByServer
	FeedTPDAllTransports     = cxosub.FeedTPDAllTransports
	FeedTPDStats             = cxosub.FeedTPDStats
	FeedTPDRouting           = cxosub.FeedTPDRouting
	FeedARReach              = cxosub.FeedARReach
	FeedARBindings           = cxosub.FeedARBindings
	FeedTPDPerKey            = cxosub.FeedTPDPerKey
)

// Re-exported tab constants.
const (
	TabNetworkVisualizer = cxosub.TabNetworkVisualizer
	TabMetrics           = cxosub.TabMetrics
	TabUptime            = cxosub.TabUptime
	TabAutoconnect       = cxosub.TabAutoconnect
	TabCLIServices       = cxosub.TabCLIServices
	TabCLITransports     = cxosub.TabCLITransports
	TabRoutingPolicy     = cxosub.TabRoutingPolicy
	TabNetworkStats      = cxosub.TabNetworkStats
	TabTransportMetrics  = cxosub.TabTransportMetrics
	TabARResolve         = cxosub.TabARResolve
	TabNetworkView       = cxosub.TabNetworkView
)

// feedFirstSyncTimeout forwards to cxosub so the RPC fetch/refresh default
// timeout is per-feed (the all-transports feed needs longer than the rest).
var feedFirstSyncTimeout = cxosub.FeedFirstSyncTimeout

// CXOFeedString maps a feed constant to its stable string label. Kept as a
// visor-package alias for existing callers (helpers_test.go round-trips it).
var CXOFeedString = cxosub.FeedString

// CXOFeedFromString is the inverse of the feed string label. Kept as a
// visor-package alias for existing callers.
var CXOFeedFromString = cxosub.FeedFromString

// NewCXOSubscriptionManager builds a manager for the visor. interval <= 0 and nil log use
// defaults.
func NewCXOSubscriptionManager(v *Visor, interval time.Duration, log *logging.Logger) *CXOSubscriptionManager {
	return cxosub.NewManager(cxosub.Deps{
		Dmsg:     func() *dmsg.Client { return v.dmsgC },
		Dial:     v.cxoDial,
		FeedSpec: v.cxoFeedSpec,
		Log:      log,
	}, interval)
}

// CXOSubMgr lazily builds the manager, nil without a DMSG client. Every method on a nil
// manager is a safe no-op.
func (v *Visor) CXOSubMgr() *CXOSubscriptionManager {
	v.initLock.Lock()
	defer v.initLock.Unlock()
	if v.cxoSubMgr != nil {
		return v.cxoSubMgr
	}
	if v.dmsgC == nil {
		return nil
	}
	var interval time.Duration // 0 => cxosub default
	if v.conf != nil && v.conf.Hypervisor != nil {
		if d := time.Duration(v.conf.Hypervisor.CXOSubscribeInterval); d > 0 {
			interval = d
		}
	}
	v.cxoSubMgr = NewCXOSubscriptionManager(v, interval, v.MasterLogger().PackageLogger("cxo_subscription_manager"))
	return v.cxoSubMgr
}

// cxoFeedSpec returns a feed's (peerPK, dmsgPort, pathPrefix), erroring if the peer PK is
// not configured.
func (v *Visor) cxoFeedSpec(fk cxosub.Feed) (cipher.PubKey, uint16, string, error) {
	switch fk {
	case FeedTPDMetrics:
		pk, ok := tpdCXOPeer(v)
		if !ok {
			return cipher.PubKey{}, 0, "", errors.New("no TPD CXO peer (transport.discovery_dmsg unset)")
		}
		// "metrics/" covers per-day and legacy per-window leaves. It must match cxosub.FeedRoute.
		return pk, skyenv.DmsgTPDMetricsCXOPort, "metrics/", nil
	case FeedTPDUptime:
		pk, ok := tpdCXOPeer(v)
		if !ok {
			return cipher.PubKey{}, 0, "", errors.New("no TPD CXO peer (transport.discovery_dmsg unset)")
		}
		return pk, skyenv.DmsgTPDUptimeCXOPort, "uptimes/days/", nil
	case FeedSDServices:
		pk, ok := sdCXOPeer(v)
		if !ok {
			return cipher.PubKey{}, 0, "", errors.New("no SD CXO peer (launcher.service_discovery_dmsg unset)")
		}
		return pk, skyenv.DmsgSDServicesCXOPort, "services/", nil
	case FeedDMSGDClientsByServer:
		pk, ok := dmsgdCXOPeer(v)
		if !ok {
			return cipher.PubKey{}, 0, "", errors.New("no DMSG-D CXO peer (dmsg.discovery_dmsg unset)")
		}
		return pk, skyenv.DmsgDMSGDClientsByServerCXOPort, "clients-by-server/", nil
	case FeedTPDAllTransports:
		pk, ok := tpdCXOPeer(v)
		if !ok {
			return cipher.PubKey{}, 0, "", errors.New("no TPD CXO peer (transport.discovery_dmsg unset)")
		}
		return pk, skyenv.DmsgTPDAllTransportsCXOPort, "transports/all/", nil
	case FeedTPDPerKey:
		pk, ok := tpdCXOPeer(v)
		if !ok {
			return cipher.PubKey{}, 0, "", errors.New("no TPD CXO peer (transport.discovery_dmsg unset)")
		}
		return pk, skyenv.DmsgTPDPerKeyCXOPort, "perkey/", nil
	case FeedTPDStats:
		pk, ok := tpdCXOPeer(v)
		if !ok {
			return cipher.PubKey{}, 0, "", errors.New("no TPD CXO peer (transport.discovery_dmsg unset)")
		}
		return pk, skyenv.DmsgTPDStatsCXOPort, "stats/", nil
	case FeedTPDRouting:
		pk, ok := tpdCXOPeer(v)
		if !ok {
			return cipher.PubKey{}, 0, "", errors.New("no TPD CXO peer (transport.discovery_dmsg unset)")
		}
		return pk, skyenv.DmsgTPDRoutingCXOPort, "routing/", nil
	case FeedARReach:
		pk, ok := arBindCXOPeer(v)
		if !ok {
			return cipher.PubKey{}, 0, "", errors.New("no AR CXO peer (transport.address_resolver is not dmsg://)")
		}
		return pk, skyenv.DmsgARReachCXOPort, "reach/", nil
	case FeedARBindings:
		pk, ok := arBindCXOPeer(v)
		if !ok {
			return cipher.PubKey{}, 0, "", errors.New("no AR CXO peer (transport.address_resolver is not dmsg://)")
		}
		return pk, skyenv.DmsgARBindingsCXOPort, "", nil
	}
	return cipher.PubKey{}, 0, "", fmt.Errorf("unknown feed: %d", fk)
}

// sdCXOPeer gets the SD publisher PK from service_discovery_dmsg, else service_discovery,
// since dmsg-only configs set only the latter (#4566).
func sdCXOPeer(v *Visor) (cipher.PubKey, bool) {
	if v.conf.Launcher == nil {
		return cipher.PubKey{}, false
	}
	for _, raw := range []string{v.conf.Launcher.ServiceDiscDmsg, v.conf.Launcher.ServiceDisc} {
		if pk, ok := parseDmsgPeer(raw); ok {
			return pk, true
		}
	}
	return cipher.PubKey{}, false
}

// dmsgdCXOPeer gets the DMSG-D publisher PK from discovery_dmsg, else discovery, since
// dmsg-only configs set only the latter.
func dmsgdCXOPeer(v *Visor) (cipher.PubKey, bool) {
	if v.conf.Dmsg == nil {
		return cipher.PubKey{}, false
	}
	for _, raw := range []string{v.conf.Dmsg.DiscoveryDmsg, v.conf.Dmsg.Discovery} {
		if pk, ok := parseDmsgPeer(raw); ok {
			return pk, true
		}
	}
	return cipher.PubKey{}, false
}

func parseDmsgPeer(raw string) (cipher.PubKey, bool) {
	if raw == "" {
		return cipher.PubKey{}, false
	}
	var u dmsgcurl.URL
	if err := u.Fill(raw); err != nil {
		return cipher.PubKey{}, false
	}
	if u.Scheme != "dmsg" {
		return cipher.PubKey{}, false
	}
	return u.Addr.PK, true
}
