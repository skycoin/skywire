// Package spec pkg/dmsg/dmsgc/spec/spec.go c1-net-dmsg
//
// holds only the wire types of the dmsg config, so WASM builds can compile it. Operational
// methods belong in pkg/dmsg/dmsgc.
package spec

import (
	"net/url"
	"strings"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
)

// Deployment is one independent (dmsg-discovery, transit-servers) pair. The discovery PK is
// encoded in DiscoveryDmsg.
type Deployment struct {
	Discovery     string        `json:"discovery,omitempty"`
	DiscoveryDmsg string        `json:"discovery_dmsg,omitempty"`
	SessionsCount int           `json:"sessions_count,omitempty"`
	Servers       []*disc.Entry `json:"servers,omitempty"`
	// ServersOnly makes Servers the complete server list, at those addresses. Peers on other
	// servers are reached through these.
	ServersOnly          bool   `json:"servers_only,omitempty"`
	ConnectedServersType string `json:"servers_type,omitempty"`
	Protocol             string `json:"protocol,omitempty"`
	// Carriers is the preference order of "tcp", "quic", "ws", "wt". Empty means QUIC if
	// advertised, else TCP.
	Carriers   []string      `json:"carriers,omitempty"`
	LANServers []*disc.Entry `json:"lan_servers,omitempty"`
	// HypervisorDiscovery is a hypervisor's discovery proxy URL, tried before Discovery. See
	// LANDmsgServerInfo.DiscoveryURL.
	HypervisorDiscovery string `json:"hypervisor_discovery,omitempty"`
}

// DmsgConfig is the visor's dmsg config, written as one Deployment object or an array. The
// top-level fields mirror Deployments[0].
type DmsgConfig struct {
	// Deployments is the canonical list, populated by UnmarshalJSON.
	Deployments []Deployment `json:"-"`

	// Mirror of Deployments[0], read-only after UnmarshalJSON. Deployments is canonical.
	Discovery            string        `json:"-"`
	DiscoveryDmsg        string        `json:"-"`
	SessionsCount        int           `json:"-"`
	Servers              []*disc.Entry `json:"-"`
	ServersOnly          bool          `json:"-"`
	ConnectedServersType string        `json:"-"`
	Protocol             string        `json:"-"`
	Carriers             []string      `json:"-"`
	LANServers           []*disc.Entry `json:"-"`
	HypervisorDiscovery  string        `json:"-"`

	// DirectOnly uses only the static direct client, so the visor does not register, cannot
	// relay and earns no rewards. Experimental.
	DirectOnly bool `json:"direct_only,omitempty"`

	// Server, when set and Enabled, runs an in-process dmsg server under the visor's key and
	// client.
	Server *DmsgServerConfig `json:"server,omitempty"`

	// RelayMaxStreams caps streams relayed for peers. 0 means the default and negative refuses
	// to relay.
	RelayMaxStreams int `json:"relay_max_streams,omitempty"`

	// LocalRelay opens a local acceptor onto the visor's relay, so another process can use dmsg
	// without its own server sessions.
	LocalRelay *DmsgLocalRelayConfig `json:"local_relay,omitempty"`
}

// DmsgLocalRelayConfig configures the local relay, whose streams use the visor's relay
// slots. TCPAddress requires loopback and AllowedKeys.
type DmsgLocalRelayConfig struct {
	// Enabled gates the acceptor. nil means true, since the 0600 socket grants less than the
	// config file's secret key already does.
	Enabled *bool `json:"enabled,omitempty"`
	// Socket is the unix socket path, default "<local_path>/dmsg_relay.sock". "-" disables it.
	Socket string `json:"socket,omitempty"`
	// SocketMode is the octal mode string, default "0600". If widened to a group, set
	// AllowedKeys too.
	SocketMode string `json:"socket_mode,omitempty"`
	// TCPAddress is an optional loopback listen address ("127.0.0.1:7070").
	// Empty = none. Requires AllowedKeys; a non-loopback host is refused.
	TCPAddress string `json:"tcp_address,omitempty"`
	// AllowedKeys, when non-empty, admits ONLY these public keys. Empty
	// leaves the listener's own gate as the only one (see the type comment).
	AllowedKeys []cipher.PubKey `json:"allowed_keys,omitempty"`
}

