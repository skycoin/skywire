// Package dmsgdisc pkg/services/dmsgdisc/config.go c3-vis-appsvc
//
// The dmsg-discovery JSON schema, shared by the standalone config file and the services.json
// block.
package dmsgdisc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"

	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/services"
)

// Config is the dmsg-discovery configuration, mirroring the cobra flags. The block's "type"
// and "name" keys are accepted and ignored.
type Config struct {
	Path string `json:"-"`

	// Common Mode is "http" or "dual", since dmsg-servers register over plain HTTP. A zero
	// EntryTimeout disables expiry, so stale entries accumulate.
	services.Common

	// AuthPassphrase, when non-empty, gates official-server
	// registration with a shared secret.
	AuthPassphrase string `json:"auth_passphrase,omitempty"`
	// OfficialServers is a list of PKs treated as "official" — they
	// can register without the auth passphrase. Hex-encoded PKs.
	OfficialServers []string `json:"official_servers,omitempty"`
	// ChartsAddr serves only the charts page over plain HTTP. Empty disables it.
	ChartsAddr string `json:"charts_addr,omitempty"`
	// DmsgServerType filters dmsg-servers by their declared type.
	DmsgServerType string `json:"dmsg_server_type,omitempty"`
	// EnableLoadTesting allows sending fake load to the discovery.
	EnableLoadTesting bool `json:"enable_load_testing,omitempty"`
	// Whitelist is the network-monitor PKs allowed to deregister
	// stale entries. Hex-encoded PKs.
	Whitelist []string `json:"whitelist_keys,omitempty"`

	// DmsgServers is the static transit set preloaded at startup. If empty, the embedded keyring
	// is used.
	DmsgServers []*disc.Entry `json:"dmsg_servers,omitempty"`
}

// LoadFile reads a Config from path. Unknown fields are an error, which catches typos.
func LoadFile(path string) (*Config, error) {
	data, err := os.ReadFile(path) //nolint:gosec
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}
	var c Config
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("parse config %q: %w", path, err)
	}
	c.Path = path
	return &c, nil
}

// ParseBlock decodes a services.json block into a Config. Unknown fields are allowed, since
// the supervisor's "type" and "name" keys are in the same object.
func ParseBlock(raw []byte) (*Config, error) {
	var c Config
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("dmsg-discovery: parse block: %w", err)
	}
	return &c, nil
}
