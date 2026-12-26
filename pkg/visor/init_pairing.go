// Package visor pkg/visor/init_pairing.go c3-vis-core
// Init wiring for the chat pair manager, with its bbolt store under pairing/. It only
// needs to run after dmsgC.
package visor

import (
	"context"
	"path/filepath"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skychat/pairing"
)

// pairingState is the runtime state of chat pairs, populated by initPairing.
type pairingState struct {
	store   *pairing.Store
	manager *pairing.Manager
	inbox   *pairInbox
}

// initPairing starts the chat pair manager. A failure only disables pairing, and nothing
// else depends on it.
func initPairing(_ context.Context, v *Visor, log *logging.Logger) error {
	if v.dmsgC == nil {
		log.Debug("Pairing: dmsg client absent; manager not started")
		return nil
	}
	dataDir := filepath.Join(v.conf.LocalPath, "pairing")
	storePath := filepath.Join(dataDir, "pairs.db")

	// The visor SK seals the ratchet secrets this store now holds — see
	// cmd/apps/skychat/pairing/store_seal.go.
	store, err := pairing.OpenStore(storePath, v.conf.SK)
	if err != nil {
		log.WithError(err).Warn("Pairing: open store failed; pairing disabled this run")
		return nil
	}

	// js/wasm has no on-disk CXDS; run each pair's CXO tree in memory there.
	cxoDir, cxoInMem := cxoPubStorage(filepath.Join(dataDir, "cxo"))
	mgr, err := pairing.NewManager(pairing.ManagerConfig{
		Store:      store,
		DmsgC:      v.dmsgC,
		MyPK:       v.conf.PK,
		MySK:       v.conf.SK,
		DataDir:    cxoDir,
		InMemoryDB: cxoInMem,
		Logger:     log,
	})
	if err != nil {
		_ = store.Close() //nolint:errcheck
		log.WithError(err).Warn("Pairing: NewManager failed; pairing disabled this run")
		return nil
	}

	inbox := newPairInbox(defaultInboxCap)
	mgr.SetMessageHandler(inbox.deliver)

	v.initLock.Lock()
	v.pairing.store = store
	v.pairing.manager = mgr
	v.pairing.inbox = inbox
	v.initLock.Unlock()

	resumed, err := mgr.Resume()
	if err != nil {
		log.WithError(err).Warn("Pairing: Resume returned error; partial recovery only")
	}
	log.WithField("resumed", resumed).Info("Pairing: manager ready")

	v.pushCloseStack("pairing", func() error {
		var firstErr error
		if mgr != nil {
			if err := mgr.Close(); err != nil {
				firstErr = err
			}
		}
		if store != nil {
			if err := store.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	})

	return nil
}
