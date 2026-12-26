// Package visorconfig pkg/visor/visorconfig/v1.go c3-vis-core
package visorconfig

import (
	"slices"
	"sync"

	"github.com/skycoin/skywire/pkg/alerts"
	"github.com/skycoin/skywire/pkg/cipher"
	dmsgspec "github.com/skycoin/skywire/pkg/dmsg/dmsgc/spec"
	"github.com/skycoin/skywire/pkg/proxyroute"
	"github.com/skycoin/skywire/pkg/services"
	tnspec "github.com/skycoin/skywire/pkg/transport/network/spec"
	tspec "github.com/skycoin/skywire/pkg/transport/spec"
)

// V1 is visor config
type V1 struct {
	*Common
	mu sync.RWMutex

	Dmsg      *dmsgspec.DmsgConfig `json:"dmsg"`
	Pty       *Pty                 `json:"pty,omitempty"`
	Dmsgscp   *Dmsgscp             `json:"dmsgscp,omitempty"`
	LogServer *LogServer           `json:"log_server,omitempty"`
	DmsgWeb   *DmsgWebConfig       `json:"dmsg_web,omitempty"`
	SkynetWeb *SkynetWebConfig     `json:"skynet_web,omitempty"`
	Wisp      *WispConfig          `json:"wisp,omitempty"`
	// HostBridge is the host bridge the visor uses for host sockets.
	HostBridge *HostBridgeConfig `json:"host_bridge,omitempty"`
	// Resolvers are extra resolving proxies beyond dmsg_web and skynet_web. Absent means only
	// the two primaries. See resolvers.go.
	Resolvers     []ResolverConfig     `json:"resolvers,omitempty"`
	BrowseOrigin  *BrowseOriginConfig  `json:"browse_origin,omitempty"`
	SkymailBridge *SkymailBridgeConfig `json:"skymail_bridge,omitempty"`
	Skymail       *SkymailConfig       `json:"skymail,omitempty"`
	// Alerts mails or posts a webhook when a watched visor goes offline and
	// when it is back (pkg/alerts). Settings saved at runtime override it.
	Alerts    *alerts.Settings   `json:"alerts,omitempty"`
	DmsgAsync *DmsgAsyncConfig   `json:"dmsg_async,omitempty"`
	Rewards   *RewardsConfig     `json:"rewards,omitempty"`
	STCP      *tnspec.STCPConfig `json:"skywire-tcp,omitempty"`
	Transport *Transport         `json:"transport"`
	Routing   *Routing           `json:"routing"`
	Launcher  *Launcher          `json:"launcher"`
	// EmbeddedServices are deployment services run in-process under path prefixes at
	// dmsg://<pk>:80/<prefix>/, shaped like services.json entries.
	EmbeddedServices []services.Block `json:"embedded_services,omitempty"`
	// DeploymentStatusAddr serves the embedded services' status page over plain HTTP. It is also
	// at /status on dmsg HTTP, and empty serves it only there.
	DeploymentStatusAddr string `json:"deployment_status_addr,omitempty"`

	// Stats configures the visor-local telemetry store. Nil/zero
	// values use defaults; Disabled=true skips the store entirely.
	Stats *Stats `json:"stats,omitempty"`

	// Skychat holds chat settings of the visor, such as opt-in group-message persistence.
	Skychat *Skychat `json:"skychat,omitempty"`

	// Wallet sets whether to serve skycoin-web and where keys live (browser, disk, remote).
	// Nil means browser custody. See skycoin-web-wallet-architecture.md.
	Wallet *WalletConfig `json:"wallet,omitempty"`

	// CoinNodes are fibercoin nodes forwarded over dmsg and advertised in SD, only while their
	// /health answers. See init_coinnode.go.
	CoinNodes []CoinNodeConfig `json:"coin_nodes,omitempty"`

	SurveyWhitelist     []cipher.PubKey `json:"survey_whitelist"`
	UserSurveyWhitelist []cipher.PubKey `json:"user_survey_whitelist,omitempty"` // user-added keys, preserved across config refresh
	Hypervisors         []cipher.PubKey `json:"hypervisors"`
	CLIAddr             string          `json:"cli_addr"`

	// HypervisorRPCRestricted gives network RPC peers a reduced method set and keeps pty to
	// pty.whitelist. The phone profile pins it on.
	HypervisorRPCRestricted bool `json:"hypervisor_rpc_restricted,omitempty"`

	// KeyRing is keys derived from the visor secret key, for standalone-hypervisor identities.
	// Optional.
	KeyRing *KeyRing `json:"keyring,omitempty"`

	LogLevel             string                       `json:"log_level"`
	LogHookLevel         string                       `json:"log_hook_level,omitempty"`   // most verbose level kept for /debug/log, info when empty
	GCTraceSamples       int                          `json:"gc_trace_samples,omitempty"` // samples kept for /debug/gctrace at 5 s each, 360 when zero
	LocalPath            string                       `json:"local_path"`
	Skyenv               string                       `json:"skyenv,omitempty"` // the skywire.conf config gen read; live changes are written back there
	StunServers          []string                     `json:"stun_servers"`
	ShutdownTimeout      Duration                     `json:"shutdown_timeout,omitempty"` // time value, examples: 10s, 1m, etc
	Public               bool                         `json:"is_public"`
	PublicVisorConfig    *PublicVisorConfig           `json:"public_visor,omitempty"`
	GeoIP                string                       `json:"geoip"`
	PersistentTransports []tspec.PersistentTransports `json:"persistent_transports"`
	PtyFsMounts          []PtyFsMount                 `json:"pty_fs_mounts,omitempty"`     // peer filesystems kept mounted, see `cli pty fs mounts`
	ConfService          string                       `json:"conf_service,omitempty"`      // HTTP URL for config bootstrap service
	ConfServiceDmsg      string                       `json:"conf_service_dmsg,omitempty"` // DMSG URL for config bootstrap service
	// SurveyClientSK is the `cli log` identity for remote survey_whitelist gates, else --sk,
	// DMSGCURL_SK or a random pair. The visor ignores it.
	SurveyClientSK string `json:"survey_client_sk,omitempty"`

	RewardAddress    string `json:"reward_address,omitempty"`
	RewardSystem     string `json:"reward_system,omitempty"`
	RewardSystemDmsg string `json:"reward_system_dmsg,omitempty"`
	MemoryLimit      string `json:"memory_limit,omitempty"` // Go memory limit: "none" (the default), a size like "256MiB", or "auto" for 90% of total RAM
	// FlightRecorder keeps the last seconds of execution trace in memory for
	// stall diagnosis. Off by default because it allocates heavily.
	FlightRecorder bool `json:"flight_recorder,omitempty"`

	// AppSettings holds per-app live tuning knobs (`cli proxy settings`), restored at boot so
	// they survive restarts.
	AppSettings map[string]AppSettingsEntry `json:"app_settings,omitempty"`

	Hypervisor *HypervisorConfig `json:"hypervisor,omitempty"`
}

