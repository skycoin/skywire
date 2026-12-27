//go:build linux

// Package vpn pkg/vpn/router_linux.go c3-app-vpn
package vpn

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/util/osutil"
	"github.com/skycoin/skywire/pkg/vpn/netctl"
	"github.com/skycoin/skywire/pkg/vpnrouter"
	"github.com/skycoin/skywire/pkg/vpnrouter/meshgw"
)

// Router runs the downstream interface, DHCP/DNS, optional WiFi AP and NAT into the VPN.
// Construct with NewRouter, then Run.
type Router struct {
	cfg RouterConfig
	log logging.FieldLogger

	confDir string
	daemons []*exec.Cmd
	tunIfc  string

	// fw installs/removes the packet-filter + NAT rules — iptables (default) or
	// nftables (build tag nftfw). It owns its own teardown.
	fw firewall

	// mesh gateway (optional; nil cfg.MeshDial = off).
	meshGW    *meshgw.Gateway
	meshProxy net.Listener

	// state captured for restoration on teardown.
	prevForwarding string
	policyRouting  bool // true once the LAN→tun policy route+rule are installed
}

// lanPolicyTable is the routing table for downstream-LAN traffic. The router owns it
// exclusively and flushes it on teardown.
const lanPolicyTable = 142

// NewRouter validates cfg and returns a Router ready to Run. It does not touch
// any system state.
func NewRouter(cfg RouterConfig, log logging.FieldLogger) (*Router, error) {
	cfg = cfg.withDefaults()
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if log == nil {
		log = logging.New()
	}
	return &Router{cfg: cfg, log: log}, nil
}

// Run sets up the router, blocks until ctx is canceled, then tears down. It returns the
// setup error, or nil on clean shutdown.
func (r *Router) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := r.setup(ctx); err != nil {
		cancel() // teardown waits for the daemons this ends
		r.teardown()
		return err
	}
	r.log.Infof("vpn-router up: %s (%s) → %s; clients get %s via DHCP",
		r.cfg.LANInterface, r.variant(), r.tunIfc, r.cfg.Subnet)
	r.tunFollow(ctx)
	r.log.Info("vpn-router shutting down")
	r.teardown()
	return nil
}

// tunFollowInterval is how often the default route of the clients is checked.
const tunFollowInterval = 2 * time.Second

// tunFollow puts the default route back after vpn-client made its TUN again,
// until ctx ends. The kernel drops the route together with the old TUN.
func (r *Router) tunFollow(ctx context.Context) {
	t := time.NewTicker(tunFollowInterval)
	defer t.Stop()
	up := true
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		err := netctl.ReplaceDefaultRouteDev(r.tunIfc, lanPolicyTable)
		if up == (err == nil) {
			continue
		}
		if up = err == nil; up {
			r.log.Infof("%s is back, clients go through it again", r.tunIfc)
		} else {
			r.log.WithError(err).Warnf("%s is gone, clients have no internet until it is back", r.tunIfc)
		}
	}
}

func (r *Router) variant() string {
	if r.cfg.WiFi != nil {
		return "WiFi AP " + r.cfg.WiFi.SSID
	}
	return "ethernet"
}

