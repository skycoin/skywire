// Package visor pkg/visor/flightrec.go c3-vis-core
package visor

import (
	"errors"
	"path/filepath"
	"runtime"

	"github.com/skycoin/skywire/pkg/flightrec"
)

// startFlightRecorder starts the trace flight recorder if configured. It is off by default
// because it allocates heavily, and it does not run in a browser tab.
func (v *Visor) startFlightRecorder() {
	if v.conf == nil || !v.conf.FlightRecorder {
		return
	}
	if err := v.runFlightRecorder(true); err != nil {
		v.MasterLogger().PackageLogger("flightrec").WithError(err).Warn("Flight recorder not started.")
	}
}

// runFlightRecorder starts or stops the recorder.
func (v *Visor) runFlightRecorder(on bool) error {
	if !on {
		flightrec.Stop()
		return nil
	}
	if runtime.GOOS == "js" || v.conf == nil || v.conf.LocalPath == "" {
		return errors.New("the flight recorder needs a native visor with a local path")
	}
	log := v.MasterLogger().PackageLogger("flightrec")
	return flightrec.Start(filepath.Join(v.conf.LocalPath, "log", "flightrec"), log.Infof)
}
