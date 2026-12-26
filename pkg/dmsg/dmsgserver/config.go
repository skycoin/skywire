// Package dmsgserver pkg/dmsg/dmsgserver/config.go c1-net-dmsg
package dmsgserver

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/logging"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
)

const (
	defaultPublicAddress = "127.0.0.1:8081"
	defaultLocalAddress  = ":8081"
	defaultHTTPAddress   = ":8082"

	// DefaultConfigPath default path of config file
	DefaultConfigPath = "config.json"
)

var defaultDiscoveryURL = dmsg.DiscAddr()

// PeerConfig represents a peer dmsg server to connect to for server-to-server mesh.
type PeerConfig struct {
	PubKey  cipher.PubKey `json:"public_key"`
	Address string        `json:"address"`
}

// Deployment is a dmsg-discovery and transit servers pair to register with. The discovery PK
// comes from DiscoveryDmsg (`dmsg://<PK>:<port>`).
type Deployment struct {
	Discovery           string        `json:"discovery,omitempty"`
	DiscoveryDmsg       string        `json:"discovery_dmsg,omitempty"`
	SessionsCount       int           `json:"sessions_count,omitempty"`
	Servers             []*disc.Entry `json:"servers,omitempty"`
	AdvertisedAddress   string        `json:"advertised_address,omitempty"`
	AdvertisedAddressV6 string        `json:"advertised_address_v6,omitempty"`
}

// DmsgConfig is the per-server `dmsg` block. In JSON it is one Deployment object or an array,
// as in pkg/dmsg/dmsgc.DmsgConfig.
type DmsgConfig struct {
	Deployments []Deployment `json:"-"`
}

// UnmarshalJSON accepts either a single Deployment object or an array.
func (c *DmsgConfig) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	// config gen writes "dmsg": null; it means no deployments, not one empty one.
	if bytes.Equal(trimmed, []byte("null")) {
		c.Deployments = nil
		return nil
	}
	if len(trimmed) > 0 && trimmed[0] == '[' {
		return json.Unmarshal(data, &c.Deployments)
	}
	var single Deployment
	if err := json.Unmarshal(data, &single); err != nil {
		return err
	}
	c.Deployments = []Deployment{single}
	return nil
}

// MarshalJSON emits the single-object shape for a one-element list,
// otherwise the array shape.
func (c DmsgConfig) MarshalJSON() ([]byte, error) {
	if len(c.Deployments) == 1 {
		return json.Marshal(c.Deployments[0])
	}
	return json.Marshal(c.Deployments)
}

// Config is structure of config file
type Config struct {
	Path string `json:"-"`

	PubKey cipher.PubKey `json:"public_key"`
	SecKey cipher.SecKey `json:"secret_key"`

	// Dmsg holds one deployment or an array of them. When unset, NormalizedDeployments builds it
	// from the legacy fields.
	Dmsg DmsgConfig `json:"dmsg,omitempty"`

	// Discovery, DiscoveryDmsg and PublicAddress are legacy fields kept for existing configs. The
	// PK in DiscoveryDmsg upgrades registration from plain HTTP to dmsgfirst.
	Discovery     string `json:"discovery,omitempty"`
	DiscoveryDmsg string `json:"discovery_dmsg,omitempty"`
	PublicAddress string `json:"public_address,omitempty"`
	// PublicAddressV6 is the optional IPv6 advertised endpoint. It only affects discovery, not
	// the local listener.
	PublicAddressV6 string `json:"public_address_v6,omitempty"`
	// WSAddress is where to bind the plaintext WebSocket listener. Empty disables it. A front
	// proxy is expected to terminate TLS for wss://.
	WSAddress string `json:"ws_address,omitempty"`
	// PublicAddressWS is the advertised ws:// or wss:// URL, including /dmsg. It is required when
	// WSAddress is set.
	PublicAddressWS string `json:"public_address_ws,omitempty"`
	// WSSDomainSuffix makes the server advertise wss://<base32(PK)>.<suffix>/dmsg instead of
	// ws://IP. A front proxy such as Caddy must terminate TLS for it.
	WSSDomainSuffix string `json:"wss_domain_suffix,omitempty"`
	// WSTLSAddress (e.g. ":443") self-terminates wss:// with Let's Encrypt. It needs :443 and a
	// wss_domain_suffix, and is skipped if the bind fails. Empty disables it.
	WSTLSAddress string `json:"ws_tls_address,omitempty"`
	// WSTLSCacheDir caches autocert certificates against Let's Encrypt rate limits. It defaults
	// to "dmsg-autocert" next to the config file.
	WSTLSCacheDir string `json:"ws_tls_cache_dir,omitempty"`
	// WTAddress is the UDP host:port for the WebTransport listener. Empty disables it. It uses a
	// self-signed cert whose hash (CertHashWT) browsers pin.
	WTAddress string `json:"wt_address,omitempty"`
	// PublicAddressWT is the advertised https:// URL, including /dmsg, preferably a bare IP. It
	// is required when WTAddress is set.
	PublicAddressWT string `json:"public_address_wt,omitempty"`
	// DisableWT turns off the default WebTransport on the QUIC UDP socket, for servers whose UDP
	// endpoint cannot serve it, such as behind a proxy without HTTP/3.
	DisableWT        bool          `json:"disable_wt,omitempty"`
	LocalAddress     string        `json:"local_address"`
	HTTPAddress      string        `json:"health_endpoint_address"`
	LogLevel         string        `json:"log_level"`
	LogHookLevel     string        `json:"log_hook_level,omitempty"` // most verbose level kept for /debug/log, info when empty
	UpdateInterval   time.Duration `json:"update_interval"`
	MaxSessions      int           `json:"max_sessions"`
	Peers            []PeerConfig  `json:"peers,omitempty"`
	EnableRouteSetup bool          `json:"enable_route_setup,omitempty"`

	// Peer relaying is always on. AcceptedPeerPKs limits announcers (empty allows any), and
	// MaxPeerLinks and MaxRelayedStreams bound it (0 means default).
	AcceptedPeerPKs   []cipher.PubKey `json:"accepted_peer_pks,omitempty"`
	MaxPeerLinks      int             `json:"max_peer_links,omitempty"`
	MaxRelayedStreams int             `json:"max_relayed_streams,omitempty"`
	// RejectRelayedRequests refuses stream requests that visors forward for other keys, so the
	// server relays for peers only. They count against max_relayed_streams.
	RejectRelayedRequests bool `json:"reject_relayed_requests,omitempty"`
}

