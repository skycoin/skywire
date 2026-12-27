//go:build linux && !nftfw

// Package vpn pkg/vpn/firewall_iptables_linux.go c3-app-vpn
//
// The default firewall backend, on the iptables command. The nftables one
// (firewall_nftfw_linux.go) replaces it under the `nftfw` build tag.
package vpn

import (
	"net"
	"strconv"

	"github.com/skycoin/skywire/pkg/logging"
)

type iptablesFirewall struct {
	log    logging.FieldLogger
	name   string
	chains map[iptablesChain]bool // those in use
}

// newFirewall builds the iptables backend for the user called name, and removes
// what a killed run of it left. Rules are added later and report their own errors.
func newFirewall(log logging.FieldLogger, name string) (firewall, error) {
	f := &iptablesFirewall{log: log, name: name, chains: make(map[iptablesChain]bool)}
	for _, c := range []iptablesChain{
		f.chain("nat", "POSTROUTING"), f.chain("nat", "PREROUTING"), f.chain("nat", "OUTPUT"),
		f.chain("filter", "FORWARD"), f.chain("mangle", "FORWARD"),
	} {
		_ = c.remove() //nolint:errcheck // usually there is none
	}
	return f, nil
}

func (f *iptablesFirewall) chain(table, hook string) iptablesChain {
	return iptablesChain{table: table, hook: hook, name: "SKYWIRE-" + f.name + "-" + hook}
}

func (f *iptablesFirewall) add(table, hook string, rule ...string) error {
	c := f.chain(table, hook)
	if !f.chains[c] {
		if err := c.create(); err != nil {
			return err
		}
		f.chains[c] = true
		if err := c.call(); err != nil {
			return err
		}
	}
	return c.add(rule...)
}

func (f *iptablesFirewall) masquerade(oif string) error {
	return f.add("nat", "POSTROUTING", "-o", oif, "-j", "MASQUERADE")
}

func (f *iptablesFirewall) forwardAccept(iif, oif string, stateful bool) error {
	rule := []string{"-i", iif, "-o", oif}
	if stateful {
		rule = append(rule, "-m", "state", "--state", "RELATED,ESTABLISHED")
	}
	return f.add("filter", "FORWARD", append(rule, "-j", "ACCEPT")...)
}

func (f *iptablesFirewall) clampMSS(oif string) error {
	return f.add("mangle", "FORWARD", "-o", oif,
		"-p", "tcp", "-m", "tcp", "--tcp-flags", "SYN,RST", "SYN",
		"-j", "TCPMSS", "--clamp-mss-to-pmtu")
}

func (f *iptablesFirewall) redirectTCP(hook fwHook, iif string, dst *net.IPNet, toPort uint16) error {
	chain := "PREROUTING"
	if hook == fwOutput {
		chain = "OUTPUT"
	}
	var rule []string
	if iif != "" {
		rule = append(rule, "-i", iif)
	}
	return f.add("nat", chain, append(rule, "-d", dst.String(), "-p", "tcp",
		"-j", "REDIRECT", "--to-ports", strconv.Itoa(int(toPort)))...)
}

func (f *iptablesFirewall) teardown() {
	for c := range f.chains {
		if err := c.remove(); err != nil {
			f.log.WithError(err).Warnf("firewall teardown: remove chain %s", c.name)
		}
	}
	clear(f.chains)
}
