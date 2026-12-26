// Package visorconfig pkg/visor/visorconfig/hypervisorconfig.go c3-vis-core
// CookieConfig.SameSite is in hypervisorconfig_native.go (!js), so this file compiles for
// js/wasm without net/http.
package visorconfig

import (
	"encoding/hex"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skyenv"
)

const (
	httpAddr         = skyenv.DefaultHypervisorHTTPAddr
	cookieExpiration = 12 * time.Hour
	hashKeyLen       = 64
	blockKeyLen      = 32
)

// HTTPAddr returns the httpAddr
func HTTPAddr() string {
	return httpAddr
}

// Key allows a byte slice to be marshaled or unmarshaled from a hex string.
type Key []byte

// String implements fmt.Stringer
func (hk Key) String() string {
	return hex.EncodeToString(hk)
}

// MarshalText implements encoding.TextMarshaler
func (hk Key) MarshalText() ([]byte, error) {
	return []byte(hk.String()), nil
}

// UnmarshalText implements encoding.TextUnmarshaler
func (hk *Key) UnmarshalText(text []byte) error {
	*hk = make([]byte, hex.DecodedLen(len(text)))
	_, err := hex.Decode(*hk, text)

	return err
}

// HypervisorConfig configures the hypervisor.
type HypervisorConfig struct {
	Enable bool `json:"enable"` // Whether the hypervisor is enabled (starts DMSG RPC + tracking + web UI on visor startup).
	// DmsgIngest, read by mobile builds only, opts in to the remote-visor dmsg RPC listener
	// (Fleet toggle). Off by default. Desktop always starts it.
	DmsgIngest bool `json:"dmsg_ingest,omitempty"`
	// UIDisable stops only the web UI server, keeping the DMSG-RPC listener and visor tracking.
	// Toggle with `hv ui enable/disable`.
	UIDisable bool `json:"ui_disable,omitempty"`
	// DeskAddr serves the desk, the same handler as HTTPAddr with a different root. Empty is the
	// platform default (:8010 native, none in a browser).
	DeskAddr   string        `json:"desk_addr"`
	PK         cipher.PubKey `json:"-"`
	SK         cipher.SecKey `json:"-"`
	DBPath     string        `json:"db_path"`     // Path to store database file.
	EnableAuth bool          `json:"enable_auth"` // Whether to enable user management.
	// EnablePKEndpoint serves an unauthenticated GET /api/pk (needs an SW-Public header), for
	// first-boot images. No omitempty, so operators see it.
	EnablePKEndpoint bool         `json:"enable_pk_endpoint"`
	Cookies          CookieConfig `json:"cookies"`             // Configures cookies (for session management).
	DmsgDiscovery    string       `json:"-"`                   // Dmsg discovery address.
	DmsgPort         uint16       `json:"dmsg_port,omitempty"` // Dmsg port to serve the (gob) management RPC on.
	HTTPAddr         string       `json:"http_addr"`           // HTTP address to serve API/web UI on.
	// AllowedHosts are domain names the UI answers to while it has no login.
	AllowedHosts []string `json:"allowed_hosts,omitempty"`
	// DmsgUIPort, when non-zero, serves the API and UI over dmsg so a browser can reach the
	// fleet by PK. Opt-in, and login/CSRF auth still applies.
	DmsgUIPort    uint16             `json:"dmsg_ui_port,omitempty"`
	EnableTLS     bool               `json:"enable_tls"`                // Whether to enable TLS.
	TLSCertFile   string             `json:"tls_cert_file"`             // TLS cert file location.
	TLSKeyFile    string             `json:"tls_key_file"`              // TLS key file location.
	TPViz         TPVizConfig        `json:"tp_viz"`                    // Transport visualizer config.
	LANDmsgServer *LANDmsgServerConf `json:"lan_dmsg_server,omitempty"` // LAN DMSG server config.
	// CXOSubscribeInterval is the minimum time a CXO feed stays up after its last UI release
	// (0 = 5m).
	CXOSubscribeInterval Duration `json:"cxo_subscribe_interval,omitempty"`
	// WasmServe, with a non-empty Addr, also serves the standalone wasm-visor PWA from this
	// process. Off by default. See pkg/visor.ServeWasm.
	WasmServe *WasmServeConf `json:"wasm_serve,omitempty"`
	// WasmModuleSource is the visor the desk's js/wasm module is refreshed from, empty meaning
	// the deployment's wasm_module_source.
	WasmModuleSource string `json:"wasm_module_source,omitempty"`
}