func (r *Router) setup(ctx context.Context) error {
	if os.Geteuid() != 0 {
		// hostapd/dnsmasq + ip/iptables need privilege; the vpn apps run
		// elevated. Fail early with a clear message rather than partway through.
		r.log.Warn("vpn-router is not running as root — interface/daemon setup will likely fail")
	}

	dir, err := os.MkdirTemp("", "skywire-vpn-router-")
	if err != nil {
		return fmt.Errorf("temp dir: %w", err)
	}
	r.confDir = dir

	// Firewall backend (iptables by default; nftables under -tags nftfw). Built
	// before the mesh gateway + NAT, which install rules through it.
	fw, err := newFirewall(r.log, "ROUTER")
	if err != nil {
		return fmt.Errorf("firewall backend: %w", err)
	}
	r.fw = fw

	// 1. Bring up the downstream interface with the gateway address.
	if err := r.setupLANInterface(); err != nil {
		return err
	}

	// 2. WiFi-out: start hostapd so the interface actually beacons an AP.
	if r.cfg.WiFi != nil {
		if err := r.startHostapd(ctx); err != nil {
			return err
		}
	}

	// 3. Mesh gateway (optional), built before StartLAN so its DNS handlers join the LAN
	// resolver's mux, with its proxy and REDIRECT.
	if r.cfg.MeshDial != nil {
		if err := r.setupMeshGateway(ctx); err != nil {
			return err
		}
	}

	// 4. Embedded DHCP and DNS (router7). StartLAN blocks until ctx is canceled, so run it in
	// the background. r.meshGW is nil when off.
	go func() {
		if err := vpnrouter.StartLAN(ctx, r.cfg.LANInterface, r.confDir, r.meshGW); err != nil && ctx.Err() == nil {
			r.log.WithError(err).Error("embedded DHCP/DNS server exited")
		}
	}()

	// 5. Wait for the vpn-client tunnel, then forward + NAT into it.
	tun, err := r.awaitTUN(ctx)
	if err != nil {
		return err
	}
	r.tunIfc = tun
	return r.setupNAT()
}

// setupLANInterface flushes and assigns the gateway address to the downstream
// interface and brings it up.
func (r *Router) setupLANInterface() error {
	lan := r.cfg.LANInterface
	cidr := fmt.Sprintf("%s/%d", r.cfg.Gateway, r.cfg.prefixLen())
	// Flush any stale addressing, set ours, bring the link up.
	_ = netctl.FlushAddrs(lan) //nolint:errcheck // best-effort clean slate
	if err := netctl.AddrAdd(lan, cidr); err != nil {
		return fmt.Errorf("assign %s to %s: %w", cidr, lan, err)
	}
	if err := netctl.LinkUp(lan); err != nil {
		return fmt.Errorf("bring up %s: %w", lan, err)
	}
	r.log.Infof("downstream %s = %s", lan, cidr)
	return nil
}

func (r *Router) startHostapd(ctx context.Context) error {
	if _, err := exec.LookPath("hostapd"); err != nil {
		return fmt.Errorf("hostapd not found — install it for the WiFi-out variant: %w", err)
	}
	// Realtek SDIO radios (rtl8723bs) flap in AP mode unless power management is off. Best
	// effort, and the router setup guide has the persistent modprobe option.
	if err := osutil.RunElevated("iw", "dev", r.cfg.LANInterface, "set", "power_save", "off"); err != nil {
		r.log.WithError(err).Debugf("could not disable power_save on %s (harmless on non-Realtek radios)", r.cfg.LANInterface)
	}
	confPath := filepath.Join(r.confDir, "hostapd.conf")
	if err := os.WriteFile(confPath, []byte(r.cfg.WiFi.HostapdConf(r.cfg.LANInterface)), 0o600); err != nil {
		return fmt.Errorf("write hostapd.conf: %w", err)
	}
	return r.startDaemon(ctx, "hostapd", confPath)
}

// startDaemon launches a long-running child bound to ctx (killed on cancel) and
// records it for teardown.
func (r *Router) startDaemon(ctx context.Context, bin string, args ...string) error {
	cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // bin is a fixed daemon name, args are our generated conf paths
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", bin, err)
	}
	r.daemons = append(r.daemons, cmd)
	r.log.Infof("started %s (pid %d)", bin, cmd.Process.Pid)
	return nil
}

// awaitTUN resolves the configured tunnel interface, or polls for the first
// tun* interface to appear (vpn-client may start after the router).
func (r *Router) awaitTUN(ctx context.Context) (string, error) {
	deadline := time.NewTimer(90 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		if name := r.findTUN(); name != "" {
			return name, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-deadline.C:
			return "", fmt.Errorf("no VPN tunnel interface appeared within 90s — is the vpn-client app running and connected?")
		case <-tick.C:
		}
	}
}