// DmsgServerConfig configures the optional in-process dmsg server, which shares the visor's
// key and dmsg client. Off by default.
type DmsgServerConfig struct {
	// Enabled gates the in-process server. False (or a nil *DmsgServerConfig)
	// = the visor runs no server.
	Enabled bool `json:"enabled"`
	// LocalAddress is the TCP listen address. Empty shares the visor's transport port, or uses
	// ":8081" without a transport cmux.
	LocalAddress string `json:"local_address,omitempty"`
	// PublicAddress is advertised in the server's entry. Empty advertises none.
	PublicAddress string `json:"public_address,omitempty"`
	// ConfigPath runs the full dmsg-server from that config file, with its own key, inside the
	// visor. LocalAddress and PublicAddress are then ignored.
	ConfigPath string `json:"config_path,omitempty"`
	// WSTLSAddress (":443") makes the server terminate wss TLS with Let's Encrypt. Empty leaves
	// TLS to an external front. A failed bind is only logged.
	WSTLSAddress string `json:"ws_tls_address,omitempty"`
	// WSTLSCacheDir is the autocert cache, default "dmsg-autocert" beside the visor config.
	WSTLSCacheDir string `json:"ws_tls_cache_dir,omitempty"`
	// WSSDomainSuffix names this server's wss front, wss://<DNSLabel(pk)>.<suffix>/dmsg.
	// It wins over the deployment's suffix, as wss_domain_suffix does for a standalone server.
	WSSDomainSuffix string `json:"wss_domain_suffix,omitempty"`
}

// MarshalJSON and UnmarshalJSON are in spec_native.go (!js), as encoding/json needs runtime
// helpers TinyGo lacks.

// mirrorPrimary copies Deployments[0] into the legacy top-level fields.
func (c *DmsgConfig) mirrorPrimary() {
	if len(c.Deployments) == 0 {
		return
	}
	d := c.Deployments[0]
	c.Discovery = d.Discovery
	c.DiscoveryDmsg = d.DiscoveryDmsg
	c.SessionsCount = d.SessionsCount
	c.Servers = d.Servers
	c.ServersOnly = d.ServersOnly
	c.ConnectedServersType = d.ConnectedServersType
	c.Protocol = d.Protocol
	c.Carriers = d.Carriers
	c.LANServers = d.LANServers
	c.HypervisorDiscovery = d.HypervisorDiscovery
}

// toDeployment snapshots the legacy top-level fields into a Deployment.
func (c *DmsgConfig) toDeployment() Deployment {
	return Deployment{
		Discovery:            c.Discovery,
		DiscoveryDmsg:        c.DiscoveryDmsg,
		SessionsCount:        c.SessionsCount,
		Servers:              c.Servers,
		ServersOnly:          c.ServersOnly,
		ConnectedServersType: c.ConnectedServersType,
		Protocol:             c.Protocol,
		Carriers:             c.Carriers,
		LANServers:           c.LANServers,
		HypervisorDiscovery:  c.HypervisorDiscovery,
	}
}

// Primary returns the first deployment, built from the top-level fields if Deployments is
// empty. Non-nil for any non-empty config.
func (c *DmsgConfig) Primary() *Deployment {
	if len(c.Deployments) > 0 {
		return &c.Deployments[0]
	}
	d := c.toDeployment()
	return &d
}

// AllDeployments returns the deployments, built from the top-level fields if empty. Nil only
// for a zero config.
func (c *DmsgConfig) AllDeployments() []Deployment {
	if len(c.Deployments) > 0 {
		return c.Deployments
	}
	if c.Discovery == "" && c.DiscoveryDmsg == "" && len(c.Servers) == 0 && c.HypervisorDiscovery == "" {
		return nil
	}
	return []Deployment{c.toDeployment()}
}

// OnlySelfServer reports whether pk names every dmsg server this config lists,
// LAN servers included, and at least one is listed.
func (c *DmsgConfig) OnlySelfServer(pk cipher.PubKey) bool {
	self := false
	for _, d := range c.AllDeployments() {
		for _, list := range [][]*disc.Entry{d.Servers, d.LANServers} {
			for _, e := range list {
				if e == nil {
					continue
				}
				if e.Static != pk {
					return false
				}
				self = true
			}
		}
	}
	return self
}

// ResolvedServers returns the servers of all deployments, deduped by PK, for preloading
// direct.Client.
func (c *DmsgConfig) ResolvedServers() []*disc.Entry {
	seen := make(map[cipher.PubKey]struct{})
	var out []*disc.Entry
	add := func(e *disc.Entry) {
		if e == nil {
			return
		}
		if _, ok := seen[e.Static]; ok {
			return
		}
		seen[e.Static] = struct{}{}
		out = append(out, e)
	}
	for _, d := range c.AllDeployments() {
		for _, e := range d.Servers {
			add(e)
		}
	}
	return out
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
