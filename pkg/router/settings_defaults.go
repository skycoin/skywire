// Package router pkg/router/settings_defaults.go c2-net-routing
//
// Compiled defaults with no mechanism file of their own, asserted against the catalog
// (TestCatalogDefaultsMatchConstants).
package router

import "time"

// forwardSpillDefault is off, so a full window makes the writer wait instead of splitting
// upload. See forward.spill.
const forwardSpillDefault = false

// Transit write defaults (router_forward.go). The timeout is far below transport's 1 min, or
// one peer freezes all.
const (
	forwardWriteTimeoutDefault    = 2 * time.Second
	forwardQueueDepthDefault      = 1024
	forwardDropEventWindowDefault = time.Minute
)
