// Package visor pkg/visor/pq_identity.go c3-vis-core
package visor

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pqbinding"
	"github.com/skycoin/skywire/pkg/pqidentity"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

const (
	// pqCheckFirstDelay gives the first entry update time to publish the binding.
	pqCheckFirstDelay = 20 * time.Second
	// pqCheckRetry is the wait after a check that could not finish.
	pqCheckRetry = time.Minute
	// pqCheckInterval is the wait after a check that settled the state.
	pqCheckInterval = 30 * time.Minute
	// pqCheckTimeout bounds one check, an SLH-DSA signature included.
	pqCheckTimeout = 5 * time.Minute
)

// pqDiscovery is what the PQ binding needs from the visor's dmsg client.
type pqDiscovery interface {
	PQChain(ctx context.Context, pk cipher.PubKey) (*pqbinding.Chain, error)
	PQRebind(ctx context.Context, rebind *pqbinding.Rebind) error
	SetPQBinding(b *pqbinding.Binding)
	SetPQBindingRefusedHook(fn func(error))
}

// pqIdentityLoad rebuilds the visor's PQ binding from the seeds in its config
// (docs/design/pq-identity.md §5). It returns nil, and no binding is
// published, when the seeds cannot be used.
func (v *Visor) pqIdentityLoad(log *logging.Logger) *pqbinding.Binding {
	seeds := v.pqSeedsPrepare(log)
	if seeds == nil {
		return nil
	}
	id, err := seeds.Identity(v.conf.SK)
	if err != nil {
		log.WithError(err).Error("PQ identity: cannot use the PQ seeds in the config; not publishing a PQ binding")
		return nil
	}
	log.WithField("pq_binding", id.Binding.ContentHash()).Info("PQ identity loaded")
	return id.Binding
}

// pqConfigDir is the directory of the config file, or "" for a config that
// has no file.
func (v *Visor) pqConfigDir() string {
	path := v.conf.Path()
	if path == "" || path == visorconfig.Stdin {
		return ""
	}
	return filepath.Dir(path)
}

// pqSeedsPrepare returns the seeds the binding is built from and stores any
// change in the config. A config without seeds takes them from a
// pq-identity.json a develop build left, or gets fresh ones. A config that
// lost its ML-KEM or ML-DSA seed gets fresh ones and keeps its recovery seeds,
// so the automatic rebind can use them. Seeds a develop build wrote get an
// SLH-DSA recovery key, and its recovery files move into the config.
func (v *Visor) pqSeedsPrepare(log *logging.Logger) *pqidentity.Seeds {
	seeds := v.conf.PQSeedsGet()
	dir := v.pqConfigDir()
	changed := false
	var moved []string
	if seeds == nil && dir != "" {
		legacy, err := pqidentity.LegacyFileRead(dir, v.conf.PK)
		switch {
		case err == nil:
			seeds, changed = legacy, true
			moved = append(moved, filepath.Join(dir, pqidentity.LegacyFileName))
		case !errors.Is(err, fs.ErrNotExist):
			log.WithError(err).Warn("PQ identity: ignoring an unusable " + pqidentity.LegacyFileName)
		}
	}
	switch {
	case seeds == nil || seeds.MLKEM == "" || seeds.MLDSA == "":
		fresh, err := pqidentity.SeedsGenerate()
		if err != nil {
			log.WithError(err).Error("PQ identity: cannot generate PQ seeds; not publishing a PQ binding")
			return nil
		}
		if seeds != nil {
			if seeds.RecoverySeed != "" {
				fresh.RecoverySeedOlderAdd(pqidentity.RecoverySeed{
					Algorithm: seeds.RecoveryAlgorithm, Seed: seeds.RecoverySeed, Digest: seeds.RecoveryDigest,
				})
			}
			for _, old := range seeds.RecoverySeedsOlder {
				fresh.RecoverySeedOlderAdd(old)
			}
			log.Warn("PQ identity: the config lost its ML-KEM or ML-DSA seed; made fresh ones and kept its recovery seeds")
		}
		seeds, changed = fresh, true
	case !seeds.RecoveryCurrent():
		if err := seeds.RecoveryRotate(); err != nil {
			log.WithError(err).Error("PQ identity: cannot generate a recovery key; not publishing a PQ binding")
			return nil
		}
		changed = true
		log.Info("PQ identity: the seeds now commit to an SLH-DSA recovery key")
	}
	if dir != "" {
		olds, paths, skipped := pqidentity.RecoveryFilesRead(dir, v.conf.PK)
		if skipped != nil {
			log.WithError(skipped).Warn("PQ identity: left recovery files that belong to another key or do not parse")
		}
		for _, old := range olds {
			seeds.RecoverySeedOlderAdd(old)
		}
		if len(paths) > 0 {
			moved, changed = append(moved, paths...), true
		}
	}
	if !changed {
		return seeds
	}
	if err := v.conf.PQSeedsSet(seeds.Clone()); err != nil {
		log.WithError(err).Warn("PQ identity: the config cannot be written, so the PQ seeds are kept in memory " +
			"and this visor publishes a different PQ binding on every start; discovery keeps the first one")
		return seeds
	}
	for _, path := range moved {
		if err := os.Remove(path); err != nil {
			log.WithError(err).Warn("PQ identity: moved " + path + " into the config but could not delete it")
		} else {
			log.Info("PQ identity: moved " + path + " into the config")
		}
	}
	return seeds
}

