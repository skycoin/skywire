//go:build !js

package spec

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestLocalRelay_RoundTrip checks local_relay survives the hand-written codec, which
// silently drops fields it does not name.
func TestLocalRelay_RoundTrip(t *testing.T) {
	const raw = `{"discovery":"http://disc.example","local_relay":{"enabled":true,"socket":"/run/skywire/relay.sock","socket_mode":"0660","allowed_keys":["024ec47420176680816e0406250e7156465e4531f5b26057c9f6297bb0303558c7"]}}`

	var c DmsgConfig
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if c.LocalRelay == nil {
		t.Fatal("local_relay not parsed from JSON")
	}
	if c.LocalRelay.Enabled == nil || !*c.LocalRelay.Enabled {
		t.Fatal("local_relay.enabled not parsed")
	}
	if c.LocalRelay.Socket != "/run/skywire/relay.sock" {
		t.Fatalf("local_relay.socket = %q", c.LocalRelay.Socket)
	}
	if c.LocalRelay.SocketMode != "0660" {
		t.Fatalf("local_relay.socket_mode = %q", c.LocalRelay.SocketMode)
	}
	if len(c.LocalRelay.AllowedKeys) != 1 {
		t.Fatalf("local_relay.allowed_keys = %v", c.LocalRelay.AllowedKeys)
	}

	out, err := json.Marshal(c)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, want := range []string{`"local_relay"`, `"enabled":true`, `"socket":"/run/skywire/relay.sock"`, `"socket_mode":"0660"`} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("missing %s in %s", want, out)
		}
	}

	// Unset is omitted: a generated config carries no acceptor, and the
	// feature stays opt-in.
	c.LocalRelay = nil
	out, err = json.Marshal(c)
	if err != nil {
		t.Fatalf("marshal default: %v", err)
	}
	if strings.Contains(string(out), "local_relay") {
		t.Fatalf("nil local_relay should be omitted: %s", out)
	}
}

// TestLocalRelayEnabledDefaultsOn checks that unset means on while an explicit false still
// turns the relay off.
func TestLocalRelayEnabledDefaultsOn(t *testing.T) {
	enabled := func(c *DmsgLocalRelayConfig) bool {
		// The visor's gate, verbatim (initLocalDmsgRelay).
		return c.Enabled == nil || *c.Enabled
	}

	no, yes := false, true
	for _, tc := range []struct {
		name string
		cfg  *DmsgLocalRelayConfig
		want bool
	}{
		{"unset means on", &DmsgLocalRelayConfig{}, true},
		{"explicit true stays on", &DmsgLocalRelayConfig{Enabled: &yes}, true},
		{"explicit false is honored", &DmsgLocalRelayConfig{Enabled: &no}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := enabled(tc.cfg); got != tc.want {
				t.Fatalf("enabled = %v, want %v", got, tc.want)
			}
		})
	}

	// An explicit false must survive JSON, or a relay the operator turned off is re-enabled.
	var c DmsgConfig
	if err := json.Unmarshal([]byte(`{"local_relay":{"enabled":false}}`), &c); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if c.LocalRelay == nil || c.LocalRelay.Enabled == nil || *c.LocalRelay.Enabled {
		t.Fatalf("explicit false not parsed: %+v", c.LocalRelay)
	}
	out, err := json.Marshal(c)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(out), `"enabled":false`) {
		t.Fatalf("explicit false dropped on write: %s", out)
	}
}