// findTUN returns the configured tunnel interface if it exists, else the first
// tun* interface, else "".
func (r *Router) findTUN() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	if want := r.cfg.TUNInterface; want != "" {
		for _, ifc := range ifaces {
			if ifc.Name == want {
				return want
			}
		}
		return ""
	}
	for _, ifc := range ifaces {
		if strings.HasPrefix(ifc.Name, "tun") {
			return ifc.Name
		}
	}
	return ""
}

// setupNAT enables IPv4 forwarding and masquerades the downstream subnet out the
// tunnel, with targeted FORWARD rules downstream↔tunnel.
func (r *Router) setupNAT() error {
	prev, err := GetIPv4ForwardingValue()
	if err == nil {
		r.prevForwarding = prev
	}
	if err := EnableIPv4Forwarding(r.log); err != nil {
		return fmt.Errorf("enable IPv4 forwarding: %w", err)
	}
	if err := r.fw.masquerade(r.tunIfc); err != nil {
		return fmt.Errorf("masquerade out %s: %w", r.tunIfc, err)
	}

	// downstream → tunnel (new+established) and tunnel → downstream (established)
	if err := r.fw.forwardAccept(r.cfg.LANInterface, r.tunIfc, false); err != nil {
		return fmt.Errorf("forward %s→%s: %w", r.cfg.LANInterface, r.tunIfc, err)
	}
	if err := r.fw.forwardAccept(r.tunIfc, r.cfg.LANInterface, true); err != nil {
		return fmt.Errorf("forward %s→%s: %w", r.tunIfc, r.cfg.LANInterface, err)
	}
	r.log.Infof("NAT: %s → %s (masquerade)", r.cfg.LANInterface, r.tunIfc)

	// Clamp MSS to the path MTU, since the tunnel's is below 1500 and full-size segments
	// black-hole while ping works.
	if err := r.fw.clampMSS(r.tunIfc); err != nil {
		// Non-fatal: forwarding still works; large-segment flows may stall.
		r.log.WithError(err).Warn("could not install TCPMSS clamp (large downstream TCP flows may stall)")
	}

	if err := r.setupPolicyRouting(); err != nil {
		return err
	}
	return nil
}

// setupPolicyRouting routes only `iif <lan>` packets into the tun. The default route must
// stay, and a `from <subnet>` rule would also catch the router's own replies.
func (r *Router) setupPolicyRouting() error {
	lan := r.cfg.LANInterface

	// Without this the clients would use the main table, outside the VPN,
	// whenever the tun is gone.
	if err := netctl.UnreachableDefaultRoute(lanPolicyTable); err != nil {
		return fmt.Errorf("policy route (unreachable, table %d): %w", lanPolicyTable, err)
	}
	// default route via the tun device in our private table.
	if err := netctl.ReplaceDefaultRouteDev(r.tunIfc, lanPolicyTable); err != nil {
		return fmt.Errorf("policy route (default dev %s table %d): %w", r.tunIfc, lanPolicyTable, err)
	}
	// route traffic forwarded in from the LAN interface into that table
	// (AddRuleIif deletes any stale copy first so a restart doesn't stack rules).
	if err := netctl.AddRuleIif(lan, lanPolicyTable); err != nil {
		return fmt.Errorf("policy rule (iif %s lookup %d): %w", lan, lanPolicyTable, err)
	}
	r.policyRouting = true
	r.log.Infof("policy routing: iif %s → %s (table %d); router uplink + local services unchanged", lan, r.tunIfc, lanPolicyTable)
	return nil
}

