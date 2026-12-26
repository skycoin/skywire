// Package visorconfig pkg/visor/visorconfig/services.go c3-vis-core
// Services and EnvServices are aliases of the deployment types, so wasm needs no
// encoding/json to convert the embedded services.
package visorconfig

import (
	"github.com/skycoin/skywire/deployment"
)

// The EnvServices alias is in services_native.go (!js), because deployment.EnvServices
// needs encoding/json.

// Services is the addresses of the deployed skywire services, aliased to
// deployment.Services.
type Services = deployment.Services

// HasDmsgEndpoints is not redeclared here, since the alias already has the deployment's
// method.
