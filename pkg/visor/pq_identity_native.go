//go:build !js

// Package visor pkg/visor/pq_identity_native.go c3-vis-core
package visor

import (
	"path/filepath"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pqbinding"
	"github.com/skycoin/skywire/pkg/pqidentity"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// pqIdentityLoad loads or creates the PQ key files next to the config file,
// which holds the secret key. It returns nil, and the visor runs without a
// binding, when the config has no file or the key file cannot be used.
func (v *Visor) pqIdentityLoad(log *logging.Logger) *pqbinding.Binding {
	path := v.conf.Path()
	if path == "" || path == visorconfig.Stdin {
		log.Info("PQ identity: config has no file to keep a PQ key file next to; not publishing a PQ binding")
		return nil
	}
	dir := filepath.Dir(path)
	id, created, err := pqidentity.FileLoadOrCreate(dir, v.conf.SK)
	if err != nil {
		log.WithError(err).Error("PQ identity: cannot use the PQ key file; not publishing a PQ binding")
		return nil
	}
	if created {
		log.Warn(pqidentity.RecoveryNote(dir))
	}
	log.WithField("pq_id", id.Binding.ID()).Info("PQ identity loaded")
	return id.Binding
}