// GroupHistoryOff as Skychat.GroupHistoryDB turns group history off.
const GroupHistoryOff = "off"

// Skychat carries chat-app-related visor-side configuration. Optional —
// nil leaves every knob at its default.
type Skychat struct {
	// GroupHistoryDB is the bolt store of all group messages, relative paths under
	// <LocalPath>/skychat/. Empty is group-history.db, "off" memory only.
	GroupHistoryDB string `json:"group_history_db,omitempty"`

	// GroupMemoryMessages is messages per group kept in memory. Zero is 1000, negative keeps
	// all. Browser visors keep everything.
	GroupMemoryMessages int `json:"group_memory_messages,omitempty"`

	// GroupHistoryMessages is messages per group the history store keeps. Zero is 5000,
	// negative keeps every message.
	GroupHistoryMessages int `json:"group_history_messages,omitempty"`
}

// CoinNodeConfig is a fibercoin node proxied over dmsg and advertised in SD. It runs
// separately, and CoinInfo comes from its /api/v1/health, not operator claims.
type CoinNodeConfig struct {
	// LocalAddr is the node's HTTP API on this host, such as 127.0.0.1:6420.
	LocalAddr string `json:"local_addr"`
	// DmsgPort is the dmsg port the node is exposed on, advertised as <visor-PK>:<DmsgPort>.
	DmsgPort uint16 `json:"dmsg_port"`
	// Whitelist restricts which PKs may reach the node, empty allowing any authenticated peer.
	Whitelist []cipher.PubKey `json:"whitelist,omitempty"`
}

// Pty configures the pseudoterminal subsystem. Its JSON key is "pty", with legacy
// "dmsgpty" accepted by V1.UnmarshalJSON.
type Pty struct {
	DmsgPort  uint16          `json:"dmsg_port"`
	CLINet    string          `json:"cli_network"`
	CLIAddr   string          `json:"cli_address"`
	Whitelist []cipher.PubKey `json:"whitelist"`

	// KeyAccess limits whitelisted keys. A key with a root may use files only there, one with a
	// user runs as that account (`cli config set pty.key_access`).
	KeyAccess []PtyKeyAccess `json:"key_access,omitempty"`

	// SshListen adds a direct TCP entry for pty, scp and cat, using Noise XK and the same
	// whitelist as dmsg. Empty disables it.
	SshListen string `json:"ssh_listen,omitempty"`

	// PersistentSessions keeps an interactive shell running across a dropped stream for
	// reattach, with an idle-TTL GC. Off by default.
	PersistentSessions bool `json:"persistent_sessions,omitempty"`

	// AllowRPCExec allows outbound RPC-initiated pty exec. Off by default, or any local process
	// reaching the RPC could use the visor identity on peers that trust it.
	AllowRPCExec bool `json:"allow_rpc_exec,omitempty"`
}

// Dmsgscp configures the scp host on dmsg and skynet at one port, on by default. An empty
// Whitelist reuses Pty.Whitelist.
type Dmsgscp struct {
	// Disabled suppresses both the dmsg and skynet listeners.
	Disabled bool `json:"disabled,omitempty"`
	// DmsgPort is the listen port, 0 for dmsgscp.DefaultPort (23), also used on skynet.
	DmsgPort uint16 `json:"dmsg_port,omitempty"`
	// RootDir is the directory served, the host's effective chroot. Empty means
	// <local_path>/scp-root.
	RootDir string `json:"root_dir,omitempty"`
	// Whitelist optionally overrides the dmsgpty whitelist. When
	// nil or empty, init reuses Pty.Whitelist.
	Whitelist []cipher.PubKey `json:"whitelist,omitempty"`
}

// Stats configures the local telemetry store. Nil or zero fields get defaults, so the block
// can be dropped.
type Stats struct {
	// Path is the absolute path to the bbolt file. Empty = "<local_path>/stats.db".
	Path string `json:"path,omitempty"`
	// SampleInterval is the sampler tick (e.g. "1m"). Empty = 1m.
	SampleInterval Duration `json:"sample_interval,omitempty"`
	// RetentionDays caps bbolt history. 0 = 30 days.
	RetentionDays int `json:"retention_days,omitempty"`
	// CXOPublishWindow caps the rolling window the CXO publisher
	// exposes (in days). 0 = 7. Must be ≤ RetentionDays.
	CXOPublishWindow int `json:"cxo_publish_window,omitempty"`
	// Disabled, when true, skips the entire telemetry store and
	// associated /stats/* endpoints + CXO publisher.
	Disabled bool `json:"disabled,omitempty"`
	// DedicatedTPListFeed publishes the tp-list on its own CXO port. Default false uses one feed,
	// halving TPD connections. Set true only if a hub's tp-list under-fills.
	DedicatedTPListFeed bool `json:"dedicated_tplist_feed,omitempty"`
}

