// Package visor pkg/visor/init_ar_bind_cxo.go c3-vis-core
// Mirrors the visor's AR bindings onto a CXO feed the AR subscribes to, to save
// re-registration handshakes. HTTP still carries changes and the first bind.
package visor

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/sysfeed"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
)

// arBindBatchWindow coalesces bind changes into one publish, such as the startup burst.
const arBindBatchWindow = 5 * time.Second

func initARBindCXO(_ context.Context, v *Visor, log *logging.Logger) error {
	if !v.advertisesReach() {
		return nil
	}
	if v.dmsgC == nil {
		log.Warn("AR-bind-CXO: dmsg client absent; publisher not started")
		return nil
	}
	// Without a dmsg:// AR PK there is nothing to announce to, so skip.
	arPK, ok := arBindCXOPeer(v)
	if !ok {
		log.Warn("AR-bind-CXO: no dmsg:// address_resolver PK; cannot announce to AR; skipping")
		return nil
	}

	// Skip if the AR client does not support the bind hook or is not built.
	v.initLock.Lock()
	arClient := v.arClient
	v.initLock.Unlock()
	bp, ok := arClient.(addrresolver.BindPublisher)
	if !ok {
		log.Warn("AR-bind-CXO: AR client does not support bind publish hook; skipping")
		return nil
	}

	if route, ok := v.systemFeedFor(sysfeed.AddressResolver, arPK, log); ok {
		bp.SetBindPublishHook(v.bindPublishHook(route.sink, log))
		go runReachDeclLoop(v.ctx, v, route.sink, log)
		bp.SetCXOKeepaliveHealthyFunc(route.healthy)
		v.pushCloseStack("ar_bind_cxo", func() error {
			bp.SetCXOKeepaliveHealthyFunc(nil)
			bp.SetBindPublishHook(v.noteReachBind)
			return nil
		})
		log.WithField("ar_pk", arPK).Info("AR-bind-CXO: bindings ride the system feed")
		return nil
	}

	dataDir, inMemDB := v.hostCXOPubStorage(filepath.Join(v.conf.LocalPath, "cxo-ar-bind"), skyenv.DmsgVisorARBindCXOPort)
	pub, err := treestore.NewWithDMSG(dmsgcxo.Network{Client: v.dmsgC, Dialer: v.cxoDial}, v.conf.SK, treestore.PubConfig{
		Redial:      v.cxoRedial,
		DmsgPort:    skyenv.DmsgVisorARBindCXOPort,
		BatchWindow: arBindBatchWindow,
		Logger:      log,
		DataDir:     dataDir,
		InMemoryDB:  inMemDB,
		// Skipping fdatasync is safe, since leaves are rebuilt on every restart.
		NoSyncCXDS: true,
	})
	if err != nil {
		log.WithError(err).Warn("AR-bind-CXO: publisher init failed; continuing with HTTP/UDP AR registration only")
		bp.SetBindPublishHook(v.noteReachBind)
		return nil
	}
	v.trackCXOPublisher(skyenv.DmsgVisorARBindCXOPort, pub)

	// Publish each successful bind, one leaf per transport type. The hook must not block, and
	// Put only queues for the next batch.
	bp.SetBindPublishHook(v.bindPublishHook(pub, log))

	// Dial the AR so it subscribes back. ConnectPK is idempotent, so one loop handles
	// announce and reconnect.
	lastAnnounceOK := new(atomic.Int64)
	go announceFeed(v.ctx, pub, arPK, lastAnnounceOK, "AR-bind-CXO", log)

	// Alongside the bindings, the visor states what only it can know about
	// reaching it: NAT class, types served, inbound accepts (ar_reach_decl.go).
	go runReachDeclLoop(v.ctx, v, pub, log)

	// While the AR is subscribed and answering, its ingest of the heartbeat
	// Roots keeps the bindings alive, so unchanged re-binds skip HTTP.
	bp.SetCXOKeepaliveHealthyFunc(cxoKeepaliveHealthy(pub, arPK, lastAnnounceOK, log))

	v.pushCloseStack("ar_bind_cxo", func() error {
		bp.SetCXOKeepaliveHealthyFunc(nil)
		bp.SetBindPublishHook(nil)
		return pub.Close()
	})

	log.WithField("feed_pk", pub.Feed()).WithField("ar_pk", arPK).
		WithField("port", skyenv.DmsgVisorARBindCXOPort).
		Info("AR-bind-CXO: publisher running (bindings mirrored to address-resolver)")
	return nil
}

// arBindCXOPeer returns the AR's dmsg PK, from AddressResolverDmsg or else
// AddressResolver, as initAddressResolver does.
func arBindCXOPeer(v *Visor) (cipher.PubKey, bool) {
	if v.conf.Transport == nil {
		return cipher.PubKey{}, false
	}
	raw := v.conf.Transport.AddressResolverDmsg
	if raw == "" {
		raw = v.conf.Transport.AddressResolver
	}
	return parseDmsgPeer(raw)
}

// bindPublishHook mirrors each AR bind onto sink, one leaf per transport type
// named by the type's wire string.
func (v *Visor) bindPublishHook(sink regLeafSink, log *logging.Logger) func(string, addrresolver.LocalAddresses) {
	return func(netType string, payload addrresolver.LocalAddresses) {
		v.noteReachBind(netType, payload)
		b, err := json.Marshal(payload)
		if err != nil {
			log.WithError(err).Debug("AR-bind-CXO: marshal bind payload failed")
			return
		}
		if err := sink.Put(netType, b); err != nil {
			log.WithError(err).Debug("AR-bind-CXO: CXO Put failed")
		}
	}
}
