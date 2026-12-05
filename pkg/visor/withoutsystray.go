//go:build withoutsystray || tinygo

// Package visor pkg/visor/withoutsystray.go c3-vis-core
package visor

import (
	"sync"

	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

var (
	stopVisorFnMx sync.Mutex
	stopVisorFn   func() //nolint:unused // set by visor.go, read only by the systray in gui.go
)

// RunSystray is a no-op: this build has no systray.
func RunSystray(_ *visorconfig.V1, _ Options) {}

// RunTrayOnly exits: this build has no systray.
func RunTrayOnly(_ string) {
	// systray not available in this build (built with the 'withoutsystray' tag).
	mLog.Fatal("this build has no systray support (built with the 'withoutsystray' tag); rebuild without it to use --systray-only")
}