// LogServer configures the dmsghttp log server's optional localhost endpoint.
// When LocalAddr is set (non-empty), the log server also serves on localhost without authentication.
type LogServer struct {
	// LocalAddr enables serving on localhost (e.g., "localhost:8002" or "127.0.0.1:8002").
	// If empty, the listener auto-assigns a port.
	LocalAddr string `json:"local_addr"`
	// LocalDisabled turns off the localhost listener, which answers without a password. The
	// phone profile pins it on.
	LocalDisabled bool `json:"local_disabled,omitempty"`
}

// RewardsConfig configures the reward system UI when hosted by the visor.
type RewardsConfig struct {
	Enable          bool            `json:"enable"`
	WorkDir         string          `json:"work_dir"`
	Whitelist       []cipher.PubKey `json:"whitelist,omitempty"`
	CanonicalDomain string          `json:"canonical_domain,omitempty"`
	SkycoinNode     string          `json:"skycoin_node,omitempty"`
	LoginNode       string          `json:"login_node,omitempty"`
}

// DmsgWebConfig enables the embedded `.dmsg` proxy (SOCKS5 on ProxyPort, HTTP bridge on
// WebPort) using the visor's dmsg client, like `skywire dmsg web`.
type DmsgWebConfig struct {
	// Enable must be true for the resolver to start.
	Enable bool `json:"enable"`
	// SecretKey runs the resolver under its own identity, attached in-process to the visor's
	// relay. Outbound use only, since nothing dials it except through the visor.
	SecretKey *cipher.SecKey `json:"secret_key,omitempty"`
	// ProxyPort is the local SOCKS5 listener. Default 4445.
	ProxyPort uint `json:"proxy_port,omitempty"`
	// ProxyAddr is the SOCKS5 bind host, empty meaning loopback. Use a non-loopback address
	// only on a trusted network.
	ProxyAddr string `json:"proxy_addr,omitempty"`
	// WebPort is the local HTTP bridge the SOCKS5 proxy rewrites
	// matched hosts to. Default 8080.
	WebPort uint `json:"web_port,omitempty"`
	// DomainSuffix is the TLD treated as DMSG addresses. Default ".dmsg".
	DomainSuffix string `json:"domain_suffix,omitempty"`
	// UpstreamSOCKS takes non-matching CONNECTs, such as to a chained skysocks-client. Empty
	// connects directly.
	UpstreamSOCKS string `json:"upstream_socks,omitempty"`
	// UpstreamRules send chosen domains to another upstream or "direct", ahead of
	// UpstreamSOCKS. The longest suffix wins.
	UpstreamRules []proxyroute.Rule `json:"upstream_rules,omitempty"`
	// TLSMITM terminates TLS for <pk>.dmsg on TLSPort with a cert from the local CA. Off by
	// default. See docs/skynet-tls.md.
	TLSMITM bool `json:"tls_mitm,omitempty"`
	// TLSPort is the destination port treated as TLS. Default 443.
	TLSPort uint16 `json:"tls_port,omitempty"`
	// TLSUpstreamPort is the destination port a MITM'd connection is sent
	// to once decrypted. Default 80, where visors serve HTTP.
	TLSUpstreamPort uint16 `json:"tls_upstream_port,omitempty"`
	// TLSCAPath and TLSCAKeyPath point to a CA from `resolver ca gen`, required with TLSMITM.
	// If unreadable the visor falls back to non-MITM.
	TLSCAPath    string `json:"tls_ca_path,omitempty"`
	TLSCAKeyPath string `json:"tls_ca_key_path,omitempty"`
	// SelfLoopback (default true) serves requests for our own PK in-process, since dmsg does
	// not loop back. False tests the full self-dial path.
	SelfLoopback *bool `json:"self_loopback,omitempty"`
	// Alias is a hostname for this visor's own PK, so "<alias>.dmsg" resolves locally. Default
	// "skywire".
	Alias string `json:"alias,omitempty"`
	// SelfLoopbackAuthenticated (default true) presents our own PK on self-loopback, so the
	// local view shows authenticated endpoints. False renders it anonymously.
	SelfLoopbackAuthenticated *bool `json:"self_loopback_authenticated,omitempty"`
	// ForwardProxy serves a clearnet HTTP proxy over dmsg to whitelisted peers, via
	// UpstreamSOCKS if set, else from our IP. See dmsg-forward-proxy.md.
	ForwardProxy bool `json:"forward_proxy,omitempty"`
	// ForwardPort is the dmsg port the forward-proxy listens on. Default 84.
	ForwardPort uint16 `json:"forward_port,omitempty"`
}

// BrowseOriginConfig is a local reverse proxy that serves dmsg sites as real browser
// origins over this visor's own transports. See meshproxy.go.
type BrowseOriginConfig struct {
	// Enable must be true for the reverse-proxy origin to start.
	Enable bool `json:"enable"`
	// Mode is "subdomain" (default, needs wildcard resolution) or "port" (one port per site, no
	// DNS but weaker, as cookies are not port-scoped).
	Mode string `json:"mode,omitempty"`
	// Addr is the listen address (default 127.0.0.1:8461), the portal in port mode. Keep it
	// loopback unless fronted by real TLS.
	Addr string `json:"addr,omitempty"`
	// Suffix is the subdomain-mode domain, starting with ".", default ".mesh.localhost". A
	// domain you control hosts it behind real TLS.
	Suffix string `json:"suffix,omitempty"`
	// TLSCert and TLSKey, both set, serve the origin over HTTPS. Empty is plain HTTP, fine for
	// *.mesh.localhost.
	TLSCert string `json:"tls_cert,omitempty"`
	TLSKey  string `json:"tls_key,omitempty"`
	// PortBase / PortSpan bound the per-site loopback port pool used in "port"
	// mode (least-recently-used eviction when full). Defaults 8470 / 64.
	PortBase int `json:"port_base,omitempty"`
	PortSpan int `json:"port_span,omitempty"`
}