// WasmServeConf configures the in-process standalone wasm-visor server, as
// `skywire cli hv serve`.
type WasmServeConf struct {
	Addr     string `json:"addr"`               // e.g. ":8443"; empty = disabled
	TLS      bool   `json:"tls,omitempty"`      // HTTPS with a self-signed localhost cert (or TLSCert/TLSKey if set)
	TLSCert  string `json:"tls_cert,omitempty"` // optional PEM cert — a locally-trusted *.mesh.localhost cert (mkcert) so real-origin browse iframes load without a per-host accept
	TLSKey   string `json:"tls_key,omitempty"`  // optional PEM key, paired with TLSCert
	Harness  bool   `json:"harness,omitempty"`  // mount the /ctl/* operator control bridge (DEV ONLY — never expose publicly)
	Password string `json:"password,omitempty"` // optional access-password gate (use with TLS)
	// ExecWasm is the js build of the CLI served at /skywire.wasm. Empty means the module beside
	// the binary, fetched and refreshed. A given path is served as is.
	ExecWasm string `json:"exec_wasm,omitempty"`
	// DeskHelpTerminal opens a second desk terminal running `skywire --help`. Off by default, as
	// it costs a whole extra wasm runtime.
	DeskHelpTerminal bool `json:"desk_help_terminal,omitempty"`
	// DeskDocsPort runs `skywire doc serve` on this virtual-loopback port of the
	// desk. 0 (the default) = off, for the same reason.
	DeskDocsPort int `json:"desk_docs_port,omitempty"`
	// BrowseSuffix is the real-origin browser's browse-origin domain suffix
	// (leading dot); empty = ".mesh.localhost".
	BrowseSuffix string `json:"browse_suffix,omitempty"`
	// BrowseOriginAddr, when set, ALSO serves the browse-origin SW bootstrap on
	// this second address (Caddy fronts it on *.<browse_suffix>). Empty = off.
	BrowseOriginAddr string `json:"browse_origin_addr,omitempty"`
	// VOrigin is who may feed content to a browse origin (with BrowseOriginAddr), empty from
	// Addr, comma-separated, or "*" which lets any page use your subdomain.
	VOrigin string `json:"browse_v_origin,omitempty"`
}

// DefaultHypervisorConfig returns defaults for enabling the hypervisor at runtime.
func DefaultHypervisorConfig() HypervisorConfig {
	c := HypervisorConfig{}
	c.FillDefaults()
	c.DBPath = filepath.Join(skyenv.SkywirePath, "local", "hypervisor", "users.db")
	return c
}

// LANDmsgServerConf configures an embedded DMSG server for LAN visors. Remote ones need
// Port, PublicAddress and router port forwarding. The keypair persists in config.
type LANDmsgServerConf struct {
	Enable             bool          `json:"enable"`                         // Enable the LAN/WAN DMSG server.
	Port               int           `json:"port,omitempty"`                 // TCP port (0 = auto-select; auto-selected port changes on every restart, so set explicitly for stable address).
	PublicAddress      string        `json:"public_address,omitempty"`       // Operator-set "host:port" advertised to remote visors (e.g. "203.0.113.5:8082"). Empty = LAN-only.
	MaxSessions        int           `json:"max_sessions,omitempty"`         // Max concurrent sessions (default 100).
	PK                 cipher.PubKey `json:"pk,omitempty"`                   // Server public key (auto-generated if empty).
	SK                 cipher.SecKey `json:"sk,omitempty"`                   // Server secret key (auto-generated if empty).
	PublicDiscoveryURL string        `json:"public_discovery_url,omitempty"` // Override for the dmsg-discovery URL advertised to managed visors (e.g. "http://hypervisor.example.com:8000"). Empty = auto-derived from HTTPAddr when remotely reachable.
}

