//go:build linux

// Package commands cmd/apps/vpn-router/commands/meshgw_linux.go c4-app-vpn
package commands

import (
	"context"
	"fmt"
	"net"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/vpn"
	"github.com/skycoin/skywire/pkg/vpnrouter/meshgw"
)

// runMeshGatewayOnly runs a standalone mesh gateway until ctx is canceled. It is Linux-only,
// as the REDIRECT needs netfilter.
func (o options) runMeshGatewayOnly(ctx context.Context, dial meshgw.MeshDial, logger logging.FieldLogger) error {
	if o.lanIfc == "" {
		return fmt.Errorf("--mesh-gateway-only needs --lan-ifc (the interface LAN traffic arrives on)")
	}
	cfg := vpn.MeshGatewayConfig{
		LANInterface: o.lanIfc,
		DNSPort:      o.meshDNSPort,
		CIDR:         o.meshGWCIDR,
		MeshDial:     dial,
	}
	if o.meshBind != "" {
		if cfg.BindIP = net.ParseIP(o.meshBind); cfg.BindIP == nil {
			return fmt.Errorf("invalid --mesh-bind %q", o.meshBind)
		}
	}
	if len(o.meshAliases) > 0 {
		aliases, err := vpn.ParseMeshAliases(o.meshAliases)
		if err != nil {
			return err
		}
		cfg.Aliases = aliases
	}
	if o.meshTLS {
		minter, err := vpn.LoadOrCreateMeshCA(o.meshCACert, o.meshCAKey, defaultMeshCADir)
		if err != nil {
			return err
		}
		cfg.TLSMinter = minter
	}
	return vpn.RunMeshGatewayOnly(ctx, cfg, logger)
}