// DefaultWispPort is the virtual-loopback port of the embedded Wisp server, matching the
// default of `skywire cli wisp serve`.
const DefaultWispPort = 6001

// WispConfig tunes the Wisp server of browser-tab visors, dialed on the vnet port since
// tabs cannot upgrade WebSockets. Streams exit through UpstreamSOCKS.
type WispConfig struct {
	// UpstreamSOCKS is the SOCKS5 proxy that carries the streams. Empty
	// means the local skysocks-client.
	UpstreamSOCKS string `json:"upstream_socks,omitempty"`
	// Buffer is the per-stream client -> server credit, in packets. Zero
	// means the package default.
	Buffer uint32 `json:"buffer,omitempty"`
}

// SkynetWebConfig enables the embedded `.skynet` resolving proxy over the visor's router.
// Its default ports do not clash with DmsgWebConfig.
type SkynetWebConfig struct {
	// Enable must be true for the resolver to start.
	Enable bool `json:"enable"`
	// ProxyPort is the local SOCKS5 listener. Default 4446.
	ProxyPort uint `json:"proxy_port,omitempty"`
	// ProxyAddr is the SOCKS5 bind host, empty meaning loopback. Use a non-loopback address
	// only on a trusted network.
	ProxyAddr string `json:"proxy_addr,omitempty"`
	// WebPort is the local HTTP bridge port. Default 8081.
	WebPort uint `json:"web_port,omitempty"`
	// DomainSuffix is the TLD treated as skynet addresses. Default ".skynet".
	DomainSuffix string `json:"domain_suffix,omitempty"`
	// UpstreamSOCKS forwards non-matching CONNECTs to this upstream.
	UpstreamSOCKS string `json:"upstream_socks,omitempty"`
	// UpstreamRules send chosen domains to another upstream or "direct", ahead of
	// UpstreamSOCKS. The longest suffix wins.
	UpstreamRules []proxyroute.Rule `json:"upstream_rules,omitempty"`
	// RouteTimeout is the keepalive of the resolver's routes, after which idle ones are
	// expired. Zero means DefaultRouteKeepAlive (10 min).
	RouteTimeout Duration `json:"route_timeout,omitempty"`
	// TLSMITM terminates TLS for <pk>.skynet on TLSPort with a cert from the local CA. Off by
	// default. See docs/skynet-tls.md.
	TLSMITM bool `json:"tls_mitm,omitempty"`
	// TLSPort is the destination port treated as TLS. Default 443.
	TLSPort uint16 `json:"tls_port,omitempty"`
	// TLSUpstreamPort is the destination port a MITM'd connection is sent
	// to once decrypted. Default 80, where visors serve HTTP.
	TLSUpstreamPort uint16 `json:"tls_upstream_port,omitempty"`
	// TLSCAPath and TLSCAKeyPath point to a CA from `resolver ca gen`, required with TLSMITM.
	// If unreadable the visor falls back to non-MITM.
	TLSCAPath    string `json:"tls_ca_path,omitempty"`
	TLSCAKeyPath string `json:"tls_ca_key_path,omitempty"`
	// SelfLoopback (default true) serves requests for our own PK in-process instead of routing
	// back to self. False tests the full self-route path.
	SelfLoopback *bool `json:"self_loopback,omitempty"`
	// Alias is a hostname for this visor's own PK, so "<alias>.skynet" resolves locally.
	// Default "skywire".
	Alias string `json:"alias,omitempty"`
	// SelfLoopbackAuthenticated (default true) presents our own PK on self-loopback, so the
	// local view shows authenticated pages. False renders it anonymously.
	SelfLoopbackAuthenticated *bool `json:"self_loopback_authenticated,omitempty"`
}

// SkymailBridgeConfig is the embedded SMTP bridge relaying mail for <base32-pk>.skynet to a
// peer's SMTP over dmsg. Standalone hosts use cmd/smb.
type SkymailBridgeConfig struct {
	// Enable must be true for the bridge to start.
	Enable bool `json:"enable"`
	// Addr is the local TCP listener Postfix's transport_map relays
	// to (e.g. "127.0.0.1:1025"). Default "127.0.0.1:1025".
	Addr string `json:"addr,omitempty"`
	// Mode "b" (default) strips ".<pk><suffix>" from host-prefixed envelopes, "a" forwards
	// verbatim. Bare PKs need the receiver's Postfix to know that domain.
	Mode string `json:"mode,omitempty"`
	// Suffix is the TLD the bridge routes over skywire, default ".skynet", independent of the
	// resolver's DomainSuffix.
	Suffix string `json:"suffix,omitempty"`
	// HeloName is the EHLO/HELO greeting sent to the peer, default "skymail-bridge.local".
	HeloName string `json:"helo_name,omitempty"`
	// RemotePort is the dmsg port dialed on the peer, default 25. The receiver must expose
	// smtpd there via `cli serve add`.
	RemotePort uint16 `json:"remote_port,omitempty"`
}

// SkymailConfig configures the visor's mailbox (pkg/skymail), SMTP on port 25 into a
// Maildir. If port 25 is forwarded to Postfix, Postfix gets the mail.
type SkymailConfig struct {
	// Enable starts the mailbox.
	Enable bool `json:"enable"`
	// Dir is the Maildir root. Default: "mail" beside the local path
	// (outside it, because the wasm visor never persists local/).
	Dir string `json:"dir,omitempty"`
	// MaxMessageSize, MaxTotalSize (bytes) and MaxAge bound the mailbox. 0 is the default
	// (10 MiB, 64 MiB, 7 days), negative no bound.
	MaxMessageSize int64    `json:"max_message_size,omitempty"`
	MaxTotalSize   int64    `json:"max_total_size,omitempty"`
	MaxAge         Duration `json:"max_age,omitempty"`
}

