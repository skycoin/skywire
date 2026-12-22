//go:build !js

package cx

import (
	"github.com/skycoin/skycoin-cx/t4-cx-runtime-extension"
)

// libraryPlatformLibraries is empty outside a browser, where sys/js has no
// page to reach.
func libraryPlatformLibraries() []extension.Library { return nil }
