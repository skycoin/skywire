//go:build mobile

// Package visor pkg/visor/hypervisor_handlers_ui2_files_mobile.go c3-vis-core
package visor

import "github.com/skycoin/skywire/pkg/httputil"

// ui2FilesIncluded is false in the mobile build, which has no room for the tab.
const ui2FilesIncluded = false

type (
	fileSessions  struct{}
	fileDownloads struct{}
)

func (hv *Hypervisor) ui2FilesRoutes(*httputil.Router) {}
