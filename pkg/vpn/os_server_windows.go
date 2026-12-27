//go:build windows

// Package vpn pkg/vpn/os_server_windows.go c3-app-vpn
package vpn

import (
	"errors"
	"fmt"
	"strings"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/util/osutil"
)

// Windows vpn-server using WinNAT. NAT and forwarding are best-effort and only logged, and
// secure mode is not implemented, so BlockTUNToLocalNetwork fails closed.

const natName = "skywire-vpn"

// vpnInternalPrefixes are the private ranges VPN TUN subnets come from (see IPGenerator),
// registered as WinNAT internal prefixes.
var vpnInternalPrefixes = []string{"192.168.0.0/16", "172.16.0.0/12", "10.0.0.0/8"}

func psRun(args ...string) error {
	return osutil.Run("powershell", append([]string{"-Command"}, args...)...)
}

// GetIPv4ForwardingValue reads the IPEnableRouter registry value ("0"/"1").
func GetIPv4ForwardingValue() (string, error) {
	out, err := osutil.RunWithResult("powershell", "-Command",
		"(Get-ItemProperty -Path 'HKLM:\\SYSTEM\\CurrentControlSet\\Services\\Tcpip\\Parameters' -Name IPEnableRouter -ErrorAction SilentlyContinue).IPEnableRouter")
	if err != nil {
		return "0", nil // best-effort: assume disabled
	}
	if strings.TrimSpace(string(out)) == "1" {
		return "1", nil
	}
	return "0", nil
}

// SetIPv4ForwardingValue sets the IPEnableRouter registry value (best-effort).
func SetIPv4ForwardingValue(log logging.FieldLogger, val string) error {
	if err := psRun(fmt.Sprintf(
		"Set-ItemProperty -Path 'HKLM:\\SYSTEM\\CurrentControlSet\\Services\\Tcpip\\Parameters' -Name IPEnableRouter -Value %s",
		val)); err != nil {
		log.WithError(err).Warnf("windows vpn-server: set IPEnableRouter=%s failed (non-fatal)", val)
	}
	return nil
}

// EnableIPv4Forwarding enables the IP router (best-effort).
func EnableIPv4Forwarding(log logging.FieldLogger) error { return SetIPv4ForwardingValue(log, "1") }

// EnableIPMasquerading registers the VPN prefixes with WinNAT, best-effort. ifcName is
// unused since WinNAT is prefix-based.
func EnableIPMasquerading(log logging.FieldLogger, _ string) (bool, error) {
	// Clear any stale NAT from a previous run, then create ours. WinNAT takes one
	// prefix per NAT, so name them per prefix.
	_ = psRun(fmt.Sprintf("Remove-NetNat -Name '%s*' -Confirm:$false -ErrorAction SilentlyContinue", natName)) //nolint
	for i, prefix := range vpnInternalPrefixes {
		cmd := fmt.Sprintf("New-NetNat -Name '%s-%d' -InternalIPInterfaceAddressPrefix %s -ErrorAction SilentlyContinue",
			natName, i, prefix)
		if err := psRun(cmd); err != nil {
			log.WithError(err).Warnf("windows vpn-server: New-NetNat for %s failed (non-fatal)", prefix)
		}
	}
	return true, nil
}

// DisableIPMasquerading removes the VPN's WinNAT entries (best-effort).
func DisableIPMasquerading(log logging.FieldLogger, _ string) error {
	if err := psRun(fmt.Sprintf("Remove-NetNat -Name '%s*' -Confirm:$false -ErrorAction SilentlyContinue", natName)); err != nil {
		log.WithError(err).Warn("windows vpn-server: Remove-NetNat failed (non-fatal)")
	}
	return nil
}

// GetIPTablesForwardPolicy has no Windows analog; return a benign value so
// NewServer's save/restore bookkeeping is a no-op.
func GetIPTablesForwardPolicy() (string, error) { return "ACCEPT", nil }

// SetIPTablesForwardPolicy is a no-op on Windows.
func SetIPTablesForwardPolicy(_ string) error { return nil }

// SetIPTablesForwardAcceptPolicy is a no-op on Windows.
func SetIPTablesForwardAcceptPolicy() error { return nil }

// BlockTUNToLocalNetwork is not implemented on Windows and fails closed, so a client
// cannot reach the server's LAN.
func BlockTUNToLocalNetwork(string) error {
	return errors.New("vpn-server secure mode (per-client LAN isolation) is not yet implemented on Windows")
}

// AllowTUNToLocalNetwork is the cleanup counterpart to BlockTUNToLocalNetwork; a
// no-op on Windows since nothing was blocked.
func AllowTUNToLocalNetwork(string) error { return nil }
