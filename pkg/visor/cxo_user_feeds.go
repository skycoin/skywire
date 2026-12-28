// Package visor pkg/visor/cxo_user_feeds.go c3-vis-core
// Registry of user CXO feeds, listed at the logserver's /feeds. The system feed holds
// DmsgCXOPort and user feeds may not use reserved ports.
package visor

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cxo/feedlist"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skychat/pairing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/telemetrywire"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// systemCXOFeedName is the telemetry feed's name, reserved against user feeds.
const systemCXOFeedName = "stats"

// tplistCXOFeedName is the name of the transport list feed on DmsgVisorTPListCXOPort.
const tplistCXOFeedName = "tp-list"

// cxoUserFeed wraps a treestore.Publisher with the metadata needed for
// /feeds discovery and clean teardown.
type cxoUserFeed struct {
	name        string
	port        uint16
	description string
	pub         *treestore.Publisher
}

// reservedDmsgPorts lists ports held by visor subsystems. It is a static table, so add every
// new system port in skyenv here.
func reservedDmsgPorts() map[uint16]string {
	return map[uint16]string{
		skyenv.DmsgCtrlPort:                  "dmsgctrl",
		skyenv.DmsgPingPort:                  "dmsg-ping",
		skyenv.DmsgPtyPort:                   "dmsgpty",
		skyenv.DmsgSetupPort:                 "setup-node",
		skyenv.DmsgHypervisorPort:            "hypervisor-rpc",
		skyenv.DmsgTransportSetupPort:        "transport-setup",
		skyenv.DmsgTransportSetupServicePort: "transport-setup-service",
		skyenv.DmsgGRPCPort:                  "grpc",
		skyenv.DmsgCXOPort:                   "stats", // system CXO feed
		80:                                   "dmsg-http",
		DmsgForwardProxyPort:                 "dmsg-forward-proxy",
		skyenv.DmsgDHTPort:                   "dht",
		skyenv.DmsgAwaitSetupPort:            "await-setup",
		skyenv.SkychatGroupProbePort:         "skychat-group-probe",
	}
}

// RegisterCXOFeed starts a user feed on dmsgPort. It is idempotent on name and port and
// errors on any conflict.
func (v *Visor) RegisterCXOFeed(name string, dmsgPort uint16, description string) error {
	if name == "" {
		return errors.New("cxo feed: name required")
	}
	if name == systemCXOFeedName {
		return fmt.Errorf("cxo feed: name %q reserved for the system telemetry feed", name)
	}
	if dmsgPort == 0 {
		return errors.New("cxo feed: dmsg port required")
	}
	if used, ok := reservedDmsgPorts()[dmsgPort]; ok {
		return fmt.Errorf("cxo feed: dmsg port %d reserved for %s", dmsgPort, used)
	}
	// Ports in the chat pair range would shadow a pair's CXO node and fail silently.
	if dmsgPort >= pairing.PortBase && dmsgPort < pairing.PortBase+pairing.PortSpan {
		return fmt.Errorf("cxo feed: dmsg port %d reserved for chat-pair feeds (range [%d, %d))",
			dmsgPort, pairing.PortBase, pairing.PortBase+pairing.PortSpan)
	}
	if v.dmsgC == nil {
		return errors.New("cxo feed: dmsg client not available")
	}

	v.cxoUserFeedsMu.Lock()
	defer v.cxoUserFeedsMu.Unlock()

	if v.cxoUserFeeds == nil {
		v.cxoUserFeeds = make(map[string]*cxoUserFeed)
	}
	if existing, ok := v.cxoUserFeeds[name]; ok {
		if existing.port != dmsgPort {
			return fmt.Errorf("cxo feed %q already registered on port %d", name, existing.port)
		}
		if description != "" && existing.description != description {
			existing.description = description
		}
		return nil
	}
	for _, fd := range v.cxoUserFeeds {
		if fd.port == dmsgPort {
			return fmt.Errorf("cxo feed: dmsg port %d already used by feed %q", dmsgPort, fd.name)
		}
	}

	log := v.MasterLogger().PackageLogger("cxo_user_feed:" + name)
	dataDir, inMemDB := cxoPubStorage(filepath.Join(v.conf.LocalPath, "cxo-user-feeds", name))
	// Coalesce over 10s like the stats publisher, which cuts bbolt commits.
	pub, err := treestore.NewWithDMSG(dmsgcxo.Network{Client: v.dmsgC}, v.conf.SK, treestore.PubConfig{
		BatchWindow: 10 * time.Second,
		Logger:      log,
		DataDir:     dataDir,
		InMemoryDB:  inMemDB,
		DmsgPort:    dmsgPort,
		// CXDS is a content-addressed cache refed on restart, so skipping sync is safe.
		NoSyncCXDS: true,
	})
	if err != nil {
		return fmt.Errorf("cxo feed %q: start publisher: %w", name, err)
	}
	v.cxoUserFeeds[name] = &cxoUserFeed{
		name:        name,
		port:        dmsgPort,
		description: description,
		pub:         pub,
	}
	log.WithField("port", dmsgPort).WithField("data_dir", dataDir).
		Info("CXO user feed registered")
	return nil
}

