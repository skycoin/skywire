// Package visor pkg/visor/api_app_settings.go c3-vis-core
// Live app tuning knobs, pulled by the app (see appserver/app_settings.go). The visor treats
// them as opaque and persists them to the config across restarts.
package visor

import (
	"errors"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// ErrProcManagerNotAvailable is returned when the app settings are asked for on
// a visor with no proc manager (a hypervisor-only process, or a unit test).
var ErrProcManagerNotAvailable = errors.New("proc manager not available")

// GetAppSettings returns the live tuning knobs held for appName.
func (v *Visor) GetAppSettings(appName string) (visorapi.AppSettings, error) {
	if v.procM == nil {
		return visorapi.AppSettings{}, ErrProcManagerNotAvailable
	}
	vals, text, version, applied := v.procM.AppSettingsState(appName)
	return visorapi.AppSettings{AppName: appName, Values: vals, Text: text, Version: version, Applied: applied}, nil
}

// SetAppSettings replaces the whole knob set and persists it. Empty maps reset to compiled
// defaults, and the version still moves so the app notices.
func (v *Visor) SetAppSettings(appName string, vals map[string]int64, text map[string]string) (visorapi.AppSettings, error) {
	if v.procM == nil {
		return visorapi.AppSettings{}, ErrProcManagerNotAvailable
	}
	version := v.procM.SetAppSettings(appName, vals, text)
	v.mirrorShapeHold(appName, vals)
	v.persistAppSettings()
	_, _, _, applied := v.procM.AppSettingsState(appName)
	return visorapi.AppSettings{AppName: appName, Values: vals, Text: text, Version: version, Applied: applied}, nil
}

// persistAppSettings writes the knob sets to the config file. A flush failure is only
// logged, since the values already apply to the running app.
func (v *Visor) persistAppSettings() {
	if v.conf == nil || v.procM == nil {
		return
	}
	vals, text := v.procM.AllAppSettings()
	if err := v.conf.UpdateAppSettings(vals, text); err != nil {
		v.log.WithError(err).Warn("Failed to persist app_settings to config")
	}
}

// restoreAppSettings loads the persisted per-app knobs into the proc manager at
// boot, before any app starts, so an app's first pull already carries them.
func (v *Visor) restoreAppSettings(procM appserver.ProcManager) {
	if v.conf == nil || procM == nil || v.conf.AppSettings == nil {
		return
	}
	for app, s := range v.conf.AppSettings {
		if len(s.Values) == 0 && len(s.Text) == 0 {
			continue
		}
		procM.SetAppSettings(app, s.Values, s.Text)
		v.mirrorShapeHold(app, s.Values)
		v.log.Infof("Restored %d live setting(s) for app %q from config",
			len(s.Values)+len(s.Text), app)
	}
}

// App knobs that freeze the tunnel set. They are literals because pkg/visor does not import
// the knob registry in pkg/skysocks/skysettings.
const (
	appKnobPoolFreeze         = "pool.freeze"
	appKnobTunnelFreezeActive = "tunnel.freeze_active"
)

// mirrorShapeHold copies an app's freeze knobs into the router's mux.shape_hold, which the
// router cannot read itself (docs/design/mux-shape-axis.md I8).
func (v *Visor) mirrorShapeHold(appName string, vals map[string]int64) {
	hold := vals[appKnobPoolFreeze] != 0 || vals[appKnobTunnelFreezeActive] != 0
	raw := "false"
	if hold {
		raw = "true"
	}
	if err := routersettings.SetApp(appName, routersettings.MuxShapeHold.Name(), raw); err != nil {
		v.log.WithError(err).WithField("app", appName).
			Warn("Failed to mirror the app's freeze into mux.shape_hold; the shape converger may keep moving")
	}
}