func (v *Visor) pqStatusSet(s visorapi.PQBindingStatus) { v.pqStatus.Store(&s) }

// pqBindingStatus returns the state of the visor's PQ binding, or nil before
// dmsg started.
func (v *Visor) pqBindingStatus() *visorapi.PQBindingStatus {
	p := v.pqStatus.Load()
	if p == nil {
		return nil
	}
	s := *p
	return &s
}

func (v *Visor) pqBindingOwn() *pqbinding.Binding {
	v.initLock.Lock()
	defer v.initLock.Unlock()
	return v.pqBinding
}

// pqBindingRun loads the PQ identity, has dmsg publish its binding, and
// checks it against discovery from then on. It runs beside dmsg, since
// deriving the SLH-DSA recovery key takes a moment.
func (v *Visor) pqBindingRun(ctx context.Context, dc pqDiscovery, log *logging.Logger) {
	v.pqStatusSet(visorapi.PQBindingStatus{State: visorapi.PQBindingStatePending})
	b := v.pqIdentityLoad(log)
	if b == nil {
		v.pqStatusSet(visorapi.PQBindingStatus{State: visorapi.PQBindingStateNone,
			Reason: "the PQ seeds in the config cannot be used; the visor log says why"})
		return
	}
	v.initLock.Lock()
	v.pqBinding = b
	v.initLock.Unlock()
	nudge := make(chan struct{}, 1)
	dc.SetPQBindingRefusedHook(func(error) {
		select {
		case nudge <- struct{}{}:
		default:
		}
	})
	dc.SetPQBinding(b)
	v.pqStatusSet(visorapi.PQBindingStatus{State: visorapi.PQBindingStatePending, Binding: b.ContentHash().Hex()})

	wait := pqCheckFirstDelay
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		case <-nudge:
		}
		wait = v.pqBindingCheck(ctx, dc, log)
	}
}

// pqBindingCheck compares the binding discovery holds with the visor's own,
// rebinds when discovery holds another one and a recovery seed in the config
// matches it, and sets the status. It returns the wait before the next check.
func (v *Visor) pqBindingCheck(ctx context.Context, dc pqDiscovery, log *logging.Logger) time.Duration {
	v.pqMu.Lock()
	defer v.pqMu.Unlock()
	own := v.pqBindingOwn()
	if own == nil {
		return pqCheckInterval
	}
	ownHash := own.ContentHash().Hex()
	ctx, cancel := context.WithTimeout(ctx, pqCheckTimeout)
	defer cancel()
	chain, err := dc.PQChain(ctx, v.conf.PK)
	switch {
	case errors.Is(err, disc.ErrKeyNotFound):
		v.pqStatusSet(visorapi.PQBindingStatus{State: visorapi.PQBindingStatePending, Binding: ownHash,
			Reason: "discovery holds no binding for this key yet; the next entry update publishes it"})
		return pqCheckRetry
	case err != nil:
		if s := v.pqBindingStatus(); s == nil || s.State != visorapi.PQBindingStateBound {
			v.pqStatusSet(visorapi.PQBindingStatus{State: visorapi.PQBindingStatePending, Binding: ownHash,
				Reason: "cannot read the binding discovery holds: " + err.Error()})
		}
		return pqCheckRetry
	}
	if err := chain.Verify(chain.ID()); err != nil {
		v.pqStatusSet(visorapi.PQBindingStatus{State: visorapi.PQBindingStateRefused, Binding: ownHash,
			Reason: "discovery returned a chain that does not verify: " + err.Error()})
		return pqCheckInterval
	}
	current := chain.Current()
	if current.SameContent(own) {
		v.pqStatusSet(visorapi.PQBindingStatus{State: visorapi.PQBindingStateBound, Binding: ownHash,
			ID: chain.ID().Hex(), Rebinds: len(chain.Rebinds)})
		return pqCheckInterval
	}
	return v.pqRebindAuto(ctx, dc, chain, log)
}

