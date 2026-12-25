//go:build ((linux && !android) || darwin) && !tinygo

// Package visor pkg/visor/hypervisor_updater_notice.go c3-vis-core
package visor

import (
	"context"
	"runtime"

	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/visor/ui2"
	"github.com/skycoin/skywire/pkg/winupdate"
)

// noticeUpdater names a newer release in the UI, and leaves its installation
// to the package manager or the user.
type noticeUpdater struct {
	*winupdate.Updater
	hv *Hypervisor
}

func (u noticeUpdater) Check(ctx context.Context) ui2.Update {
	s := u.Updater.Check(ctx)
	if s.CheckErr != "" {
		u.hv.logger.WithField("error", s.CheckErr).Debug("Could not check for a newer release")
	}
	return ui2.Update{Version: s.Newest, NoticeOnly: true}
}

func (hv *Hypervisor) hostUpdaterNew() hostUpdater {
	updater, err := winupdate.NoticeNew(buildinfo.Version(), runtime.GOOS)
	if err != nil {
		hv.logger.WithError(err).Warn("Cannot check for newer releases")
		return nil
	}
	return noticeUpdater{Updater: updater, hv: hv}
}