// TPVizConfig configures the embedded transport visualizer.
type TPVizConfig struct {
	Enable      bool   `json:"enable"`                  // Whether to enable tp viz UI at /tp-viz/.
	SurveyDir   string `json:"survey_dir,omitempty"`    // Directory containing visor surveys.
	CacheMaxAge int    `json:"cache_max_age,omitempty"` // Cache max age in minutes (default: 5).
}

// MakeConfig returns hypervisor config.
func MakeConfig() HypervisorConfig {
	var c HypervisorConfig
	c.FillDefaults()
	return c
}

// GenerateWorkDirConfig generates a config with default values and uses db from current working directory.
func GenerateWorkDirConfig() HypervisorConfig {
	dir, err := os.Getwd()
	if err != nil {
		log.Fatalf("failed to generate WD config: %s", dir)
	}
	c := MakeConfig()
	c.DBPath = filepath.Join(dir, "users.db")
	return c
}

// FillDefaults fills the config with default values.
func (c *HypervisorConfig) FillDefaults() {
	if c.PK.Null() || c.SK.Null() {
		c.PK, c.SK = cipher.GenerateKeyPair()
	}

	if len(c.Cookies.HashKey) != hashKeyLen {
		c.Cookies.HashKey = cipher.RandByte(hashKeyLen)
	}

	if len(c.Cookies.BlockKey) != blockKeyLen {
		c.Cookies.BlockKey = cipher.RandByte(blockKeyLen)
	}

	if c.DmsgDiscovery == "" {
		c.DmsgDiscovery = deployment.Prod.DmsgDiscovery
		if c.DmsgPort == 0 {
			c.DmsgPort = skyenv.DmsgHypervisorPort
		}
		if c.HTTPAddr == "" {
			c.HTTPAddr = httpAddr
		}
		c.DeskAddr = c.EffectiveDeskAddr()
		c.Cookies.FillDefaults()
		c.TPViz.Enable = true
		c.EnableAuth = skyenv.EnableAuth
		c.EnableTLS = skyenv.EnableTLS
		c.TLSCertFile = skyenv.TLSCert
		c.TLSKeyFile = skyenv.TLSKey

	}
}

// EffectiveDeskAddr is DeskAddr or the platform default. In a browser the default is empty,
// meaning no desk listener.
func (c *HypervisorConfig) EffectiveDeskAddr() string {
	if c.DeskAddr != "" {
		return c.DeskAddr
	}
	return skyenv.DefaultHypervisorDeskAddr
}

// Parse reads the file into c, in hypervisorconfig_native.go (!js). Under js/wasm build
// HypervisorConfig in memory.

// CookieConfig configures cookies used for hypervisor.
type CookieConfig struct {
	HashKey  Key `json:"hash_key"`  // Signs the cookie: 32 or 64 bytes.
	BlockKey Key `json:"block_key"` // Encrypts the cookie: 16 (AES-128), 24 (AES-192), 32 (AES-256) bytes. (optional)

	ExpiresDuration time.Duration `json:"expires_duration"` // Used for determining the 'expires' value for cookies.

	Path   string `json:"path"`   // optional
	Domain string `json:"domain"` // optional

	TLS bool `json:"-"`
}

// FillDefaults fills config with default values.
func (c *CookieConfig) FillDefaults() {
	c.ExpiresDuration = cookieExpiration
	c.Path = "/"

	c.TLS = false
}

// Secure gets cookie's `Secure` value.
func (c *CookieConfig) Secure() bool {
	return c.TLS
}

// HTTPOnly is always true, even without TLS, because the session cookie is never read from
// JavaScript and this blocks XSS theft.
func (c *CookieConfig) HTTPOnly() bool {
	return true
}

// SameSite is implemented in hypervisorconfig_native.go (!js), keeping net/http out of wasm.
