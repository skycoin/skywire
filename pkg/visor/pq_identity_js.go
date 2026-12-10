//go:build js && wasm

// Package visor pkg/visor/pq_identity_js.go c3-vis-core
package visor

import (
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pqbinding"
)

// pqIdentityLoad returns nil in the browser, which has no key file to keep.
func (v *Visor) pqIdentityLoad(_ *logging.Logger) *pqbinding.Binding {
	return nil
}
