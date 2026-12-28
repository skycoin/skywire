// Package visor pkg/visor/init_registration_cxo.go c3-vis-core
// Publishes the signed discovery entry as a CXO feed dmsg-discovery ingests, saving HTTP
// handshakes. HTTP PUT stays as fallback, so the feed is inert until subscribed.
package visor

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cxo/sysfeed"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	dmsgdisc "github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// registrationEntryPath is the one CXO leaf holding the visor's discovery entry, which
// the dmsg-discovery aggregator reads.
const registrationEntryPath = "entry"

// registrationBatchWindow coalesces entry changes, such as the startup session burst.
const registrationBatchWindow = 5 * time.Second

func initRegistrationCXO(_ context.Context, v *Visor, log *logging.Logger) error {
	if v.dmsgC == nil {
		log.Warn("Registration-CXO: dmsg client absent; publisher not started")
		return nil
	}
	// Without a dmsg:// discovery PK there is nothing to announce to, so skip.
	dmsgdPK, ok := dmsgdCXOPeer(v)
	if !ok {
		log.Warn("Registration-CXO: no dmsg.discovery_dmsg PK; cannot announce to dmsg-discovery; skipping")
		return nil
	}

	if route, ok := v.systemFeedFor(sysfeed.DmsgDiscovery, dmsgdPK, log); ok {
		v.dmsgC.SetEntryPublishHook(entryPublishHook(route.sink, log))
		v.dmsgC.SetCXOKeepaliveHealthyFunc(route.healthy)
		v.pushCloseStack("registration_cxo", func() error {
			v.dmsgC.SetCXOKeepaliveHealthyFunc(nil)
			v.dmsgC.SetEntryPublishHook(nil)
			return nil
		})
		log.WithField("dmsgd_pk", dmsgdPK).Info("Registration-CXO: entry rides the system feed")
		return nil
	}

	dataDir, inMemDB := v.hostCXOPubStorage(filepath.Join(v.conf.LocalPath, "cxo-registration"), skyenv.DmsgDMSGDRegistrationCXOPort)
	// dmsgd must be on the allowlist, or its subscribe is rejected.
	allow := composeFeedAllowlist(v, dmsgdPK, true)
	pub, err := treestore.NewWithDMSG(dmsgcxo.Network{Client: v.dmsgC, Dialer: v.cxoDial}, v.conf.SK, treestore.PubConfig{
		Redial:              v.cxoRedial,
		DmsgPort:            skyenv.DmsgDMSGDRegistrationCXOPort,
		BatchWindow:         registrationBatchWindow,
		Logger:              log,
		DataDir:             dataDir,
		InMemoryDB:          inMemDB,
		SubscriberAllowlist: allow,
		// Skipping fdatasync is safe, since the entry is rebuilt on every restart.
		NoSyncCXDS: true,
	})
	if err != nil {
		log.WithError(err).Warn("Registration-CXO: publisher init failed; continuing with HTTP registration only")
		return nil
	}
	v.trackCXOPublisher(skyenv.DmsgDMSGDRegistrationCXOPort, pub)

	// Register so the allowlist is re-applied when the peer whitelist changes.
	v.registerGatedCXOFeed(pub, dmsgdPK, true)
	// Surface this feed's gating in `visor state`: a refused dmsg-discovery
	// subscribe is otherwise invisible from both ends.
	v.setRegCXOPub(pub)

	// Publish each primary registration. The hook must not block, and Put only queues.
	v.dmsgC.SetEntryPublishHook(entryPublishHook(pub, log))

	// Dial dmsg-discovery so it subscribes back. ConnectPK is idempotent, and lastAnnounceOK
	// feeds the keepalive health check.
	lastAnnounceOK := new(atomic.Int64)
	go announceFeed(v.ctx, pub, dmsgdPK, lastAnnounceOK, "Registration-CXO", log)

	// While the CXO keepalive is healthy the client skips periodic HTTP re-PUTs. Changes to
	// delegated servers are still published at once.
	v.dmsgC.SetCXOKeepaliveHealthyFunc(cxoKeepaliveHealthy(pub, dmsgdPK, lastAnnounceOK, log))

	v.pushCloseStack("registration_cxo", func() error {
		v.dmsgC.SetCXOKeepaliveHealthyFunc(nil)
		v.dmsgC.SetEntryPublishHook(nil)
		return pub.Close()
	})

	log.WithField("feed_pk", pub.Feed()).WithField("dmsgd_pk", dmsgdPK).
		WithField("port", skyenv.DmsgDMSGDRegistrationCXOPort).
		Info("Registration-CXO: publisher running (entry mirrored to dmsg-discovery)")
	return nil
}

// entryPublishHook mirrors each registered discovery entry onto sink.
func entryPublishHook(sink regLeafSink, log *logging.Logger) func(*dmsgdisc.Entry) {
	return func(entry *dmsgdisc.Entry) {
		b, err := json.Marshal(entry)
		if err != nil {
			log.WithError(err).Debug("Registration-CXO: marshal entry failed")
			return
		}
		if err := sink.Put(registrationEntryPath, b); err != nil {
			log.WithError(err).Debug("Registration-CXO: CXO Put failed")
		}
	}
}
