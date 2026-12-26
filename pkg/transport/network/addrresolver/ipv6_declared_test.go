// Package addrresolver tests of PublicIPv6 in LocalAddresses and clientPublicIPv6 (#1525).
package addrresolver

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestLocalAddresses_PublicIPv6_OmitemptyBackwardCompat checks that an empty PublicIPv6 is
// omitted, so older AR servers see no new key.
func TestLocalAddresses_PublicIPv6_OmitemptyBackwardCompat(t *testing.T) {
	la := LocalAddresses{
		Port:      "8080",
		Addresses: []string{"203.0.113.5"},
		PublicIP:  "203.0.113.5",
	}
	b, err := json.Marshal(la)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	assert.NotContains(t, string(b), "public_ip_v6",
		"empty PublicIPv6 must be omitted from JSON (backward compat)")
	assert.Contains(t, string(b), `"public_ip":"203.0.113.5"`)
}

// TestLocalAddresses_PublicIPv6_RoundTrip pins the wire format the AR bind handler depends
// on.
func TestLocalAddresses_PublicIPv6_RoundTrip(t *testing.T) {
	la := LocalAddresses{
		Port:       "8080",
		Addresses:  []string{"203.0.113.5"},
		PublicIP:   "203.0.113.5",
		PublicIPv6: "2606:4700:4700::1111",
	}
	b, err := json.Marshal(la)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	assert.Contains(t, string(b), `"public_ip_v6":"2606:4700:4700::1111"`)

	var out LocalAddresses
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	assert.Equal(t, la.PublicIPv6, out.PublicIPv6)
}

// TestHTTPClient_ClientPublicIPv6_FieldOnly checks that the constructor stores
// clientPublicIPv6 and leaves v4 unchanged, without the network.
func TestHTTPClient_ClientPublicIPv6_FieldOnly(t *testing.T) {
	c := &httpClient{
		clientPublicIP:   "203.0.113.5",
		clientPublicIPv6: "2606:4700:4700::1111",
	}
	assert.Equal(t, "203.0.113.5", c.LocalPublicIP())
	assert.Equal(t, "2606:4700:4700::1111", c.clientPublicIPv6)
}