// DmsgAsyncConfig configures dmsg-async, store and forward for offline keys
// (pkg/dmsg/dmsgasync, docs/design/dmsg-async.md).
type DmsgAsyncConfig struct {
	Host  DmsgAsyncHostConfig  `json:"host,omitzero"`
	Inbox DmsgAsyncInboxConfig `json:"inbox,omitzero"`
}

// DmsgAsyncHostConfig makes this visor an inbox host for other keys.
type DmsgAsyncHostConfig struct {
	// Enable starts the host. Unset, it is on for a hypervisor, which then
	// holds for the visors it manages.
	Enable *bool `json:"enable,omitempty"`
	// Store is "disk" (the default) or "memory".
	Store string `json:"store,omitempty"`
	// Dir holds the disk store. Default: "dmsg-async" beside the local path.
	Dir string `json:"dir,omitempty"`
	// Hosted are further keys the host holds for, beyond its own and the
	// visors it manages.
	Hosted []cipher.PubKey `json:"hosted,omitempty"`
	// Limits. 0 means the default.
	MaxMessage        int      `json:"max_message,omitempty"`
	MaxPerRecipient   int      `json:"max_per_recipient,omitempty"`
	MaxRecipientBytes int64    `json:"max_recipient_bytes,omitempty"`
	MaxTotalSize      int64    `json:"max_total_size,omitempty"`
	TTL               Duration `json:"ttl,omitempty"`
}

// DmsgAsyncInboxConfig names where this visor's own messages wait while it is
// offline.
type DmsgAsyncInboxConfig struct {
	// Hosts are this visor's inbox hosts. Unset, they are its hypervisors.
	Hosts []cipher.PubKey `json:"hosts,omitempty"`
	// Disable turns the inbox off even when hosts are known.
	Disable bool `json:"disable,omitempty"`
	// Publish posts the inbox record to dmsg discovery. Unset means on.
	Publish *bool `json:"publish,omitempty"`
	// Allow lists the senders that may deposit. Empty allows every key.
	Allow []cipher.PubKey `json:"allow,omitempty"`
}

// Transport defines a transport config.
type Transport struct {
	Discovery           string `json:"discovery"`
	DiscoveryDmsg       string `json:"discovery_dmsg,omitempty"` // DMSG-HTTP URL for transport discovery (fallback pair with discovery)
	AddressResolver     string `json:"address_resolver"`
	AddressResolverDmsg string `json:"address_resolver_dmsg,omitempty"` // DMSG-HTTP URL for address resolver
	PublicAutoconnect   bool   `json:"public_autoconnect"`
	// Autoconnect limits the transports public autoconnect dials. Unset, it
	// keeps the built-in limits and two links per pair of sites for sudph.
	Autoconnect Autoconnect `json:"autoconnect,omitzero"`
	// HypervisorAutoconnect gates dialing direct transports to hypervisors. Nil means on, and
	// false keeps the link on the dmsg relay.
	HypervisorAutoconnect *bool `json:"hypervisor_autoconnect,omitempty"`
	// DmsgServerTransports keeps one automatic transport to each dmsg server
	// the visor holds a session with, when the server is also a visor. Nil is on.
	DmsgServerTransports *bool `json:"dmsg_server_transports,omitempty"`
	// TCPNotSentLowat caps unsent bytes per stcpr/stcp transport (TCP_NOTSENT_LOWAT). Unset is
	// 128 KiB, 0 the kernel default. Linux and Android, new transports only.
	TCPNotSentLowat       *int            `json:"tcp_notsent_lowat,omitempty"`
	TransportSetupPKs     []cipher.PubKey `json:"transport_setup"`
	UserTransportSetupPKs []cipher.PubKey `json:"user_transport_setup,omitempty"` // user-added keys, preserved across config refresh
	TPSetupSK             *cipher.SecKey  `json:"tps_sk,omitempty"`
	TPSDmsg               *TPSDmsgConfig  `json:"tps_dmsg,omitempty"`
	LogStore              *LogStore       `json:"log_store"`
	StcprPort             int             `json:"stcpr_port"`
	SudphPort             int             `json:"sudph_port"`
	// TransportPort, when non-zero, is one port shared by QUIC and sudph (udp) and stcpr and WS
	// (tcp). A non-zero per-type port overrides it. 0 binds per type.
	TransportPort int `json:"transport_port,omitempty"`
	// QUICPort pins the QUIC UDP port (#2607), 0 binding an ephemeral one that is registered
	// with the AR anyway. Pin it for firewall rules.
	QUICPort int `json:"quic_port,omitempty"`
	// WTPort pins the WebTransport UDP port, 0 ephemeral. It needs its own socket, apart from
	// transport_port, because two QUIC listeners cannot share one.
	WTPort int `json:"wt_port,omitempty"`
	// WSTable pins WebSocket peers by PK to wss:// URL, so they are dialed without an AR
	// lookup, like STCP's pk_table.
	WSTable map[cipher.PubKey]string `json:"ws_table,omitempty"`
	// WTTable pins WebTransport peers by PK to {url, cert_hash}, dialed without an AR lookup.
	// WT has no CA, so the cert hash is pinned.
	WTTable map[cipher.PubKey]WTPeer `json:"wt_table,omitempty"`
	// QUICTable pins QUIC peers by PK to "host:port", consulted before the AR.
	QUICTable map[cipher.PubKey]string `json:"quic_table,omitempty"`
	// ARTransportLimit is read by SIGN only, >= 0 registers with AR, < 0 never (outbound only).
	// It never deregisters, which the SD drain MaxTransports covers.
	ARTransportLimit int `json:"ar_transport_limit,omitempty"`
	// NoDirectTransports stops CREATING direct transports by any path. DMSG is still created,
	// and inbound dials are unaffected.
	NoDirectTransports bool `json:"no_direct_transports,omitempty"`
	// TransportCreateDeny lists types the visor must not create, dmsg included, on top of
	// no_direct_transports. Legacy aliases (quic/ws/wt) are accepted.
	TransportCreateDeny []string `json:"transport_create_deny,omitempty"`
	// NetworkWatchInterval is how often interfaces and route are checked for a network move.
	// Zero means 12s, negative turns it off.
	NetworkWatchInterval Duration `json:"network_watch_interval,omitempty"`
	// PublicIPCheckInterval is how often the dmsg servers are asked for our public IP. Zero
	// means 12m, negative turns it off.
	PublicIPCheckInterval Duration `json:"public_ip_check_interval,omitempty"`
	// Network limits the interfaces and addresses the visor advertises to
	// peers. Nil advertises every non-virtual interface.
	Network *NetworkPolicy `json:"network,omitempty"`
}

