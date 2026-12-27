//go:build linux

// Package vpn pkg/vpn/firewall_chain_linux.go c3-app-vpn
package vpn

import (
	"github.com/skycoin/skywire/pkg/util/osutil"
)

// iptablesChain is a chain of our own, called from the built-in chain hook. A run
// that was killed leaves it behind, and the next run finds and empties it by name.
type iptablesChain struct {
	table, hook, name string
}

func (c iptablesChain) run(args ...string) error {
	return osutil.RunElevated("iptables", append([]string{"-t", c.table}, args...)...)
}

// create makes the chain, empty and not called yet.
func (c iptablesChain) create() error {
	_ = c.remove() //nolint:errcheck // usually there is none
	return c.run("-N", c.name)
}

func (c iptablesChain) add(rule ...string) error {
	return c.run(append([]string{"-A", c.name}, rule...)...)
}

// call sends the packets of the hook through the chain.
func (c iptablesChain) call() error {
	return c.run("-A", c.hook, "-j", c.name)
}

func (c iptablesChain) remove() error {
	for c.run("-D", c.hook, "-j", c.name) == nil { //nolint:revive // one call per run that was killed
	}
	if err := c.run("-F", c.name); err != nil {
		return err
	}
	return c.run("-X", c.name)
}
