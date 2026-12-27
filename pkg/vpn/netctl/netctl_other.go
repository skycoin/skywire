//go:build !linux

// Package netctl pkg/vpn/netctl/netctl_other.go c3-app-vpn
//
// netctl is Linux-only. These stubs keep other platforms building and are never called.
package netctl

import "errors"

var errUnsupported = errors.New("netctl: only supported on Linux")

// FlushAddrs is unsupported off Linux.
func FlushAddrs(string) error { return errUnsupported }

// AddrAdd is unsupported off Linux.
func AddrAdd(string, string) error { return errUnsupported }

// AddrDel is unsupported off Linux.
func AddrDel(string, string) error { return errUnsupported }

// LinkUp is unsupported off Linux.
func LinkUp(string) error { return errUnsupported }

// SetMTU is unsupported off Linux.
func SetMTU(string, int) error { return errUnsupported }

// RouteReplaceViaGateway is unsupported off Linux.
func RouteReplaceViaGateway(string, string) error { return errUnsupported }

// RouteAddViaGateway is unsupported off Linux.
func RouteAddViaGateway(string, string) error { return errUnsupported }

// RouteDelViaGateway is unsupported off Linux.
func RouteDelViaGateway(string, string) error { return errUnsupported }

// RouteReplaceDev is unsupported off Linux.
func RouteReplaceDev(string, string) error { return errUnsupported }

// RouteDelDev is only supported on Linux.
func RouteDelDev(string, string) error { return errUnsupported }

// IPv6Routed is only supported on Linux.
func IPv6Routed() bool { return false }

// ReplaceDefaultRouteDev is unsupported off Linux.
func ReplaceDefaultRouteDev(string, int) error { return errUnsupported }

// UnreachableDefaultRoute is unsupported off Linux.
func UnreachableDefaultRoute(int) error { return errUnsupported }

// FlushTable is unsupported off Linux.
func FlushTable(int) error { return errUnsupported }

// AddRuleIif is unsupported off Linux.
func AddRuleIif(string, int) error { return errUnsupported }

// DelRuleIif is unsupported off Linux.
func DelRuleIif(string, int) error { return errUnsupported }

// GetIPv4Forwarding is unsupported off Linux.
func GetIPv4Forwarding() (string, error) { return "", errUnsupported }

// SetIPv4Forwarding is unsupported off Linux.
func SetIPv4Forwarding(string) error { return errUnsupported }
