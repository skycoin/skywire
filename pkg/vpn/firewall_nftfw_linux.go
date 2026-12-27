//go:build linux && nftfw

// Package vpn pkg/vpn/firewall_nftfw_linux.go c3-app-vpn
//
// The `nftfw` firewall backend: delegates to netctl.NFTFirewall (pure-Go
// nftables). Selected only under the `nftfw` build tag — the gokrazy appliance
// image, which ships no iptables binary. All rules land in one nftables table per
// user; teardown drops it.
package vpn

import (
	"net"
	"strings"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/vpn/netctl"
)

type nftFirewall struct {
	log logging.FieldLogger
	fw  *netctl.NFTFirewall
}

// newFirewall builds the nftables table of the user called name.
func newFirewall(log logging.FieldLogger, name string) (firewall, error) {
	fw, err := netctl.NewNFTFirewall("skywire-" + strings.ToLower(name))
	if err != nil {
		return nil, err
	}
	return &nftFirewall{log: log, fw: fw}, nil
}

func (n *nftFirewall) masquerade(oif string) error { return n.fw.Masquerade(oif) }

func (n *nftFirewall) forwardAccept(iif, oif string, stateful bool) error {
	return n.fw.ForwardAccept(iif, oif, stateful)
}

func (n *nftFirewall) clampMSS(oif string) error { return n.fw.ClampMSS(oif) }

func (n *nftFirewall) redirectTCP(hook fwHook, iif string, dst *net.IPNet, toPort uint16) error {
	h := netctl.HookPrerouting
	if hook == fwOutput {
		h = netctl.HookOutput
	}
	return n.fw.RedirectTCP(h, iif, dst, toPort)
}

func (n *nftFirewall) teardown() {
	if err := n.fw.Teardown(); err != nil {
		n.log.WithError(err).Warn("firewall teardown: drop skywire nft table")
	}
}