// UnregisterCXOFeed stops a user feed. The system feed is refused and unknown names are a
// no-op.
func (v *Visor) UnregisterCXOFeed(name string) error {
	if name == systemCXOFeedName {
		return fmt.Errorf("cxo feed: cannot unregister system feed %q", name)
	}
	v.cxoUserFeedsMu.Lock()
	feed, ok := v.cxoUserFeeds[name]
	if ok {
		delete(v.cxoUserFeeds, name)
	}
	v.cxoUserFeedsMu.Unlock()
	if !ok {
		return nil
	}
	if err := feed.pub.Close(); err != nil {
		return fmt.Errorf("cxo feed %q: close: %w", name, err)
	}
	v.log.WithField("name", name).Info("CXO user feed unregistered")
	return nil
}

// ListCXOFeeds implements logserver.CXOFeedsLister with the system and user feeds, sorted by
// port.
func (v *Visor) ListCXOFeeds() []feedlist.Entry {
	out := []feedlist.Entry{
		{
			Name:        systemCXOFeedName,
			DmsgPort:    skyenv.DmsgCXOPort,
			Description: "visor self-tracking telemetry (transports, uptime, services)",
			System:      true,
		},
	}
	v.cxoUserFeedsMu.Lock()
	for _, fd := range v.cxoUserFeeds {
		out = append(out, feedlist.Entry{
			Name:        fd.name,
			DmsgPort:    fd.port,
			Description: fd.description,
		})
	}
	v.cxoUserFeedsMu.Unlock()
	// Stable order: system feed first (it's appended first), then user
	// feeds in port order so listing diffs are deterministic.
	if len(out) > 2 {
		sortFeedsByPort(out[1:])
	}
	return out
}

// setSystemCXOPub retains the telemetry/tp-list feed publisher so
// CXOFeedStates can read its live PublishState. Called once by initStats.
func (v *Visor) setSystemCXOPub(pub *treestore.Publisher) {
	v.cxoUserFeedsMu.Lock()
	v.systemCXOPub = pub
	v.cxoUserFeedsMu.Unlock()
}

// setTPDLeafPubReason records why no transport list publisher was installed, for `visor
// state`. Guarded by cxoUserFeedsMu.
func (v *Visor) setTPDLeafPubReason(reason string) {
	v.cxoUserFeedsMu.Lock()
	v.tpdLeafPubReason = reason
	v.cxoUserFeedsMu.Unlock()
}

// tpdLeafPublisherState reports the live wiring of the CXO tp-list
// publisher for the state snapshot.
func (v *Visor) tpdLeafPublisherState() *visorapi.TPDLeafPublisherState {
	st := &visorapi.TPDLeafPublisherState{}
	if v.tpM != nil {
		st.Wired = v.tpM.TPDLeafPublisherSet()
	}
	if st.Wired {
		st.Announce = v.tpdAnnounce.state()
		return st
	}
	v.cxoUserFeedsMu.Lock()
	st.Reason = v.tpdLeafPubReason
	v.cxoUserFeedsMu.Unlock()
	if st.Reason == "" {
		st.Reason = "stats module has not completed init (or its init failed)"
	}
	return st
}

// setRegCXOPub retains the registration-over-CXO publisher so its gating
// (allowlist + denied subscribers) shows up in `skywire cli visor state`.
func (v *Visor) setRegCXOPub(pub *treestore.Publisher) {
	v.cxoUserFeedsMu.Lock()
	v.regCXOPub = pub
	v.cxoUserFeedsMu.Unlock()
}

// setSDRegCXOPub keeps the SD registration publisher so `visor state` shows its gating.
func (v *Visor) setSDRegCXOPub(pub *treestore.Publisher) {
	v.cxoUserFeedsMu.Lock()
	v.sdRegCXOPub = pub
	v.cxoUserFeedsMu.Unlock()
}

// setTPListCXOPub keeps the tp-list publisher for CXOFeedStates. nil means the combined feed
// fallback.
func (v *Visor) setTPListCXOPub(pub *treestore.Publisher) {
	v.cxoUserFeedsMu.Lock()
	v.tplistCXOPub = pub
	v.cxoUserFeedsMu.Unlock()
}

// currentLeafStats classifies each telemetry leaf row as live or dead by liveIDs.
func currentLeafStats(pub *treestore.Publisher, liveIDs map[uuid.UUID]struct{}) visorapi.CurrentLeafStats {
	var st visorapi.CurrentLeafStats
	pub.Walk("transports", func(path string, value []byte) bool {
		if _, ok := telemetryShardOfPath(path); !ok {
			return true
		}
		_, entries, err := telemetrywire.DecodeShard(value)
		if err != nil {
			return true
		}
		for _, e := range entries {
			st.Total++
			if _, live := liveIDs[e.ID]; live {
				st.Live++
			} else {
				st.Dead++
			}
		}
		return true
	})
	return st
}