// GenerateDefaultConfig generate default config for dmsg-server
func GenerateDefaultConfig(c *Config) {
	pk, sk := cipher.GenerateKeyPair()

	c.Path = DefaultConfigPath
	c.PubKey = pk
	c.SecKey = sk
	c.DiscoveryDmsg = defaultDiscoveryURL
	c.PublicAddress = defaultPublicAddress
	c.LocalAddress = defaultLocalAddress
	c.HTTPAddress = defaultHTTPAddress
	c.LogLevel = "info"
	c.MaxSessions = dmsg.DefaultMaxSessions
}

// NormalizedDeployments returns a fresh slice from Dmsg.Deployments or the legacy fields, or
// nil. PublicAddress is the default AdvertisedAddress.
func (c *Config) NormalizedDeployments() []Deployment {
	var src []Deployment
	switch {
	case len(c.Dmsg.Deployments) > 0:
		src = c.Dmsg.Deployments
	case c.Discovery != "" || c.DiscoveryDmsg != "":
		src = []Deployment{{Discovery: c.Discovery, DiscoveryDmsg: c.DiscoveryDmsg}}
		// Older config gen wrote the dmsg:// discovery URL into discovery.
		if src[0].DiscoveryDmsg == "" && strings.HasPrefix(src[0].Discovery, "dmsg://") {
			src[0].DiscoveryDmsg, src[0].Discovery = src[0].Discovery, ""
		}
	default:
		// With no explicit block, use the embedded deployment config, so no `config gen` is needed.
		src = []Deployment{{
			Discovery:     deployment.Prod.DmsgDiscovery,
			DiscoveryDmsg: deployment.Prod.DmsgDiscoveryDmsg,
			Servers:       deployment.Prod.ToDiscEntries(),
		}}
	}
	out := make([]Deployment, len(src))
	for i, d := range src {
		// With no servers listed, borrow the embedded set of the deployment whose discovery PK
		// matches. An unknown discovery stays empty.
		if len(d.Servers) == 0 {
			d.Servers = deployment.EmbeddedServersForDiscoveryDmsg(d.DiscoveryDmsg)
		}
		if d.AdvertisedAddress == "" {
			d.AdvertisedAddress = c.PublicAddress
		}
		// A per-deployment v6 address wins over PublicAddressV6. If both are empty it stays v4 only.
		if d.AdvertisedAddressV6 == "" {
			d.AdvertisedAddressV6 = c.PublicAddressV6
		}
		out[i] = d
	}
	return out
}

// PKFromDmsgURL returns the PK from `dmsg://<PK>:<port>[/path]`, or the zero PK if the URL is
// empty or malformed.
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

// Flush trying to save config file
func (c Config) Flush(log *logging.Logger) (err error) {
	defer func() {
		if err != nil {
			log.WithError(err).Error("Failed to flush config to file.")
		}
	}()

	raw, err := json.MarshalIndent(c, "", "\t")
	if err != nil {
		return err
	}

	return os.WriteFile(c.Path, raw, 0600)
}
