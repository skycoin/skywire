//go:build linux

// Package vpn pkg/vpn/os_server_linux.go c3-app-vpn
package vpn

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/util/osutil"
	"github.com/skycoin/skywire/pkg/vpn/netctl"
)

// errIPTablesMissing: the vpn-server sets the FORWARD policy and NAT through iptables.
var errIPTablesMissing = errors.New("iptables is not installed: install the iptables package")

const (
	getIPTablesForwardPolicyCMD    = "iptables -L | grep \"Chain FORWARD\" | tr -d '()' | awk '{print $4}'"
	setIPTablesForwardPolicyCMDFmt = "iptables --policy FORWARD %s"
	enableIPMasqueradingCMDFmt     = "iptables -t nat -A POSTROUTING -o %s -j MASQUERADE"
	disableIPMasqueradingCMDFmt    = "iptables -t nat -D POSTROUTING -o %s -j MASQUERADE"
	blockTUNToLocalNetCMDFmt       = "iptables -I FORWARD -i %s -d 192.168.0.0/16,172.16.0.0/12,10.0.0.0/8 -j DROP && iptables -I INPUT -i %s -d 192.168.0.0/16,172.16.0.0/12,10.0.0.0/8 -j DROP"
	allowTUNToLocalNetCMDFmt       = "iptables -D FORWARD -i %s -d 192.168.0.0/16,172.16.0.0/12,10.0.0.0/8 -j DROP && iptables -D INPUT -i %s -d 192.168.0.0/16,172.16.0.0/12,10.0.0.0/8 -j DROP"
)

// GetIPTablesForwardPolicy gets current policy for iptables `forward` chain.
func GetIPTablesForwardPolicy() (string, error) {
	if _, err := exec.LookPath("iptables"); err != nil {
		return "", errIPTablesMissing
	}
	outputBytes, err := osutil.RunElevatedWithResult("sh", "-c", getIPTablesForwardPolicyCMD)
	if err != nil {
		return "", err
	}
	if len(outputBytes) == 0 {
		return "", errPermissionDenied
	}
	return strings.TrimRight(string(outputBytes), "\n"), nil
}

// SetIPTablesForwardPolicy sets `policy` for iptables `forward` chain.
func SetIPTablesForwardPolicy(policy string) error {
	cmd := fmt.Sprintf(setIPTablesForwardPolicyCMDFmt, policy)
	return osutil.RunElevated("sh", "-c", cmd)
}

// SetIPTablesForwardAcceptPolicy sets ACCEPT policy for iptables `forward` chain.
func SetIPTablesForwardAcceptPolicy() error {
	const policy = "ACCEPT"
	return SetIPTablesForwardPolicy(policy)
}

// AllowTUNToLocalNetwork removes the rules of BlockTUNToLocalNetwork.
func AllowTUNToLocalNetwork(ifcName string) error {
	cmd := fmt.Sprintf(allowTUNToLocalNetCMDFmt, ifcName, ifcName)
	return osutil.RunElevated("sh", "-c", cmd)
}

// BlockTUNToLocalNetwork blocks what comes in on ifcName and goes to a private range.
// It matches the interface, because a client picks its source address itself.
func BlockTUNToLocalNetwork(ifcName string) error {
	cmd := fmt.Sprintf(blockTUNToLocalNetCMDFmt, ifcName, ifcName)
	return osutil.RunElevated("sh", "-c", cmd)
}

// GetIPv4ForwardingValue gets current value of IPv4 forwarding (via /proc — no
// sysctl binary needed).
func GetIPv4ForwardingValue() (string, error) {
	return netctl.GetIPv4Forwarding()
}

// GetIPv6ForwardingValue gets current value of IPv6 forwarding (via /proc).
func GetIPv6ForwardingValue() (string, error) {
	return netctl.GetIPv6Forwarding()
}

// SetIPv4ForwardingValue sets `val` value of IPv4 forwarding (via /proc).
func SetIPv4ForwardingValue(_ logging.FieldLogger, val string) error {
	if err := netctl.SetIPv4Forwarding(val); err != nil {
		if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
			return errPermissionDenied
		}
		return err
	}
	return nil
}

// SetIPv6ForwardingValue sets `val` value of IPv6 forwarding (via /proc).
func SetIPv6ForwardingValue(val string) error {
	if err := netctl.SetIPv6Forwarding(val); err != nil {
		if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
			return errPermissionDenied
		}
		return err
	}
	return nil
}

// EnableIPv4Forwarding enables IPv4 forwarding.
func EnableIPv4Forwarding(log logging.FieldLogger) error {
	return SetIPv4ForwardingValue(log, "1")
}

// EnableIPv6Forwarding enables IPv6 forwarding.
func EnableIPv6Forwarding() error {
	return SetIPv6ForwardingValue("1")
}

// EnableIPMasquerading enables IP masquerading for the interface with name `ifcName`.
func EnableIPMasquerading(_ logging.FieldLogger, ifcName string) error {
	cmd := fmt.Sprintf(enableIPMasqueradingCMDFmt, ifcName)
	return osutil.RunElevated("sh", "-c", cmd)
}

// DisableIPMasquerading disables IP masquerading for the interface with name `ifcName`.
func DisableIPMasquerading(_ logging.FieldLogger, ifcName string) error {
	cmd := fmt.Sprintf(disableIPMasqueradingCMDFmt, ifcName)
	return osutil.RunElevated("sh", "-c", cmd)
}
