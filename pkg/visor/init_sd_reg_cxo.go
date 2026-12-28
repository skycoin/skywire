// Package visor pkg/visor/init_sd_reg_cxo.go c3-vis-core
// Publishes all live SD entries as one CXO leaf the SD ingests, saving heartbeats over
// HTTP. A stopped service is just absent and expires by TTL.
package visor

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	"github.com/skycoin/skywire/pkg/cxo/sysfeed"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// sdRegLeafPath is the one leaf with the whole service set, so the Root fills in one
// round trip.
const sdRegLeafPath = "services"

// sdRegBatchVersion is the leaf body's wire version. Bump it on any breaking change.
const sdRegBatchVersion = 1

// sdRegBatchWindow coalesces set changes, such as the startup burst, into one publish.
const sdRegBatchWindow = 5 * time.Second

// sdEntryMirror holds the live SD entries of all apps as a servicedisc.EntrySink. Entries
// accumulate before the publisher exists and are flushed when attached.
type sdEntryMirror struct {
	mu      sync.Mutex
	entries map[string]servicedisc.Service
	pub     regLeafSink
	log     *logging.Logger
	// healthy reports whether the SD is keeping the entries alive over CXO
	// (see cxoKeepaliveHealthy); nil until the feed runs.
	healthy atomic.Pointer[func() (bool, uint64)]
}

var _ servicedisc.KeepaliveSink = (*sdEntryMirror)(nil)

func newSDEntryMirror() *sdEntryMirror {
	return &sdEntryMirror{entries: make(map[string]servicedisc.Service)}
}

// sdEntryKey is (type, addr), matching SD's store key.
func sdEntryKey(e servicedisc.Service) string {
	return e.Type + "|" + e.Addr.String()
}

// PutEntry records a service entry the SD accepted and republishes the set.
// Implements servicedisc.EntrySink.
func (m *sdEntryMirror) PutEntry(entry servicedisc.Service) {
	if m == nil || entry.Type == "" || entry.Addr.PubKey().Null() {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries[sdEntryKey(entry)] = entry
	m.flushLocked()
}

// DelEntry drops an entry and republishes, since absence is the deregistration.
// It implements servicedisc.EntrySink.
func (m *sdEntryMirror) DelEntry(entry servicedisc.Service) {
	if m == nil || entry.Type == "" {
		return
	}
	key := sdEntryKey(entry)
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.entries[key]; !ok {
		return
	}
	delete(m.entries, key)
	m.flushLocked()
}

// KeepaliveHealthy implements servicedisc.KeepaliveSink, letting SD clients skip
// unchanged heartbeats while healthy.
func (m *sdEntryMirror) KeepaliveHealthy() (bool, uint64) {
	if m == nil {
		return false, 0
	}
	fn := m.healthy.Load()
	if fn == nil {
		return false, 0
	}
	return (*fn)()
}

// setKeepalive installs (or, with nil, clears) the keepalive predicate.
func (m *sdEntryMirror) setKeepalive(fn func() (bool, uint64)) {
	if fn == nil {
		m.healthy.Store(nil)
		return
	}
	m.healthy.Store(&fn)
}

// setPublisher attaches or detaches (nil) the publisher and flushes the current set.
func (m *sdEntryMirror) setPublisher(pub regLeafSink, log *logging.Logger) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pub = pub
	m.log = log
	if pub != nil {
		m.flushLocked()
	}
}

// flushLocked writes the live set to the leaf, or deletes it when empty.
// The caller holds m.mu.
func (m *sdEntryMirror) flushLocked() {
	if m.pub == nil {
		return
	}
	if len(m.entries) == 0 {
		if err := m.pub.Delete(sdRegLeafPath); err != nil && m.log != nil {
			m.log.WithError(err).Debug("SD-reg-CXO: delete of emptied services leaf failed")
		}
		return
	}
	blob, err := encodeSDEntries(m.entries)
	if err != nil {
		if m.log != nil {
			m.log.WithError(err).Debug("SD-reg-CXO: marshal service set failed")
		}
		return
	}
	if err := m.pub.Put(sdRegLeafPath, blob); err != nil && m.log != nil {
		m.log.WithError(err).Debug("SD-reg-CXO: CXO Put failed")
	}
}

