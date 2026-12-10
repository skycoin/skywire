// Package visor pkg/visor/pq_identity.go c3-vis-core
package visor

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pqbinding"
	"github.com/skycoin/skywire/pkg/pqidentity"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// pqIdentityLoad rebuilds the visor's PQ binding from the seeds in its config
// (docs/design/pq-identity.md §5). A config without seeds takes them from a
// pq-identity.json a develop build left beside it, or gets fresh ones and a
// new recovery file. It returns nil, and no binding is published, when the
// seeds cannot be used.
func (v *Visor) pqIdentityLoad(log *logging.Logger) *pqbinding.Binding {
	seeds := v.conf.PQSeeds
	if seeds == nil {
		seeds = v.pqSeedsCreate(log)
		if seeds == nil {
			return nil
		}
	}
	id, err := seeds.Identity(v.conf.SK)
	if err != nil {
		log.WithError(err).Error("PQ identity: cannot use the PQ seeds in the config; not publishing a PQ binding")
		return nil
	}
	log.WithField("pq_id", id.Binding.ID()).Info("PQ identity loaded")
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

// pqSeedsCreate migrates or generates seeds and stores them in the config.
func (v *Visor) pqSeedsCreate(log *logging.Logger) *pqidentity.Seeds {
	dir := v.pqConfigDir()
	legacyPath := ""
	var seeds *pqidentity.Seeds
	if dir != "" {
		legacy, err := pqidentity.LegacyFileRead(dir, v.conf.PK)
		switch {
		case err == nil:
			seeds, legacyPath = legacy, filepath.Join(dir, pqidentity.LegacyFileName)
		case !errors.Is(err, fs.ErrNotExist):
			log.WithError(err).Warn("PQ identity: ignoring an unusable " + pqidentity.LegacyFileName)
		}
	}
	if seeds == nil {
		fresh, recoverySeed, err := pqidentity.SeedsGenerate()
		if err != nil {
			log.WithError(err).Error("PQ identity: cannot generate PQ seeds; not publishing a PQ binding")
			return nil
		}
		// The recovery file is written before the config commits to its
		// digest, so a binding never goes out without its recovery key.
		recoveryDir := dir
		if recoveryDir == "" {
			recoveryDir = v.conf.LocalPath
		}
		if recoveryDir == "" {
			log.Error("PQ identity: no directory to keep a recovery key in; not publishing a PQ binding")
			return nil
		}
		recoveryPath := pqidentity.RecoveryFileFree(recoveryDir, fresh.RecoveryDigest)
		if err := os.MkdirAll(recoveryDir, 0o700); err != nil {
			log.WithError(err).Error("PQ identity: cannot write a recovery key; not publishing a PQ binding")
			return nil
		}
		if err := pqidentity.RecoveryFileWrite(recoveryPath, v.conf.PK, recoverySeed); err != nil {
			log.WithError(err).Error("PQ identity: cannot write a recovery key; not publishing a PQ binding")
			return nil
		}
		log.Warn(pqidentity.RecoveryNote(recoveryPath))
		seeds = fresh
	}
	if err := v.conf.PQSeedsSet(seeds); err != nil {
		log.WithError(err).Warn("PQ identity: the config cannot be written, so the PQ seeds are kept in memory " +
			"and this visor publishes a different PQ binding on every start; discovery keeps the first one")
		return seeds
	}
	if legacyPath != "" {
		if err := os.Remove(legacyPath); err != nil {
			log.WithError(err).Warn("PQ identity: the seeds moved into the config but " + legacyPath + " could not be deleted")
		} else {
			log.Info("PQ identity: moved the PQ seeds from " + legacyPath + " into the config")
		}
	}
	return seeds
}