// feedGating returns a publisher's allowlist (nil means open) and denied subscribers.
func feedGating(pub *treestore.Publisher) (allow []string, denied []visorapi.DeniedSubscriber) {
	if pub == nil {
		return nil, nil
	}
	for _, pk := range pub.Allowlist() {
		allow = append(allow, pk.Hex())
	}
	for _, d := range pub.Denied() {
		denied = append(denied, visorapi.DeniedSubscriber{
			PK:     d.PK.Hex(),
			Count:  d.Count,
			LastAt: time.Unix(0, d.LastNanos),
		})
	}
	return allow, denied
}

func (v *Visor) CXOFeedStates() []visorapi.CXOFeedState {
	v.cxoUserFeedsMu.Lock()
	sysPub := v.systemCXOPub
	tplistPub := v.tplistCXOPub
	regPub := v.regCXOPub
	sdRegPub := v.sdRegCXOPub
	registrations := append([]string(nil), v.systemFeedServices...)
	users := make([]*cxoUserFeed, 0, len(v.cxoUserFeeds))
	for _, fd := range v.cxoUserFeeds {
		users = append(users, fd)
	}
	v.cxoUserFeedsMu.Unlock()

	var out []visorapi.CXOFeedState
	if sysPub != nil {
		// Dead leaves bloat the telemetry feed and starve TPD's Root fill.
		cls := currentLeafStats(sysPub, liveTransportIDs(v))
		allow, denied := feedGating(sysPub)
		out = append(out, visorapi.CXOFeedState{
			Name:          systemCXOFeedName,
			Port:          skyenv.DmsgCXOPort,
			PublishState:  sysPub.PublishState(),
			CurrentLeaves: &cls,
			Allowlist:     allow,
			Denied:        denied,
			Registrations: registrations,
		})
	}
	// The tp-list feed is nil when initStats used the combined feed.
	if tplistPub != nil {
		allow, denied := feedGating(tplistPub)
		out = append(out, visorapi.CXOFeedState{
			Name:         tplistCXOFeedName,
			Port:         skyenv.DmsgVisorTPListCXOPort,
			PublishState: tplistPub.PublishState(),
			Allowlist:    allow,
			Denied:       denied,
		})
	}
	// The registration-over-CXO feed. Surfacing its denied list is the
	// only way to see a dmsg-discovery whose subscribe is being refused.
	if regPub != nil {
		allow, denied := feedGating(regPub)
		out = append(out, visorapi.CXOFeedState{
			Name:         "registration",
			Port:         skyenv.DmsgDMSGDRegistrationCXOPort,
			PublishState: regPub.PublishState(),
			Allowlist:    allow,
			Denied:       denied,
		})
	}
	// A refused service-discovery subscribe only shows up in this feed's state.
	if sdRegPub != nil {
		allow, denied := feedGating(sdRegPub)
		out = append(out, visorapi.CXOFeedState{
			Name:         "sd_registration",
			Port:         skyenv.DmsgVisorSDRegCXOPort,
			PublishState: sdRegPub.PublishState(),
			Allowlist:    allow,
			Denied:       denied,
		})
	}
	for _, fd := range users {
		if fd.pub == nil {
			continue
		}
		allow, denied := feedGating(fd.pub)
		out = append(out, visorapi.CXOFeedState{
			Name:         fd.name,
			Port:         fd.port,
			PublishState: fd.pub.PublishState(),
			Allowlist:    allow,
			Denied:       denied,
		})
	}
	return out
}

// closeAllCXOUserFeeds stops every user feed. Called from the visor
// close stack on shutdown.
func (v *Visor) closeAllCXOUserFeeds() error {
	v.cxoUserFeedsMu.Lock()
	feeds := v.cxoUserFeeds
	v.cxoUserFeeds = nil
	v.cxoUserFeedsMu.Unlock()

	var firstErr error
	for name, fd := range feeds {
		if err := fd.pub.Close(); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("cxo feed %q close: %w", name, err)
		}
	}
	return firstErr
}

func sortFeedsByPort(feeds []feedlist.Entry) {
	for i := 1; i < len(feeds); i++ {
		for j := i; j > 0 && feeds[j-1].DmsgPort > feeds[j].DmsgPort; j-- {
			feeds[j-1], feeds[j] = feeds[j], feeds[j-1]
		}
	}
}

// initCXOUserFeeds wires the registry after initStats, when lsAPI exists. Feeds are added by
// RPC.
func initCXOUserFeeds(_ context.Context, v *Visor, log *logging.Logger) error {
	v.initLock.RLock()
	lsAPI := v.logServer.api
	v.initLock.RUnlock()
	if lsAPI != nil {
		lsAPI.SetCXOFeedsLister(v)
	}
	v.pushCloseStack("cxo_user_feeds", v.closeAllCXOUserFeeds)
	log.Debug("CXO user-feed registry ready")
	return nil
}
