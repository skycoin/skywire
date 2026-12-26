// Package spec pkg/transport/spec/spec.go c2-net-transport
//
// PersistentTransports lives in this leaf package so visorconfig.V1 stays importable on
// GOOS=js. pkg/transport re-exports it.
package spec

import (
	"github.com/skycoin/skywire/pkg/cipher"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// PersistentTransports tells the visor to keep a transport open to PK over NetType. The
// manager reads these to reconcile.
type PersistentTransports struct {
	PK      cipher.PubKey `json:"pk"`
	NetType types.Type    `json:"type"`
}