// pqRebindAuto replaces the binding discovery holds with the visor's own, when
// a recovery seed in the config matches the one that binding commits to.
func (v *Visor) pqRebindAuto(ctx context.Context, dc pqDiscovery, chain *pqbinding.Chain, log *logging.Logger) time.Duration {
	current := chain.Current()
	id := chain.ID().Hex()
	seeds := v.conf.PQSeedsGet()
	if seeds == nil {
		return pqCheckInterval
	}
	key, err := seeds.RecoveryKeyFor(current.Recovery())
	if err != nil {
		v.pqStatusSet(visorapi.PQBindingStatus{State: visorapi.PQBindingStateRefused, ID: id, Rebinds: len(chain.Rebinds),
			Binding: v.pqBindingOwn().ContentHash().Hex(),
			Reason: "discovery holds another binding for this key, and no recovery seed in the config matches it; " +
				"run skywire cli visor pq rebind --recovery with a config backup that holds that seed"})
		return pqCheckInterval
	}
	v.pqStatusSet(visorapi.PQBindingStatus{State: visorapi.PQBindingStateRebinding, ID: id, Rebinds: len(chain.Rebinds),
		Binding: v.pqBindingOwn().ContentHash().Hex()})
	// The new binding must commit to a recovery key other than the one it reveals.
	if seeds.Recovery() == current.Recovery() {
		if err := seeds.RecoveryRotate(); err != nil {
			log.WithError(err).Error("PQ identity: cannot generate a recovery key for the rebind")
			return pqCheckRetry
		}
	}
	next, err := seeds.Identity(v.conf.SK)
	if err != nil {
		log.WithError(err).Error("PQ identity: cannot build the binding for the rebind")
		return pqCheckInterval
	}
	log.Info("PQ identity: discovery holds another binding committed to a recovery seed in the config; rebinding")
	rebind, err := pqbinding.RebindSign(key, current, next.Binding)
	if err != nil {
		log.WithError(err).Error("PQ identity: cannot sign the rebind")
		return pqCheckRetry
	}
	if err := v.pqRebindSend(ctx, dc, seeds, next.Binding, rebind, log); err != nil && !errors.Is(err, visorapi.ErrPQSeedsNotStored) {
		if pqRebindRefused(err) {
			v.pqStatusSet(visorapi.PQBindingStatus{State: visorapi.PQBindingStateRefused, ID: id, Rebinds: len(chain.Rebinds),
				Binding: next.Binding.ContentHash().Hex(), Reason: "discovery refused the automatic rebind: " + err.Error()})
			return pqCheckInterval
		}
		v.pqStatusSet(visorapi.PQBindingStatus{State: visorapi.PQBindingStateRebinding, ID: id, Rebinds: len(chain.Rebinds),
			Binding: next.Binding.ContentHash().Hex(), Reason: "the rebind did not reach discovery: " + err.Error()})
		return pqCheckRetry
	}
	log.WithField("pq_id", id).Info("PQ identity: rebound through a recovery seed in the config")
	v.pqStatusSet(visorapi.PQBindingStatus{State: visorapi.PQBindingStateBound, ID: id, Rebinds: len(chain.Rebinds) + 1,
		Binding: next.Binding.ContentHash().Hex()})
	return pqCheckInterval
}

// pqRebindRefused reports whether err is discovery refusing a rebind, as
// opposed to the rebind not reaching it.
func pqRebindRefused(err error) bool {
	for _, refusal := range []error{
		pqbinding.ErrRebindStale, pqbinding.ErrRebindRecoveryKey, pqbinding.ErrRebindRecoveryAlgorithm,
		pqbinding.ErrRebindRecoveryReused, pqbinding.ErrRebindSignature, pqbinding.ErrRebindPK,
		pqbinding.ErrSignature, pqbinding.ErrMLDSASignature, pqbinding.ErrLabel, pqbinding.ErrKeySize,
		pqbinding.ErrRecoveryAlgorithm, disc.ErrKeyNotFound, disc.ErrBadInput,
	} {
		if errors.Is(err, refusal) {
			return true
		}
	}
	return false
}

// pqRebindSend stores seeds in the config, then sends rebind. The seeds go
// first, so the recovery seed the new binding commits to is never only in
// memory once discovery holds it. When discovery refuses, the previous seeds
// go back. Once it accepts, the spent recovery seed is forgotten and binding
// is published. It returns visorapi.ErrPQSeedsNotStored when discovery
// accepted but the config could not be written.
func (v *Visor) pqRebindSend(ctx context.Context, dc pqDiscovery, seeds *pqidentity.Seeds, binding *pqbinding.Binding,
	rebind *pqbinding.Rebind, log *logging.Logger) error {
	prev := v.conf.PQSeedsGet()
	storeErr := v.conf.PQSeedsSet(seeds.Clone())
	if err := dc.PQRebind(ctx, rebind); err != nil {
		if pqRebindRefused(err) {
			if restoreErr := v.conf.PQSeedsSet(prev); restoreErr != nil && !errors.Is(restoreErr, visorconfig.ErrNoConfigPath) {
				log.WithError(restoreErr).Error("PQ identity: cannot restore the previous seeds after a refused rebind")
			}
		}
		return err
	}
	seeds.RecoverySeedOlderDrop(pqbinding.RecoveryCommitment{
		Algorithm: rebind.RecoveryAlgorithm,
		Digest:    pqbinding.RecoveryDigestOf(rebind.RecoveryAlgorithm, rebind.RecoveryKey),
	})
	if err := v.conf.PQSeedsSet(seeds.Clone()); err != nil && storeErr == nil {
		storeErr = err
	}
	v.initLock.Lock()
	v.pqBinding = binding
	v.initLock.Unlock()
	if storeErr != nil {
		log.WithError(storeErr).Error("PQ identity: the new seeds are in memory only; make the config writable")
		return errors.Join(visorapi.ErrPQSeedsNotStored, storeErr)
	}
	return nil
}
