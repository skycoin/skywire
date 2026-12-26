// Package spec pkg/transport/network/spec/spec.go c2-net-transport
//
// Pure-data config types (STCPConfig) for visorconfig.V1, kept apart from
// pkg/transport/network, which does not compile under GOOS=js.
package spec

import (
	"github.com/skycoin/skywire/pkg/cipher"
)

// STCPConfig defines config for the Skywire-TCP network. The client is in
// pkg/transport/network.
type STCPConfig struct {
	PKTable          map[cipher.PubKey]string `json:"pk_table"`
	ListeningAddress string                   `json:"listening_address"`
}
