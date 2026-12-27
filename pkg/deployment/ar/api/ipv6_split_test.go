// Package api tests splitFamilyAddr on bare hosts, host:port and edge cases, which lets a
// dual-stack visor register both families (#1525).
package api

import (
	"testing"
)

func TestSplitFamilyAddr(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		wantV4 string
		wantV6 string
	}{
		// STCPR-style bare host inputs.
		{"v4 bare host", "203.0.113.5", "203.0.113.5", ""},
		{"v6 bare host", "2001:db8::1", "", "2001:db8::1"},
		{"v6 loopback", "::1", "", "::1"},

		// SUDPH-style host:port inputs.
		{"v4 host:port", "203.0.113.5:5060", "203.0.113.5:5060", ""},
		{"v6 host:port bracketed", "[2001:db8::1]:5060", "", "[2001:db8::1]:5060"},

		// Unparseable or empty input stays in RemoteAddr, so hostname PublicIP values still work.
		{"non-IP hostname", "visor.example.com", "visor.example.com", ""},
		{"empty", "", "", ""},

		// IPv4-mapped IPv6 is v4 traffic and must classify as v4 to avoid a useless v6 route.
		{"v4-mapped v6", "::ffff:203.0.113.5", "::ffff:203.0.113.5", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v4, v6 := splitFamilyAddr(tc.in)
			if v4 != tc.wantV4 || v6 != tc.wantV6 {
				t.Errorf("splitFamilyAddr(%q) = (%q, %q); want (%q, %q)",
					tc.in, v4, v6, tc.wantV4, tc.wantV6)
			}
		})
	}
}
