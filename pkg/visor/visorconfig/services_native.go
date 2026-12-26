// Package visorconfig pkg/visor/visorconfig/services_native.go c3-vis-core
// The non-wasm EnvServices alias. No plain HTTP fetch belongs here, since the conf service
// is dmsg-only and this package cannot import the CLI's dmsg chain.
package visorconfig

import (
	"github.com/skycoin/skywire/deployment"
)

// EnvServices is the outer JSON wrapper, an alias of deployment.EnvServices, which exists
// only under !js.
type EnvServices = deployment.EnvServices