// WTPeer is a static WebTransport peer, its https:// endpoint and the lowercase hex SHA-256
// of its self-signed cert, which the dialer pins.
type WTPeer struct {
	URL      string `json:"url"`
	CertHash string `json:"cert_hash"`
}

// TPSDmsgConfig configures the embedded Transport Setup Node's dmsg client.
// If nil, defaults are used: MinSessions=0 (connect to all servers), ServerType="" (all types).
type TPSDmsgConfig struct {
	// MinSessions is the minimum number of dmsg server sessions.
	// 0 means connect to ALL available servers (recommended for TPS).
	MinSessions int `json:"min_sessions"`
	// ServerType filters which dmsg servers to connect to: "official", "community", or "" for all.
	ServerType string `json:"server_type"`
}

// LogStore configures a LogStore.
type LogStore struct {
	// Type defines the log store type. Valid values: file, memory.
	Type             string   `json:"type"`
	Location         string   `json:"location"`
	RotationInterval Duration `json:"rotation_interval"` // time value, examples: 10s, 1m, 1h etc
}

// Routing configures routing.
type Routing struct {
	RouteSetupNodes     []cipher.PubKey `json:"route_setup_nodes,omitempty"`
	UserRouteSetupNodes []cipher.PubKey `json:"user_route_setup_nodes,omitempty"` // user-added keys, preserved across config refresh
	RouteSetupSK        *cipher.SecKey  `json:"route_setup_sk,omitempty"`         // Embedded route setup-node secret key
	RouteFinder         string          `json:"route_finder"`
	RouteFinderDmsg     string          `json:"route_finder_dmsg,omitempty"`
	RouteFinderTimeout  Duration        `json:"route_finder_timeout,omitempty"`
	MinHops             uint16          `json:"min_hops"`
	// NoTransit refuses to be an intermediate hop, keeping own and ending routes. It enforces
	// itself, and the route finder is only told to stop proposing us.
	NoTransit bool `json:"no_transit,omitempty"`
	// CalculateRoutes computes routes locally from cached TPD data instead of the route finder.
	// --use-rf overrides it at runtime.
	CalculateRoutes bool `json:"calculate_routes,omitempty"`
	// ParallelRouteSetup is how many candidate route group setups race per dial. 0 is the
	// built-in default, 1 is strictly sequential.
	ParallelRouteSetup int `json:"parallel_route_setup,omitempty"`

	// ExcludeSameLanHops (nil means true) drops same-LAN peers as intermediates, which add a
	// hop but no path diversity. They stay usable as destinations.
	ExcludeSameLanHops *bool `json:"exclude_same_lan_hops,omitempty"`
	// TransportPreference orders types for riding and creating transports, names as in
	// tptypes.Known(). Unlisted sort last. Settable at runtime.
	TransportPreference []string `json:"transport_preference,omitempty"`

	// RouteExcludeTransportTypes drops any route with a hop of these types, unlike
	// TransportPreference. Use for flaky types (a stalled webrtc leg wedges the mux).
	RouteExcludeTransportTypes []string `json:"route_exclude_transport_types,omitempty"`

	// MuxFEC opts into FEC on mux route groups (K=8, R=2), needing both ends. Off because legs
	// are reliable and repair added 25% or more wire overhead.
	MuxFEC bool `json:"mux_fec,omitempty"`

	// RouterSettings maps knob names to values, only explicitly set ones, so changed defaults
	// are picked up. Restored at boot by init_router.
	RouterSettings map[string]string `json:"router_settings,omitempty"`

	// RouterAppSettings are per-app router overrides from `route settings --app`, kept across
	// restarts.
	RouterAppSettings map[string]map[string]string `json:"router_app_settings,omitempty"`

	// EnableCascadeRouteSetup opts into source-driven cascade setup. Off by default because
	// multihop routes set up this way carry no traffic.
	EnableCascadeRouteSetup bool `json:"enable_cascade_route_setup,omitempty"`

	// PolicyPerDial is "preset:<name>", "@/x.star", "@/x.wasm", inline Starlark or empty.
	// See docs/routing_policy_rfc.md.
	PolicyPerDial string `json:"policy_per_dial,omitempty"`

	// PolicyOnControlPorts applies the routing policy to control ports (pty 22, setup 36, ...).
	// Off, because bandwidth spreading breaks their handshakes.
	PolicyOnControlPorts bool `json:"policy_on_control_ports,omitempty"`
}

// PublicVisorConfig configures public visor behavior and service discovery registration.
type PublicVisorConfig struct {
	// RegistrationTimeout is the wait for an external STCPR connection before leaving service
	// discovery, to prove reachability. 0 skips it, default 10m.
	RegistrationTimeout Duration `json:"registration_timeout,omitempty"`

	// MaxTransports is the distinct-peer count at which a public visor pauses its SD
	// registration. 0 never does, default PublicVisorMaxTransports (2048).
	MaxTransports int `json:"max_transports,omitempty"`
}

