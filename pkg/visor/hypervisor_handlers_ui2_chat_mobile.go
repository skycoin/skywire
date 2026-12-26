//go:build mobile

// Package visor pkg/visor/hypervisor_handlers_ui2_chat_mobile.go c3-vis-core
// Mobile build: the ui2 chat tab is left out of the binary, since there is no dashboard
// root.
package visor

import "github.com/skycoin/skywire/pkg/httputil"

func (hv *Hypervisor) ui2ChatRoutes(_ *httputil.Router) {}

type ui2ChatState struct{}
