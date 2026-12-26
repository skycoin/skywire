// Package visorconfig pkg/visor/visorconfig/parse.go c3-vis-core
// Parse wraps Reader with a semver compatibility check. It stays off wasm, which builds V1
// in memory with genvisor.Generate.
package visorconfig

import (
	"errors"
	"io"
	"strings"

	"github.com/blang/semver/v4"

	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/logging"
)

var (
	// ErrInvalidSK occurs when config file has an invalid secret key.
	ErrInvalidSK = errors.New("config has invalid secret key")
)

// Parse parses the config from a reader. A version different from the visor's returns an
// error and compat false.
func Parse(log *logging.Logger, r io.Reader, confPath string, visorBuildInfo *buildinfo.Info) (conf *V1, compat bool, err error) {

	conf, err = Reader(r, confPath)
	if err != nil {
		log.Debug(`error on Reader(r, confPath)`)
		return nil, compat, err
	}
	// Unstamped builds report a pseudo-version, "(devel)" or "unknown", so skip the version
	// check, which would reject every valid config against them.
	visorUnversioned := visorBuildInfo.Version == "unknown" ||
		strings.HasPrefix(visorBuildInfo.Version, "v0.0.0")
	// we check if the version of the visor and config are the same
	if (conf.Version != "unknown") && !visorUnversioned {
		cVer, cErr := semver.Make(strings.TrimPrefix(conf.Version, "v"))
		vVer, vErr := semver.Make(strings.TrimPrefix(visorBuildInfo.Version, "v"))
		if cErr != nil || vErr != nil {
			// An unparseable version only warns, like "unknown". Refusing to start would leave phones
			// built from mobile-vX.Y.Z tags with no way but deleting their identity.
			log.WithField("config_version", conf.Version).
				WithField("visor_version", visorBuildInfo.Version).
				Warn("Skipping the config version check: not a valid version. Regenerate the config with `skywire autoconfig` to clear this.")
			compat = true
			conf.path = confPath
			return conf, compat, nil
		}
		// Log the config version too. A mismatch means the config was not regenerated after an
		// update and may miss settings this release expects.
		log.WithField("config_version", conf.Version).
			WithField("visor_version", visorBuildInfo.Version).
			Info("Loaded config.")
		switch {
		case cVer.Major != vVer.Major:
			log.Warnf("config major version %d differs from the visor's %d — the config is incompatible; regenerate it with `skywire autoconfig`", cVer.Major, vVer.Major)
		case cVer.LT(vVer):
			log.Warnf("config version %s trails the visor %s — it may be missing settings from this release; regenerate it with `skywire autoconfig`", conf.Version, visorBuildInfo.Version)
		case cVer.GT(vVer):
			log.Warnf("config version %s is newer than the visor %s (downgrade?) — regenerate it with `skywire autoconfig` if the visor misbehaves", conf.Version, visorBuildInfo.Version)
		}
		if cVer.Major == vVer.Major {
			compat = true
		}
	} else {
		compat = true
	}
	conf.path = confPath
	return conf, compat, nil
}