// Launcher configures the app
type Launcher struct {
	ServiceDisc     string `json:"service_discovery"`
	ServiceDiscDmsg string `json:"service_discovery_dmsg,omitempty"` // DMSG-HTTP URL for service discovery
	// Apps uses appsList so each Args is one shell-like string on disk. Old array form still
	// loads.
	Apps              appsList `json:"apps"`
	ServerAddr        string   `json:"server_addr"`
	BinPath           string   `json:"bin_path"`
	DisplayNodeIP     bool     `json:"display_node_ip"`
	HeartbeatInterval Duration `json:"heartbeat_interval,omitempty"`
	// ProxyExitPinsDropped is set once ProxyExitPinDropOnce has run.
	ProxyExitPinsDropped bool `json:"proxy_exit_pins_dropped,omitempty"`
}

// Flush flushes the config to file (if specified).
func (v1 *V1) Flush() error {
	v1.mu.Lock()
	defer v1.mu.Unlock()

	return v1.Common.flush(v1)
}

// UpdateMinHops updates min_hops config
func (v1 *V1) UpdateMinHops(hops uint16) error {
	v1.mu.Lock()
	v1.Routing.MinHops = hops
	v1.mu.Unlock()

	return v1.flush(v1)
}

// ProxyExitPinDropOnce removes appName's --srv once per config and returns the key. Browser
// visors persisted a chosen exit (#4415) that later read as a pin (#4931).
func (v1 *V1) ProxyExitPinDropOnce(appName string) (string, error) {
	v1.mu.Lock()
	if v1.Launcher == nil || v1.Launcher.ProxyExitPinsDropped {
		v1.mu.Unlock()
		return "", nil
	}
	v1.Launcher.ProxyExitPinsDropped = true
	dropped := ""
	for i := range v1.Launcher.Apps {
		a := &v1.Launcher.Apps[i]
		if a.Name != appName {
			continue
		}
		for j := 0; j+1 < len(a.Args); j++ {
			if a.Args[j] == "--srv" {
				dropped = a.Args[j+1]
				a.Args = append(a.Args[:j:j], a.Args[j+2:]...)
				break
			}
		}
	}
	v1.mu.Unlock()

	return dropped, v1.flush(v1)
}

// UpdatePersistentTransports updates persistent_transports in config
func (v1 *V1) UpdatePersistentTransports(pTps []tspec.PersistentTransports) error {
	v1.mu.Lock()
	v1.PersistentTransports = pTps
	v1.mu.Unlock()

	return v1.flush(v1)
}

// UpdateHypervisors persists hypervisor PKs across restarts. Flush errors of non-file
// configs are returned and may be ignored.
func (v1 *V1) UpdateHypervisors(pks []cipher.PubKey) error {
	v1.mu.Lock()
	v1.Hypervisors = pks
	v1.mu.Unlock()

	return v1.flush(v1)
}

// GetHypervisors returns a copy of the configured hypervisor PKs, read under
// the lock UpdateHypervisors writes them with.
func (v1 *V1) GetHypervisors() []cipher.PubKey {
	v1.mu.RLock()
	defer v1.mu.RUnlock()
	return append([]cipher.PubKey(nil), v1.Hypervisors...)
}

// PtyFsMount is a peer visor's filesystem, served by its sftp-over-pty
// subsystem, that the visor mounts at Dir and keeps mounted.
type PtyFsMount struct {
	PK         cipher.PubKey `json:"pk"`
	Dir        string        `json:"dir"`
	RemoteRoot string        `json:"remote_root,omitempty"`
	ReadOnly   bool          `json:"read_only,omitempty"`
	// Transport is "dmsg", "skynet", or empty for auto (skynet, then dmsg).
	Transport string `json:"transport,omitempty"`
	// LocalUser owns the mounted files, which other local users may then
	// open as their mode allows. Empty keeps the mount to the visor's user.
	LocalUser string `json:"local_user,omitempty"`
	// RemoteUser asks the peer to serve the files as that account. The peer
	// allows it only if its pty.key_access lists that user for this visor.
	RemoteUser string `json:"remote_user,omitempty"`
}

// PtyFsMount transports.
const (
	PtyFsMountTransportAuto   = "auto"
	PtyFsMountTransportDmsg   = "dmsg"
	PtyFsMountTransportSkynet = "skynet"
)

// PtyFsMountsUpdate replaces pty_fs_mounts and writes the config.
func (v1 *V1) PtyFsMountsUpdate(mounts []PtyFsMount) error {
	v1.mu.Lock()
	v1.PtyFsMounts = mounts
	v1.mu.Unlock()

	return v1.flush(v1)
}

// PtyFsMountsList returns a copy of pty_fs_mounts.
func (v1 *V1) PtyFsMountsList() []PtyFsMount {
	v1.mu.RLock()
	defer v1.mu.RUnlock()
	return append([]PtyFsMount(nil), v1.PtyFsMounts...)
}

// GetPersistentTransports gets persistent_transports from config
func (v1 *V1) GetPersistentTransports() ([]tspec.PersistentTransports, error) {
	v1.mu.Lock()
	defer v1.mu.Unlock()
	return v1.PersistentTransports, nil
}

// UpdateLogRotationInterval updates log_rotation_interval in config
func (v1 *V1) UpdateLogRotationInterval(d Duration) error {
	v1.mu.Lock()
	v1.Transport.LogStore.RotationInterval = d
	v1.mu.Unlock()

	return v1.flush(v1)
}

// GetLogRotationInterval gets log_rotation_interval from config
func (v1 *V1) GetLogRotationInterval() (Duration, error) {
	v1.mu.Lock()
	defer v1.mu.Unlock()
	return v1.Transport.LogStore.RotationInterval, nil
}

// UpdatePublicAutoconnect updates public_autoconnect in config
func (v1 *V1) UpdatePublicAutoconnect(pAc bool) error {
	v1.mu.Lock()
	v1.Transport.PublicAutoconnect = pAc
	v1.mu.Unlock()

	return v1.flush(v1)
}

// UpdateCalculateRoutes updates calculate_routes in routing config
func (v1 *V1) UpdateCalculateRoutes(enabled bool) error {
	v1.mu.Lock()
	v1.Routing.CalculateRoutes = enabled
	v1.mu.Unlock()

	return v1.flush(v1)
}

