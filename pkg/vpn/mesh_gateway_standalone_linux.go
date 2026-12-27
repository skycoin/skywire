//go:build linux

// Package vpn pkg/vpn/mesh_gateway_standalone_linux.go c3-app-vpn
//
// Standalone mesh gateway for a board behind the LAN's own router, which forwards .dmsg
// and .skynet DNS and static-routes the synthetic pool to it.
package vpn

import (
	"context"
	"fmt"
	"net"
	"strconv"

	miekgdns "github.com/miekg/dns"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skynetca"
	"github.com/skycoin/skywire/pkg/vpn/netctl"
	"github.com/skycoin/skywire/pkg/vpnrouter/meshgw"
)

// defaultMeshGatewayDNSPort is the gateway's DNS port. A board already running a resolver
// on 53 can pick another and tell the router.
const defaultMeshGatewayDNSPort = 53

// MeshGatewayConfig configures a standalone mesh gateway (RunMeshGatewayOnly).
type MeshGatewayConfig struct {
	// LANInterface is where LAN traffic arrives. Required, so the REDIRECT never catches the
	// board's own upstream traffic.
	LANInterface string

	// BindIP is where DNS and proxy listen (nil means all). Set the board's LAN IP to avoid
	// exposing DNS elsewhere.
	BindIP net.IP

	// DNSPort is the mesh-name DNS port. 0 = defaultMeshGatewayDNSPort (53).
	DNSPort int

	// CIDR is the synthetic-IP pool (default defaultMeshGatewayCIDR, 100.64.0.0/16), which the
	// upstream router must static-route to this board.
	CIDR string

	// MeshDial dials the mesh for a resolved (scheme, pk, port). Required — from
	// the vpn-router app it is vpn.MeshDialer(appClient).
	MeshDial meshgw.MeshDial

	// Aliases (optional) maps friendly names → PK for names that aren't a raw PK.
	Aliases map[string]cipher.PubKey

	// TLSMinter (optional) enables TLS-MITM for HTTPS to `.dmsg` / `.skynet`
	// (port 443). LAN clients must trust the minter's CA.
	TLSMinter skynetca.LeafMinter
}

func (c MeshGatewayConfig) dnsPort() int {
	if c.DNSPort == 0 {
		return defaultMeshGatewayDNSPort
	}
	return c.DNSPort
}

func (c MeshGatewayConfig) bindHost() string {
	if c.BindIP == nil {
		return "0.0.0.0"
	}
	return c.BindIP.String()
}

// RunMeshGatewayOnly runs the standalone gateway until ctx is canceled, then removes its
// REDIRECT and forwarding state.
func RunMeshGatewayOnly(ctx context.Context, cfg MeshGatewayConfig, log logging.FieldLogger) error {
	if log == nil {
		log = logging.New()
	}
	if cfg.LANInterface == "" {
		return fmt.Errorf("mesh gateway: LAN interface is required (the REDIRECT iif)")
	}
	if cfg.MeshDial == nil {
		return fmt.Errorf("mesh gateway: MeshDial is required")
	}

	gw, err := meshgw.New(cfg.MeshDial, cfg.CIDR, cfg.Aliases, log)
	if err != nil {
		return fmt.Errorf("mesh gateway: %w", err)
	}
	if cfg.TLSMinter != nil {
		gw.EnableTLSMITM(cfg.TLSMinter, 443)
		log.Info("mesh gateway: TLS-MITM on (HTTPS to *.dmsg/*.skynet; clients must trust the CA)")
	}

	// Forwarded LAN traffic needs IPv4 forwarding. Save the old value and restore it on
	// teardown.
	prevForwarding, ferr := netctl.GetIPv4Forwarding()
	if ferr != nil {
		log.WithError(ferr).Warn("mesh gateway: could not read net.ipv4.ip_forward (continuing)")
	} else if err := netctl.SetIPv4Forwarding("1"); err != nil {
		return fmt.Errorf("mesh gateway: enable IPv4 forwarding: %w", err)
	}
	defer func() {
		if ferr == nil && prevForwarding != "1" {
			if err := netctl.SetIPv4Forwarding(prevForwarding); err != nil {
				log.WithError(err).Warn("mesh gateway: could not restore net.ipv4.ip_forward")
			}
		}
	}()

	fw, err := newFirewall(log, "MESHGW")
	if err != nil {
		return fmt.Errorf("mesh gateway: firewall backend: %w", err)
	}
	defer fw.teardown()

	// Bind all interfaces on an ephemeral port and pin REDIRECT to it. SO_ORIGINAL_DST
	// recovers the synthetic IP whatever the bind address.
	lis, err := net.Listen("tcp", net.JoinHostPort("0.0.0.0", "0"))
	if err != nil {
		return fmt.Errorf("mesh gateway: transparent proxy listen: %w", err)
	}
	defer lis.Close() //nolint:errcheck // best-effort close on shutdown
	port := lis.Addr().(*net.TCPAddr).Port
	go func() {
		if err := gw.ServeTransparent(ctx, lis); err != nil && ctx.Err() == nil {
			log.WithError(err).Error("mesh gateway transparent proxy exited")
		}
	}()

	if err := fw.redirectTCP(fwPrerouting, cfg.LANInterface, gw.PoolCIDR(), uint16(port)); err != nil { //nolint:gosec // ephemeral port fits uint16
		return fmt.Errorf("mesh gateway: REDIRECT: %w", err)
	}

	// DNS serves only .dmsg and .skynet and refuses the rest, as it sits behind the LAN's real
	// resolver.
	mux := miekgdns.NewServeMux()
	gw.InstallDNS(mux)
	dnsAddr := net.JoinHostPort(cfg.bindHost(), strconv.Itoa(cfg.dnsPort()))
	dnsErr := make(chan error, 2)
	for _, network := range []string{"udp", "tcp"} {
		s := &miekgdns.Server{Addr: dnsAddr, Net: network, Handler: mux}
		go func() { dnsErr <- s.ListenAndServe() }()
		go func() { <-ctx.Done(); _ = s.Shutdown() }() //nolint:errcheck // best-effort shutdown
	}

	log.Infof("mesh gateway (standalone): DNS %s serves *.dmsg/*.skynet → synthetic %s → proxy :%d (dials over mesh)",
		dnsAddr, gw.PoolCIDR().String(), port)
	log.Infof("mesh gateway: on the LAN router, forward .dmsg/.skynet DNS to %s:%d and static-route %s to this board",
		cfg.bindHost(), cfg.dnsPort(), gw.PoolCIDR().String())

	select {
	case <-ctx.Done():
		log.Info("mesh gateway shutting down")
		return nil
	case err := <-dnsErr:
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("mesh gateway: DNS server exited: %w", err)
	}
}
