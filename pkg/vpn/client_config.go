// Package vpn pkg/vpn/client_config.go c3-app-vpn
package vpn

import (
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skynetca"
	"github.com/skycoin/skywire/pkg/vpnrouter/meshgw"
)

// ClientConfig is a configuration for VPN client.
type ClientConfig struct {
	// Host puts the tunnel on the computer a browser visor runs on, through
	// its host bridge (SetHostNetwork). A native client is always there.
	Host       bool
	Killswitch bool
	ServerPK   cipher.PubKey
	DNSAddr    string
	// MuxRoutes above 1 dials over that many parallel routes, and MinHops of 2 or more forces
	// multihop. Both default to 0, the single-route dial.
	MuxRoutes int
	MinHops   int
	// DmsgFallback dials over dmsg if the skynet dial fails. Opt-in, since the dmsg server
	// sees both endpoint PKs and adds latency.
	DmsgFallback bool

	// MeshGateway (Linux only) resolves *.dmsg and *.skynet locally and proxies them over the
	// mesh, bypassing the tunnel. MeshDial must be set.
	MeshGateway bool
	// MeshGatewayCIDR is the synthetic-IP pool (empty = 100.64.0.0/16).
	MeshGatewayCIDR string
	// MeshDial performs the mesh dial for resolved names; the vpn-client app
	// wires it to its app.Client. Required when MeshGateway is true.
	MeshDial meshgw.MeshDial
	// MeshAliases maps friendly names to PKs (reach http://<alias>.dmsg). Optional.
	MeshAliases map[string]cipher.PubKey
	// MeshTLSMinter, when set, enables TLS-MITM for HTTPS to *.dmsg / *.skynet.
	// The host must trust the minter's CA. Optional.
	MeshTLSMinter skynetca.LeafMinter

	// Log receives the client's diagnostics. Nil uses the vpn_client module logger.
	Log logging.FieldLogger
}
