// Package dmsgboot pkg/dmsg/dmsgboot/svcconfig.go c1-net-dmsg
package dmsgboot

import (
	"net/url"
	"strings"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
)

// DmsgConfig is the dmsg block in each service's config, mirroring the visor's but as a
// single object only. The discovery PK is inside DiscoveryDmsg.
type DmsgConfig struct {
	// Discovery is the HTTP URL of the dmsg-discovery. Empty for services that use none, such as
	// dmsg-discovery.
	Discovery string `json:"discovery,omitempty"`
	// DiscoveryDmsg is the same discovery as `dmsg://<PK>:<port>`, dialed before HTTP.
	DiscoveryDmsg string `json:"discovery_dmsg,omitempty"`
	// SessionsCount is the minimum number of server sessions. Zero means the runtime default.
	SessionsCount int `json:"sessions_count,omitempty"`
	// ServerType filters dmsg-servers by their declared type. Empty
	// matches all. Mirrors the existing --dmsg-server-type flag.
	ServerType string `json:"server_type,omitempty"`
	// Servers is the static server set preloaded at startup, so servers can rotate without a
	// rebuild.
	Servers []*disc.Entry `json:"servers,omitempty"`
}

// Merge overlays every field src sets onto d, the way each service lays
// its config file over its command-line flags.
func (d *DmsgConfig) Merge(src DmsgConfig) {
	if src.Discovery != "" {
		d.Discovery = src.Discovery
	}
	if src.DiscoveryDmsg != "" {
		d.DiscoveryDmsg = src.DiscoveryDmsg
	}
	if src.SessionsCount != 0 {
		d.SessionsCount = src.SessionsCount
	}
	if src.ServerType != "" {
		d.ServerType = src.ServerType
	}
	if len(src.Servers) > 0 {
		d.Servers = src.Servers
	}
}

// PKFromDmsgURL extracts the PK from `dmsg://<PK>:<port>[/path]`, or returns the zero PK if
// invalid.
func PKFromDmsgURL(s string) cipher.PubKey {
	if s == "" {
		return cipher.PubKey{}
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return cipher.PubKey{}
	}
	host := u.Hostname()
	if host == "" {
		host = strings.SplitN(u.Host, ":", 2)[0]
	}
	var pk cipher.PubKey
	if err := pk.Set(host); err != nil {
		return cipher.PubKey{}
	}
	return pk
}
