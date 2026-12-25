//go:build windows && !tinygo

// Package visor pkg/visor/hypervisor_updater_windows.go c3-vis-core
package visor

import (
	"context"
	"time"

	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/winupdate"
)

// updateStopDelay lets the page show that the installer runs before the visor
// stops. install.cmd waits longer than this.
const updateStopDelay = 3 * time.Second

// winUpdater shows a winupdate.Updater in the UI.
type winUpdater struct{ *winupdate.Updater }

func (u winUpdater) Check(ctx context.Context) ui2.Update {
	s := u.Updater.Check(ctx)
	return ui2.Update{
		Version:     s.Newest,
		Percent:     s.Percent(),
		Downloading: s.Step == winupdate.StepDownloading,
		Installing:  s.Step == winupdate.StepInstalling,
		CheckErr:    s.CheckErr,
		Err:         s.Err,
	}
}

// hostUpdaterNew returns nil when Skywire was not installed by its installer.
func (hv *Hypervisor) hostUpdaterNew() hostUpdater {
	if hv.visor == nil {
		return nil
	}
	updater, err := winupdate.New(buildinfo.Version(), func() {
		time.Sleep(updateStopDelay)
		if err := hv.visor.Shutdown(); err != nil {
			hv.logger.WithError(err).Warn("Failed to stop the visor for its update")
		}
	})
	if err != nil {
		hv.logger.WithError(err).Warn("The visor cannot update itself")
		return nil
	}
	if updater == nil {
		return nil
	}
	return winUpdater{updater}
}
