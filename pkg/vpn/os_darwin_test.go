//go:build darwin

// Package vpn pkg/vpn/os_darwin_test.go c3-app-vpn
package vpn

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDNSServersParse(t *testing.T) {
	require.Equal(t, []string{"1.1.1.1", "2606:4700::1111"}, dnsServersParse("1.1.1.1\n2606:4700::1111\n"))
	require.Equal(t, []string{"Empty"}, dnsServersParse("There aren't any DNS Servers set on Wi-Fi.\n"))
	require.Equal(t, []string{"Empty"}, dnsServersParse(""))
}
