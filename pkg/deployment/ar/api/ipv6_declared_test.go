// Package api tests that bind uses a declared public PublicIPv6 for RemoteAddrV6 when the
// observed source is v4, and ignores private or non-v6 values (#1525).
package api

import (
	"net"
	"testing"
)

// TestIsPublicIPv6 checks the validator for declared PublicIPv6. Documentation ranges are
// accepted, while loopback, link-local, ULA, v4 and garbage are rejected.
func TestIsPublicIPv6(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want bool
	}{
		{"public v6 (doc range, accepted: no stdlib flag)", "2001:db8::1", true},
		{"public v6 cloudflare", "2606:4700:4700::1111", true},
		{"v6 loopback", "::1", false},
		{"v6 link-local unicast", "fe80::1", false},
		{"v6 ULA fc00::/7", "fd00::1", false},
		{"v6 unspecified ::", "::", false}, // To4()==nil but loopback semantics? Go treats :: as unspecified, not loopback. Falls through. Documenting current behavior:
		{"v4 string rejected", "203.0.113.5", false},
		{"v4-mapped v6 rejected", "::ffff:203.0.113.5", false},
		{"empty", "", false},
		{"garbage", "not-an-ip", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := isPublicIPv6(net.ParseIP(tc.in))
			if got != tc.want {
				t.Errorf("isPublicIPv6(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}