// GetCalculateRoutes gets calculate_routes from routing config
func (v1 *V1) GetCalculateRoutes() bool {
	v1.mu.RLock()
	defer v1.mu.RUnlock()
	return v1.Routing.CalculateRoutes
}

// mergePubKeys returns the union of the slices, keeping primary's order and appending new
// keys from extra.
func mergePubKeys(primary, extra []cipher.PubKey) []cipher.PubKey {
	if len(extra) == 0 {
		return primary
	}
	if len(primary) == 0 {
		return extra
	}
	seen := make(map[cipher.PubKey]struct{}, len(primary)+len(extra))
	merged := make([]cipher.PubKey, 0, len(primary)+len(extra))
	for _, k := range primary {
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		merged = append(merged, k)
	}
	for _, k := range extra {
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		merged = append(merged, k)
	}
	return merged
}

// EffectiveRouteSetupNodes returns the union of deployment route setup nodes
// (managed by config refresh) and user-added route setup nodes.
func (v1 *V1) EffectiveRouteSetupNodes() []cipher.PubKey {
	if v1 == nil || v1.Routing == nil {
		return nil
	}
	return mergePubKeys(v1.Routing.RouteSetupNodes, v1.Routing.UserRouteSetupNodes)
}

// EffectiveTransportSetupPKs returns the union of deployment transport setup
// public keys (managed by config refresh) and user-added keys.
func (v1 *V1) EffectiveTransportSetupPKs() []cipher.PubKey {
	if v1 == nil || v1.Transport == nil {
		return nil
	}
	return mergePubKeys(v1.Transport.TransportSetupPKs, v1.Transport.UserTransportSetupPKs)
}

// EffectiveSurveyWhitelist returns the union of deployment survey whitelist
// keys (managed by config refresh) and user-added keys.
func (v1 *V1) EffectiveSurveyWhitelist() []cipher.PubKey {
	if v1 == nil {
		return nil
	}
	return mergePubKeys(v1.SurveyWhitelist, v1.UserSurveyWhitelist)
}

// AppSettingsEntry is one app's persisted live knobs as skysettings encodes them. The
// config does not interpret them, so new knobs need no change here.
type AppSettingsEntry struct {
	Values map[string]int64  `json:"values,omitempty"`
	Text   map[string]string `json:"text,omitempty"`
}

// UpdateAppSettings replaces the persisted per-app live knobs wholesale and
// flushes. An app with neither map is dropped, so a reset leaves no husk.
func (v1 *V1) UpdateAppSettings(vals map[string]map[string]int64, text map[string]map[string]string) error {
	v1.mu.Lock()
	next := make(map[string]AppSettingsEntry, len(vals)+len(text))
	for app, v := range vals {
		if len(v) == 0 {
			continue
		}
		e := next[app]
		e.Values = v
		next[app] = e
	}
	for app, t := range text {
		if len(t) == 0 {
			continue
		}
		e := next[app]
		e.Text = t
		next[app] = e
	}
	if len(next) == 0 {
		next = nil
	}
	v1.AppSettings = next
	v1.mu.Unlock()

	return v1.flush(v1)
}

// UpdatePtyWhitelist persists the dmsgpty whitelist. Same lock+flush shape as
// UpdateHypervisors.
func (v1 *V1) UpdatePtyWhitelist(pks []cipher.PubKey) error {
	v1.mu.Lock()
	if v1.Pty == nil {
		v1.Pty = &Pty{}
	}
	v1.Pty.Whitelist = pks
	v1.mu.Unlock()

	return v1.flush(v1)
}

// HostBridgeConfig is the host bridge a browser visor uses for host sockets, kept to
// reconnect at boot. See pkg/hostbridge.
type HostBridgeConfig struct {
	// Secret is the pairing secret the bridge gave this visor. It comes first
	// so the runtime-config view can drop its line. See redactSecrets.
	Secret string `json:"secret,omitempty"`
	// URL is the one the bridge prints, token included.
	URL      string                    `json:"url"`
	Forwards []HostBridgeForwardConfig `json:"forwards"`
}

// HostBridgeForwardConfig passes connections to Host, on the bridge's host,
// to Local, an address the visor dials.
type HostBridgeForwardConfig struct {
	Host  string `json:"host"`
	Local string `json:"local"`
}

// UpdateHostBridge sets the host bridge section, nil to remove it, and saves
// the config.
func (v1 *V1) UpdateHostBridge(hb *HostBridgeConfig) error {
	v1.mu.Lock()
	v1.HostBridge = hb
	v1.mu.Unlock()

	return v1.flush(v1)
}

// PtyKeyAccess limits one whitelisted key. Root is an absolute folder: the
// key's file mount sees it as /, and its shell and exec are refused.
type PtyKeyAccess struct {
	PK   cipher.PubKey `json:"pk"`
	Root string        `json:"root,omitempty"`
	// User runs the key's shell, exec and file mount as that account. Only a
	// visor running as root can switch to another user.
	User string `json:"user,omitempty"`
	// Users are other accounts the key may ask for with --remote-user.
	Users []string `json:"users,omitempty"`
}

// PtyKeyLimited reports whether pk has an entry in pty.key_access.
func (v1 *V1) PtyKeyLimited(pk cipher.PubKey) bool {
	v1.mu.RLock()
	defer v1.mu.RUnlock()
	return v1.Pty != nil && slices.ContainsFunc(v1.Pty.KeyAccess, func(entry PtyKeyAccess) bool { return entry.PK == pk })
}

// UpdatePtyKeyAccess replaces the per-key limits and flushes the config.
func (v1 *V1) UpdatePtyKeyAccess(entries []PtyKeyAccess) error {
	v1.mu.Lock()
	if v1.Pty == nil {
		v1.Pty = &Pty{}
	}
	v1.Pty.KeyAccess = entries
	v1.mu.Unlock()

	return v1.flush(v1)
}