// setupMeshGateway builds the gateway, proxy and PREROUTING REDIRECT for the synthetic
// pool. Mesh traffic bypasses the VPN tunnel.
func (r *Router) setupMeshGateway(ctx context.Context) error {
	gw, err := meshgw.New(r.cfg.MeshDial, r.cfg.MeshGatewayCIDR, r.cfg.MeshAliases, r.log)
	if err != nil {
		return fmt.Errorf("mesh gateway: %w", err)
	}
	if r.cfg.MeshTLSMinter != nil {
		gw.EnableTLSMITM(r.cfg.MeshTLSMinter, 443)
		r.log.Info("mesh gateway: TLS-MITM on (HTTPS to *.dmsg/*.skynet; clients must trust the CA)")
	}
	r.meshGW = gw

	// Transparent proxy on the gateway address, ephemeral port (no fixed-port
	// collision; the REDIRECT rule below is pinned to whatever we get).
	lis, err := net.Listen("tcp", net.JoinHostPort(r.cfg.Gateway.String(), "0"))
	if err != nil {
		return fmt.Errorf("mesh gateway proxy listen: %w", err)
	}
	r.meshProxy = lis
	port := lis.Addr().(*net.TCPAddr).Port
	go func() {
		if err := gw.ServeTransparent(ctx, lis); err != nil && ctx.Err() == nil {
			r.log.WithError(err).Error("mesh gateway transparent proxy exited")
		}
	}()

	if err := r.fw.redirectTCP(fwPrerouting, r.cfg.LANInterface, gw.PoolCIDR(), uint16(port)); err != nil { //nolint:gosec // ephemeral port fits uint16
		return fmt.Errorf("mesh gateway REDIRECT: %w", err)
	}
	r.log.Infof("mesh gateway: *.dmsg / *.skynet → synthetic %s → proxy :%d (dials over mesh)", gw.PoolCIDR().String(), port)
	return nil
}

// teardown reverses setup, best-effort (logs but does not abort on errors).
func (r *Router) teardown() {
	// Remove every firewall rule (masquerade, FORWARD, MSS clamp, mesh REDIRECT).
	if r.fw != nil {
		r.fw.teardown()
	}
	if r.meshProxy != nil {
		_ = r.meshProxy.Close() //nolint:errcheck // best-effort close on shutdown
	}
	// Remove the LAN→tun policy route+rule.
	if r.policyRouting {
		if err := netctl.DelRuleIif(r.cfg.LANInterface, lanPolicyTable); err != nil {
			r.log.WithError(err).Warn("teardown: remove policy rule")
		}
		if err := netctl.FlushTable(lanPolicyTable); err != nil {
			r.log.WithError(err).Warn("teardown: flush policy table")
		}
	}
	if r.prevForwarding != "" && r.prevForwarding != "1" {
		if err := SetIPv4ForwardingValue(r.log, r.prevForwarding); err != nil {
			r.log.WithError(err).Warn("teardown: restore IPv4 forwarding")
		}
	}
	// ctx cancellation already signals the daemons; wait so they're reaped.
	for _, cmd := range r.daemons {
		_ = cmd.Wait() //nolint:errcheck // killed by ctx; Wait just reaps
	}
	// Drop the gateway address we assigned.
	if r.cfg.LANInterface != "" && r.cfg.Gateway != nil {
		cidr := fmt.Sprintf("%s/%d", r.cfg.Gateway, r.cfg.prefixLen())
		if err := netctl.AddrDel(r.cfg.LANInterface, cidr); err != nil {
			r.log.WithError(err).Warn("teardown: remove downstream address")
		}
	}
	if r.confDir != "" {
		_ = os.RemoveAll(r.confDir) //nolint:errcheck // temp conf dir, best-effort
	}
}

// prefixLen returns the subnet prefix length. It lives here, as in router.go it would be
// unused on darwin and windows and fail lint.
func (c RouterConfig) prefixLen() int {
	if c.Subnet == nil {
		return 0
	}
	ones, _ := c.Subnet.Mask.Size()
	return ones
}
