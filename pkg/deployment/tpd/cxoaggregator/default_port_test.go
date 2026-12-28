// Package cxoaggregator pkg/deployment/tpd/cxoaggregator/default_port_test.go c3-net-discovery
package cxoaggregator

import (
	"testing"

	"github.com/stretchr/testify/require"

	cxotransport "github.com/skycoin/skywire/pkg/cxo/node/transport"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// TestDefaultCXOPort holds CXO's own default to the port the visors publish on, since a
// difference would leave the TPD listening where no visor dials.
func TestDefaultCXOPort(t *testing.T) {
	require.Equal(t, skyenv.DmsgCXOPort, cxotransport.DefaultCXOPort)
}