// encodeSDEntries encodes entries sorted by (type, addr), so an unchanged set gives
// identical bytes.
func encodeSDEntries(entries map[string]servicedisc.Service) ([]byte, error) {
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]servicedisc.Service, 0, len(keys))
	for _, k := range keys {
		out = append(out, entries[k])
	}
	payload, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return cxoutils.FrameGzip(sdRegBatchVersion, payload), nil
}

func initSDRegCXO(_ context.Context, v *Visor, log *logging.Logger) error {
	if v.dmsgC == nil {
		log.Warn("SD-reg-CXO: dmsg client absent; publisher not started")
		return nil
	}
	// Without a dmsg:// SD PK there is nothing to announce to, so skip.
	sdPK, ok := sdCXOPeer(v)
	if !ok {
		log.Warn("SD-reg-CXO: no dmsg:// service_discovery PK; cannot announce to SD; skipping")
		return nil
	}

	if route, ok := v.systemFeedFor(sysfeed.ServiceDiscovery, sdPK, log); ok {
		v.sdEntryMirror.setPublisher(route.sink, log)
		v.sdEntryMirror.setKeepalive(route.healthy)
		v.pushCloseStack("sd_reg_cxo", func() error {
			v.sdEntryMirror.setKeepalive(nil)
			v.sdEntryMirror.setPublisher(nil, nil)
			return nil
		})
		log.WithField("sd_pk", sdPK).Info("SD-reg-CXO: service entries ride the system feed")
		return nil
	}

	dataDir, inMemDB := v.hostCXOPubStorage(filepath.Join(v.conf.LocalPath, "cxo-sd-reg"), skyenv.DmsgVisorSDRegCXOPort)
	// The SD must be on the allowlist, or its subscribe is rejected.
	allow := composeFeedAllowlist(v, sdPK, true)
	pub, err := treestore.NewWithDMSG(dmsgcxo.Network{Client: v.dmsgC, Dialer: v.cxoDial}, v.conf.SK, treestore.PubConfig{
		Redial:              v.cxoRedial,
		DmsgPort:            skyenv.DmsgVisorSDRegCXOPort,
		BatchWindow:         sdRegBatchWindow,
		Logger:              log,
		DataDir:             dataDir,
		InMemoryDB:          inMemDB,
		SubscriberAllowlist: allow,
		// Skipping fdatasync is safe, since the leaf is rebuilt on every restart.
		NoSyncCXDS: true,
	})
	if err != nil {
		log.WithError(err).Warn("SD-reg-CXO: publisher init failed; continuing with HTTP service registration only")
		return nil
	}
	v.trackCXOPublisher(skyenv.DmsgVisorSDRegCXOPort, pub)

	// Register so the allowlist is re-applied when the peer whitelist changes.
	v.registerGatedCXOFeed(pub, sdPK, true)
	// Surface this feed's gating in `visor state`: a refused SD subscribe is
	// otherwise invisible from both ends.
	v.setSDRegCXOPub(pub)

	// Attach the publisher to the mirror. Entries registered before this
	// point (the boot burst) are flushed immediately.
	v.sdEntryMirror.setPublisher(pub, log)

	// Dial the SD so it subscribes back. ConnectPK is idempotent.
	lastAnnounceOK := new(atomic.Int64)
	go announceFeed(v.ctx, pub, sdPK, lastAnnounceOK, "SD-reg-CXO", log)

	// While the SD is subscribed and answering, its ingest of the heartbeat
	// Roots keeps the entries alive, so unchanged heartbeats skip HTTP.
	v.sdEntryMirror.setKeepalive(cxoKeepaliveHealthy(pub, sdPK, lastAnnounceOK, log))

	v.pushCloseStack("sd_reg_cxo", func() error {
		v.sdEntryMirror.setKeepalive(nil)
		v.sdEntryMirror.setPublisher(nil, nil)
		return pub.Close()
	})

	log.WithField("feed_pk", pub.Feed()).WithField("sd_pk", sdPK).
		WithField("port", skyenv.DmsgVisorSDRegCXOPort).
		Info("SD-reg-CXO: publisher running (service entries mirrored to service-discovery)")
	return nil
}
