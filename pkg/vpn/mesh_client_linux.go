//go:build linux && !android

// Package vpn pkg/vpn/mesh_client_linux.go c3-app-vpn
package vpn

import (
	"context"
	"fmt"
	"net"
	"strconv"

	"github.com/0magnet/router7/pkg/dns"
	miekgdns "github.com/miekg/dns"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skydns"
	"github.com/skycoin/skywire/pkg/vpnrouter/meshgw"
)

// meshClientGateway lets the host reach *.dmsg and *.skynet via a loopback resolver and
// OUTPUT REDIRECT. Opt-in, as it hijacks the host's DNS.
type meshClientGateway struct {
	log   logging.FieldLogger
	proxy net.Listener
	dnsU  *miekgdns.Server
	dnsT  *miekgdns.Server
	chain iptablesChain
}

// meshResolverUpstreams must match dns.NewServer's defaults. The DNS REDIRECT exempts them,
// or the resolver's own queries loop back into it.
var meshResolverUpstreams = []string{"8.8.8.8", "8.8.4.4"}

func (c *Client) startMeshGateway() (*meshClientGateway, error) {
	return startMeshClientGateway(context.Background(), c.cfg, c.logger())
}

// engine is nil here: this gateway works beside the tunnel, through iptables.
func (m *meshClientGateway) engine() *skydns.Engine { return nil }

// startMeshClientGateway starts the resolver and proxy and installs the OUTPUT rules until
// ctx is canceled. Call stop() to remove them. Requires root.
func startMeshClientGateway(ctx context.Context, cfg ClientConfig, log logging.FieldLogger) (*meshClientGateway, error) {
	if log == nil {
		log = logging.New()
	}
	cidr := cfg.MeshGatewayCIDR
	if cidr == "" {
		cidr = defaultMeshGatewayCIDR
	}
	gw, err := meshgw.New(cfg.MeshDial, cidr, cfg.MeshAliases, log)
	if err != nil {
		return nil, fmt.Errorf("mesh gateway: %w", err)
	}
	if cfg.MeshTLSMinter != nil {
		gw.EnableTLSMITM(cfg.MeshTLSMinter, 443)
		log.Info("mesh gateway: TLS-MITM on (HTTPS to *.dmsg/*.skynet; host must trust the CA)")
	}

	m := &meshClientGateway{log: log}

	// Transparent proxy on an ephemeral loopback port.
	proxy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("mesh gateway proxy listen: %w", err)
	}
	m.proxy = proxy
	proxyPort := proxy.Addr().(*net.TCPAddr).Port
	go func() {
		if serr := gw.ServeTransparent(ctx, proxy); serr != nil && ctx.Err() == nil {
			log.WithError(serr).Error("mesh gateway transparent proxy exited")
		}
	}()

	// Loopback resolver for the mesh zones. UDP takes an ephemeral port and TCP the same
	// number, so one REDIRECT port covers both.
	udpConn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		_ = proxy.Close() //nolint:errcheck
		return nil, fmt.Errorf("mesh gateway dns udp listen: %w", err)
	}
	dnsPort := udpConn.LocalAddr().(*net.UDPAddr).Port
	tcpLis, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(dnsPort))
	if err != nil {
		_ = proxy.Close()   //nolint:errcheck
		_ = udpConn.Close() //nolint:errcheck
		return nil, fmt.Errorf("mesh gateway dns tcp listen: %w", err)
	}
	resolver := dns.NewServer("127.0.0.1:"+strconv.Itoa(dnsPort), "local")
	gw.InstallDNS(resolver.Mux)
	m.dnsU = &miekgdns.Server{PacketConn: udpConn, Handler: resolver.Mux}
	m.dnsT = &miekgdns.Server{Listener: tcpLis, Handler: resolver.Mux}
	go func() {
		if serr := m.dnsU.ActivateAndServe(); serr != nil && ctx.Err() == nil {
			log.WithError(serr).Debug("mesh gateway dns (udp) exited")
		}
	}()
	go func() {
		if serr := m.dnsT.ActivateAndServe(); serr != nil && ctx.Err() == nil {
			log.WithError(serr).Debug("mesh gateway dns (tcp) exited")
		}
	}()

	if err := m.installRules(gw.PoolCIDR().String(), dnsPort, proxyPort); err != nil {
		m.stop()
		return nil, err
	}
	log.Infof("mesh gateway (client): *.dmsg/*.skynet → synthetic %s → proxy :%d; DNS via loopback :%d",
		gw.PoolCIDR(), proxyPort, dnsPort)
	return m, nil
}

// installRules adds the nat/OUTPUT REDIRECTs, DNS to the resolver (its upstreams exempted
// to avoid a loop) and synthetic-pool TCP to the proxy.
func (m *meshClientGateway) installRules(pool string, dnsPort, proxyPort int) error {
	m.chain = iptablesChain{table: "nat", hook: "OUTPUT", name: "SKYWIRE-MESH-OUTPUT"}
	if err := m.chain.create(); err != nil {
		return fmt.Errorf("mesh gateway: create the nat chain: %w", err)
	}
	var rules [][]string
	// Exempt the resolver's upstream queries FIRST (RETURN before the REDIRECT).
	for _, up := range meshResolverUpstreams {
		for _, proto := range []string{"udp", "tcp"} {
			rules = append(rules, []string{"-p", proto, "-d", up, "--dport", "53", "-j", "RETURN"})
		}
	}
	// Redirect all other DNS to the loopback resolver.
	for _, proto := range []string{"udp", "tcp"} {
		rules = append(rules, []string{"-p", proto, "--dport", "53", "-j", "REDIRECT", "--to-ports", strconv.Itoa(dnsPort)})
	}
	// Redirect synthetic-pool TCP to the transparent proxy.
	rules = append(rules, []string{"-p", "tcp", "-d", pool, "-j", "REDIRECT", "--to-ports", strconv.Itoa(proxyPort)})
	for _, rule := range rules {
		if err := m.chain.add(rule...); err != nil {
			return fmt.Errorf("mesh gateway OUTPUT rule %v: %w", rule, err)
		}
	}
	if err := m.chain.call(); err != nil {
		return fmt.Errorf("mesh gateway: call the nat chain: %w", err)
	}
	return nil
}

// stop tears down the nat rules and closes the resolver + proxy. Best-effort.
func (m *meshClientGateway) stop() {
	if m.chain.name != "" {
		if err := m.chain.remove(); err != nil {
			m.log.WithError(err).Warn("mesh gateway teardown: remove the nat chain")
		}
		m.chain = iptablesChain{}
	}
	if m.dnsU != nil {
		_ = m.dnsU.Shutdown() //nolint:errcheck
	}
	if m.dnsT != nil {
		_ = m.dnsT.Shutdown() //nolint:errcheck
	}
	if m.proxy != nil {
		_ = m.proxy.Close() //nolint:errcheck
	}
}
