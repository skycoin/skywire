//go:build linux && !android

// Package vpn pkg/vpn/server_host_linux_test.go c3-app-vpn
// The Netns tests use the real iptables: unshare -rn go test -run Netns ./pkg/vpn/
package vpn

import (
	"net"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/vishvananda/netlink"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/vpn/netctl"
)

// netnsNeed skips the test outside a throwaway net namespace.
func netnsNeed(t *testing.T) {
	t.Helper()
	links, err := net.Interfaces()
	require.NoError(t, err)
	if len(links) != 1 {
		t.Skip("not in a net namespace of its own (run under `unshare -rn`)")
	}
	if err := netctl.LinkUp("lo"); err != nil {
		t.Skipf("no rights in this net namespace: %v", err)
	}
	if err := exec.Command("iptables", "-L").Run(); err != nil {
		t.Skipf("no iptables: %v", err)
	}
}

func hostState(t *testing.T) string {
	t.Helper()
	fwd, err := GetIPv4ForwardingValue()
	require.NoError(t, err)
	nat, err := exec.Command("iptables", "-t", "nat", "-S").CombinedOutput()
	require.NoError(t, err, string(nat))
	filter, err := exec.Command("iptables", "-S").CombinedOutput()
	require.NoError(t, err, string(filter))
	return "forwarding " + fwd + "\n" + string(nat) + string(filter)
}

func testServer(t *testing.T) *Server {
	t.Helper()
	policy, err := GetIPTablesForwardPolicy()
	require.NoError(t, err)
	fwd, err := GetIPv4ForwardingValue()
	require.NoError(t, err)
	return &Server{
		log: logging.MustGetLogger("vpn-server-test"), closeC: make(chan struct{}), sessions: map[net.Conn]struct{}{},
		defaultNetworkInterface: "lo", ipv4ForwardingVal: fwd, iptablesForwardPolicy: policy,
	}
}

func TestServerHostRestoreNetns(t *testing.T) {
	netnsNeed(t)
	require.NoError(t, netctl.SetIPv4Forwarding("0"))
	require.NoError(t, exec.Command("iptables", "--policy", "FORWARD", "DROP").Run())
	before := hostState(t)

	s := testServer(t)
	require.NoError(t, s.hostSetup())
	require.Contains(t, hostState(t), "MASQUERADE")
	require.Contains(t, hostState(t), "forwarding 1")
	require.NoError(t, s.Close())
	s.hostRestore() // the return of Serve
	require.Equal(t, before, hostState(t))
	require.ErrorIs(t, s.hostSetup(), net.ErrClosed, "a closed server changed the host")
	require.Equal(t, before, hostState(t))
}

// The operator has the same rule for something else. It must still be there.
func TestServerKeepsOperatorRuleNetns(t *testing.T) {
	netnsNeed(t)
	require.NoError(t, exec.Command("iptables", "-t", "nat", "-A", "POSTROUTING", "-o", "lo", "-j", "MASQUERADE").Run())
	before := hostState(t)
	s := testServer(t)
	require.NoError(t, s.hostSetup())
	require.Equal(t, 1, strings.Count(hostState(t), "MASQUERADE"))
	require.NoError(t, s.Close())
	require.Equal(t, before, hostState(t))
}

func TestServerCloseEndsSessions(t *testing.T) {
	s := &Server{log: logging.MustGetLogger("vpn-server-test"), closeC: make(chan struct{}), sessions: map[net.Conn]struct{}{}}
	a, b := net.Pipe()
	defer b.Close() //nolint:errcheck
	require.True(t, s.sessionAdd(a))
	cleaned := false
	go func() {
		defer s.sessionRemove(a)
		_, _ = a.Read(make([]byte, 1)) //nolint:errcheck
		time.Sleep(50 * time.Millisecond)
		cleaned = true
	}()
	require.NoError(t, s.Close())
	require.True(t, cleaned, "Close did not wait for the session's cleanup")
	require.False(t, s.sessionAdd(b), "a closed server took a new session")
}

// The TUN goes and comes back while the router runs, as when vpn-client restarts.
func TestRouterFollowsTUNNetns(t *testing.T) {
	netnsNeed(t)
	tun := &netlink.Dummy{LinkAttrs: netlink.LinkAttrs{Name: "tunfollow"}}
	up := func() {
		require.NoError(t, netlink.LinkAdd(tun))
		require.NoError(t, netctl.LinkUp("tunfollow"))
	}
	via := func() string {
		out, _ := exec.Command("ip", "route", "show", "table", "142").CombinedOutput() //nolint:errcheck
		return string(out)
	}
	up()
	r := &Router{cfg: RouterConfig{LANInterface: "lo"}, log: logging.MustGetLogger("vpn-router-test"), tunIfc: "tunfollow"}
	require.NoError(t, r.setupPolicyRouting())
	require.Contains(t, via(), "tunfollow")
	go r.tunFollow(t.Context())

	require.NoError(t, netlink.LinkDel(tun))
	require.NotContains(t, via(), "tunfollow")
	require.Contains(t, via(), "unreachable default", "clients would leave through the main table")
	up()
	require.Eventually(t, func() bool { return strings.Contains(via(), "dev tunfollow") }, 10*time.Second, 100*time.Millisecond)
	require.NoError(t, netctl.FlushTable(lanPolicyTable))
	require.Empty(t, via())
}

// The rules of a run that was killed point at ports nobody listens on. The next
// run must replace them, and its own stop must leave nothing.
func TestFirewallAfterKillNetns(t *testing.T) {
	netnsNeed(t)
	log := logging.MustGetLogger("vpn-firewall-test")
	before := hostState(t)
	_, pool, err := net.ParseCIDR("100.64.0.0/10")
	require.NoError(t, err)

	killed := &meshClientGateway{log: log}
	require.NoError(t, killed.installRules(pool.String(), 1111, 1112))
	fw, err := newFirewall(log, "ROUTER")
	require.NoError(t, err)
	require.NoError(t, fw.redirectTCP(fwPrerouting, "lo", pool, 1113))
	require.NoError(t, fw.masquerade("lo"))

	mesh := &meshClientGateway{log: log}
	require.NoError(t, mesh.installRules(pool.String(), 2222, 2223))
	fw, err = newFirewall(log, "ROUTER")
	require.NoError(t, err)
	require.NoError(t, fw.redirectTCP(fwPrerouting, "lo", pool, 2224))
	require.NoError(t, fw.forwardAccept("lo", "lo", true))
	require.NoError(t, fw.clampMSS("lo"))
	require.NotContains(t, hostState(t), "--to-ports 111")
	require.Contains(t, hostState(t), "--to-ports 2222")
	require.Contains(t, hostState(t), "--to-ports 2224")

	mesh.stop()
	fw.teardown()
	require.Equal(t, before, hostState(t))
}
