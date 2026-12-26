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
	// Resolvers declares ADDITIONAL resolving proxies beyond the dmsg_web /
	// skynet_web pair above — each with its own port, bind address, domain
	// suffix and (for a dmsg one) its own identity. Purely additive: absent,
	// which is every config written before it existed, means exactly the
	// two primaries. See resolvers.go.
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
	// EmbeddedServices are deployment services (transport-discovery,
	// address-resolver, route-finder, service-discovery) this visor runs
	// in-process, each mounted under a path prefix on its dmsg HTTP port
	// and addressed as dmsg://<visor pk>:80/<prefix>/... Blocks have the
	// same shape as a services.json entry plus an optional "prefix".
	EmbeddedServices []services.Block `json:"embedded_services,omitempty"`
	// DeploymentStatusAddr serves the status page of the embedded services
	// over plain HTTP, such as 127.0.0.1:8082 for a reverse proxy. It is also
	// at /status on the dmsg HTTP port. Empty serves it there only.
	DeploymentStatusAddr string `json:"deployment_status_addr,omitempty"`

	// Stats configures the visor-local telemetry store. Nil/zero
	// values use defaults; Disabled=true skips the store entirely.
	Stats *Stats `json:"stats,omitempty"`

	// Skychat carries chat-app-related visor-side configuration that
	// doesn't fit elsewhere. Currently just opt-in group-message
	// persistence; expected to grow as the chat surface evolves.
	Skychat *Skychat `json:"skychat,omitempty"`

	// Wallet configures the skycoin-web wallet: whether to serve the
	// frontend, and — the one axis the operator actually chooses — where
	// keys live (browser | disk | remote). One block covers the native
	// visor, `hv serve` and the wasm visor; what varies is which custody
	// modes a given build can realize, which V1.WalletCustody() clamps.
	// Nil (a config predating this block) serves the wallet with browser
	// custody, i.e. existing behavior. See
	// docs/design/skycoin-web-wallet-architecture.md.
	Wallet *WalletConfig `json:"wallet,omitempty"`

	// CoinNodes lists fibercoin nodes (see servicedisc.ServiceTypeCoin)
	// this visor forwards over dmsg and advertises in service discovery,
	// so a browser/thin-client wallet can discover and reach a node for
	// the right coin over the mesh with no local full node and no launch
	// flags. Each entry is health-gated (see pkg/visor/init_coinnode.go):
	// the visor probes the node's HTTP /health on the SD heartbeat
	// interval and only advertises it while it answers — no dead entries.
	CoinNodes []CoinNodeConfig `json:"coin_nodes,omitempty"`

	SurveyWhitelist     []cipher.PubKey `json:"survey_whitelist"`
	UserSurveyWhitelist []cipher.PubKey `json:"user_survey_whitelist,omitempty"` // user-added keys, preserved across config refresh
	Hypervisors         []cipher.PubKey `json:"hypervisors"`
	CLIAddr             string          `json:"cli_addr"`

	// HypervisorRPCRestricted serves the reduced RPC method set
	// (registerVisorRPCRestricted) to every network-facing RPC peer —
	// hypervisors, transport and dmsg RPC — instead of the full set.
	// The phone profile pins it on: the app tells the user a granted
	// key drives the visor without running programs or rewriting the
	// config, and the method set is what makes that true. It also keeps
	// the pty (shell, files) to the keys in pty.whitelist, so a
	// hypervisor gets neither. Desktop visors leave it off.
	HypervisorRPCRestricted bool `json:"hypervisor_rpc_restricted,omitempty"`

	// KeyRing is a small wallet-like set of deterministically-derived keys (from
	// the visor secret key). Currently mints standalone-hypervisor identities
	// (the since-retired cli hv gen). Optional; absent on visors that never derived one.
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
	// SurveyClientSK is the CLI-side identity used by
	// `skywire cli log <subcommand>` to authenticate against remote
	// visors' survey_whitelist gates (visor logserver port 80 over
	// dmsg). When non-empty, parses as a hex SecKey; the derived PK
	// is the identity the remote checks against its survey_whitelist.
	// Empty (default) falls through to --sk flag → DMSGCURL_SK env →
	// ephemeral random keypair. Server-side: never read; the visor
	// ignores this field entirely.
	SurveyClientSK string `json:"survey_client_sk,omitempty"`

	RewardAddress    string `json:"reward_address,omitempty"`
	RewardSystem     string `json:"reward_system,omitempty"`
	RewardSystemDmsg string `json:"reward_system_dmsg,omitempty"`
	MemoryLimit      string `json:"memory_limit,omitempty"` // Go memory limit: "none" (the default), a size like "256MiB", or "auto" for 90% of total RAM
	// FlightRecorder keeps the last seconds of execution trace in memory for
	// stall diagnosis. Off by default because it allocates heavily.
	FlightRecorder bool `json:"flight_recorder,omitempty"`

	// AppSettings holds the live tuning knobs an operator set per app
	// (`skywire cli proxy settings`), so they survive a visor restart the way
	// routing.mux_fec does. The visor restores them into the proc manager at
	// boot and the app pulls them on its first tick; a `--reset` removes the
	// entry. Absent on every config written before it existed, which means
	// exactly "no knob was ever set".
	AppSettings map[string]AppSettingsEntry `json:"app_settings,omitempty"`

	Hypervisor *HypervisorConfig `json:"hypervisor,omitempty"`
}

// GroupHistoryOff as Skychat.GroupHistoryDB turns group history off.
const GroupHistoryOff = "off"

// Skychat carries chat-app-related visor-side configuration. Optional —
// nil leaves every knob at its default.
type Skychat struct {
	// GroupHistoryDB is the bolt store every group message is mirrored
	// into. The Visor.GroupHistory RPC, the skychat UI and
	// `skywire cli skychat group history` read from it.
	//
	// Path may be absolute (used verbatim) or relative — relative paths
	// resolve under <LocalPath>/skychat/. Empty means group-history.db,
	// and GroupHistoryOff ("off") keeps groups in memory only, bounded by
	// the inbox ring buffer (~1024 messages).
	//
	// Limits track history.DefaultLimits() with a couple of group-
	// aware overrides (rate-limit disabled, larger per-group cap).
	// A future config knob may expose the limits directly.
	GroupHistoryDB string `json:"group_history_db,omitempty"`

	// GroupMemoryMessages is how many messages of each group feed stay in
	// memory; the rest of the history is read back from the CXO store on
	// disk. Zero means 1000, negative keeps whole feeds in memory. Browser
	// visors have no disk store and keep everything regardless.
	GroupMemoryMessages int `json:"group_memory_messages,omitempty"`

	// GroupHistoryMessages is how many messages of each group the history
	// store keeps before it drops the oldest. Zero means 5000, negative keeps
	// every message.
	GroupHistoryMessages int `json:"group_history_messages,omitempty"`
}

// CoinNodeConfig describes one fibercoin node this visor exposes over dmsg
// and advertises in service discovery (servicedisc.ServiceTypeCoin). The node
// (e.g. `skywire skycoin daemon`) runs INDEPENDENTLY of the visor and serves a
// plain HTTP API on localhost; the visor merely reverse-proxies it over the
// mesh and, on the SD heartbeat interval, reads its /api/v1/health to build a
// truthful, DETECTED CoinInfo advertisement (never operator-claimed identity).
type CoinNodeConfig struct {
	// LocalAddr is the node's HTTP API address on this host
	// (e.g. "127.0.0.1:6420" — the skycoin daemon default). The visor
	// reverse-proxies this over dmsg and probes <LocalAddr>/api/v1/health.
	LocalAddr string `json:"local_addr"`
	// DmsgPort is the dmsg port the node is exposed on. The advertised SD
	// entry address is <this-visor-PK>:<DmsgPort>, which a wallet dials
	// through the mesh (or the wasm visor's HTTP-over-dmsg shim).
	DmsgPort uint16 `json:"dmsg_port"`
	// Whitelist, when non-empty, restricts which peer PKs may reach the
	// forwarded node. Empty (default) = any authenticated peer — the usual
	// choice for a public read-mostly coin API.
	Whitelist []cipher.PubKey `json:"whitelist,omitempty"`
}

// Pty configures the pseudoterminal subsystem (formerly Dmsgpty).
// The struct shape is unchanged across the rename; the V1.Pty
// field's JSON tag accepts both "pty" (canonical) and "dmsgpty"
// (legacy) via V1.UnmarshalJSON in config_compat.go.
type Pty struct {
	DmsgPort  uint16          `json:"dmsg_port"`
	CLINet    string          `json:"cli_network"`
	CLIAddr   string          `json:"cli_address"`
	Whitelist []cipher.PubKey `json:"whitelist"`

	// KeyAccess limits whitelisted keys on this visor. A key with a root may
	// use files only, inside that folder. A key with a user runs as that
	// account (`cli config set pty.key_access`).
	KeyAccess []PtyKeyAccess `json:"key_access,omitempty"`

	// SshListen, when non-empty, brings up a direct-TCP entry point
	// for the dmsgpty / dmsgscp / dmsgcat protocols, separate from the
	// dmsg-overlay path. Listening address in net.Listen format —
	// `:2022`, `0.0.0.0:2022`, `127.0.0.1:2022`, etc. Empty (default)
	// disables it: only the dmsg-overlay entry point is served.
	//
	// This is the surface that `skywire cli pty shell` (client) and
	// `skywire cli pty host` (server) expose as the OpenSSH-equivalent
	// shell over skywire identity.
	//
	// Auth flow per accepted TCP connection:
	//   1. Noise XK handshake using the visor's identity keypair —
	//      the client side pins the server's PK (same trust model as
	//      ssh's host key check) and the server learns the client's PK
	//      from the handshake.
	//   2. The learned client PK is checked against the SAME whitelist
	//      that gates the dmsg-overlay accept loop. No separate ACL.
	//   3. On accept, the stream is handed to the existing dmsgpty
	//      mux so dmsgpty / dmsgscp / dmsgcat clients work uniformly
	//      over either transport.
	//
	// Motivation: operators who have direct IP reachability to a peer
	// can `cli pty shell <pk>@<host>:<port>` — no dmsg-discovery dependency,
	// lower latency for known endpoints, same PK-based auth model.
	SshListen string `json:"ssh_listen,omitempty"`

	// PersistentSessions, when true, keeps an interactive pty's shell
	// running across a dropped stream instead of killing it: the host
	// detaches the follower and a reconnecting client (the hypervisor web
	// terminal, or `cli pty`) reattaches by session id, replaying buffered
	// output. A bounded GC reaps detached sessions after an idle TTL so an
	// abandoned shell can't leak. Off by default — opt in per visor; the
	// web terminal degrades to fresh-shell-on-reconnect against hosts that
	// have it off.
	PersistentSessions bool `json:"persistent_sessions,omitempty"`

	// AllowRPCExec gates the visor-RPC-initiated dmsgpty exec path
	// (API.DmsgPtyExec, reached by `skywire cli dmsg pty` / `cli pty
	// exec --via`). OFF by default: without it, any local process that
	// can reach the visor's RPC socket (loopback :3435 on a root
	// deployment — every local user) could borrow the visor's identity
	// to open an authenticated dmsgpty stream to itself or to any peer
	// that whitelists this visor, i.e. a local privilege-escalation /
	// lateral-movement vector distinct from the whitelist-gated INBOUND
	// dmsgpty host. Enabling it is an operator opt-in for a control /
	// jump node that legitimately drives remote `cli pty exec` sessions.
	// This gate does NOT affect the inbound dmsgpty host (the hypervisor
	// web terminal and standalone dmsgpty-cli use separate, whitelist-
	// gated paths), only the outbound RPC-initiated exec.
	AllowRPCExec bool `json:"allow_rpc_exec,omitempty"`
}

// Dmsgscp configures the dmsgscp-host (scp-over-dmsg daemon).
// The host is on by default — access is gated by the same whitelist
// that dmsgpty uses (a peer's PK must be on the list to be served).
// Operators who want to disable it entirely set Disabled=true. When
// Whitelist is empty the host reuses Pty.Whitelist so trusting
// a peer for pty implicitly trusts them for file transfer too.
//
// The host listens on BOTH dmsg and the skywire router (skynet) at
// the same port number — same dual-listen pattern dmsg_http and
// others use. dmsg covers the bootstrap path (works before any
// router transport is up); skynet covers steady-state operation
// over arbitrary transports.
type Dmsgscp struct {
	// Disabled, when true, suppresses both the dmsg and skynet
	// listeners. Default false (== on). Inverted from the original
	// `Enabled` field so the zero value matches the default.
	Disabled bool `json:"disabled,omitempty"`
	// DmsgPort is the dmsg port to listen on; zero means use
	// dmsgscp.DefaultPort (23). The skynet mirror binds the same
	// port number on the router for parity.
	DmsgPort uint16 `json:"dmsg_port,omitempty"`
	// RootDir is the filesystem directory the host serves files
	// from (its effective chroot). Empty means
	// <local_path>/scp-root is used.
	RootDir string `json:"root_dir,omitempty"`
	// Whitelist optionally overrides the dmsgpty whitelist. When
	// nil or empty, init reuses Pty.Whitelist.
	Whitelist []cipher.PubKey `json:"whitelist,omitempty"`
}

// Stats configures the visor-local telemetry store. Defaults are
// applied lazily when the field is nil or any individual sub-field
// is its zero value, so dropping the entire block from a config is
// safe.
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
	// DedicatedTPListFeed, when true, publishes the transport-list
	// discovery snapshot on its OWN CXO node/port
	// (skyenv.DmsgVisorTPListCXOPort) instead of on the telemetry feed.
	//
	// Default (false) is the CONSOLIDATED single-feed model: the tp-list
	// leaf rides the telemetry Root as a top-level leaf, so TPD holds ONE
	// CXO connection per visor instead of two. TPD's aggregator extracts
	// the tp-list via its targeted discovery-leaf fetch, which lands the
	// small leaf reliably now that the compact sharded telemetry keeps the
	// whole Root small (≈16 shard leaves + 1 tp-list leaf) — the condition
	// that was missing when the earlier consolidation (#4184) had to be
	// reverted (#4189) over a bulky per-transport-leaf Root. Halving the
	// visor↔TPD connections cuts TPD's per-connection goroutines and the
	// per-session dmsg handshake load on the dmsg servers.
	//
	// Set true only as a transitional escape hatch — e.g. if a busy hub's
	// tp-list is ever observed to under-fill on the combined feed.
	DedicatedTPListFeed bool `json:"dedicated_tplist_feed,omitempty"`
}

// LogServer configures the dmsghttp log server's optional localhost endpoint.
// When LocalAddr is set (non-empty), the log server also serves on localhost without authentication.
type LogServer struct {
	// LocalAddr enables serving on localhost (e.g., "localhost:8002" or "127.0.0.1:8002").
	// If empty, the listener auto-assigns a port.
	LocalAddr string `json:"local_addr"`
	// LocalDisabled turns the localhost listener off entirely. The
	// listener answers without a password, so hosts that must not
	// expose it — the phone profile pins this on — set it true.
	// Security review of mobile 0.0.16, finding 4.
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

// DmsgWebConfig enables the embedded `.dmsg` resolving proxy hosted by
// the visor. When Enable is true, the visor serves a SOCKS5 proxy on
// ProxyPort plus an HTTP bridge on WebPort; browsers pointed at the
// SOCKS5 proxy can load http://somekey.dmsg URLs directly. Reuses the
// visor's own dmsg client for the outbound fetches, so no extra dmsg
// identity or session load is incurred.
//
// This is the in-process version of the `skywire dmsg web` CLI, so
// the same domain-suffix resolving behavior is available without
// running a separate utility alongside the visor.
type DmsgWebConfig struct {
	// Enable must be true for the resolver to start.
	Enable bool `json:"enable"`
	// SecretKey runs the resolver under its OWN dmsg identity instead of the
	// visor's. Unset (the default) keeps today's behavior: the resolver
	// borrows v.dmsgC and answers as the visor.
	//
	// It exists because some keys cannot move. The survey whitelist knows the
	// key the resolving proxy runs under, so rotating it means updating the
	// deployment; but running a second FULL dmsg client to hold that key
	// costs its own sessions to every server and its own discovery entry,
	// re-registered on every restart — the identity churn that got the tpviz
	// throwaway client removed in #4500/#4501.
	//
	// Set here, the resolver's client is attached IN-PROCESS to the visor's
	// own relay (dmsg.AttachInProcess): one session, over an in-memory pipe,
	// no discovery entry, and every stream carried by the visor's sessions
	// and transports. The host pays for dmsg once and the key never rotates.
	//
	// Nothing dials this key inbound except through the visor, so it suits an
	// outbound resolver and NOT a service that must be reachable on its own.
	SecretKey *cipher.SecKey `json:"secret_key,omitempty"`
	// ProxyPort is the local SOCKS5 listener. Default 4445.
	ProxyPort uint `json:"proxy_port,omitempty"`
	// ProxyAddr is the host the SOCKS5 proxy binds to. Empty = loopback
	// ("127.0.0.1"). Set to "0.0.0.0" or a LAN IP to serve OTHER devices on
	// the network — e.g. a board acting as a `.dmsg` gateway for a home
	// router's LAN. Only bind a non-loopback address on a trusted network.
	ProxyAddr string `json:"proxy_addr,omitempty"`
	// WebPort is the local HTTP bridge the SOCKS5 proxy rewrites
	// matched hosts to. Default 8080.
	WebPort uint `json:"web_port,omitempty"`
	// DomainSuffix is the TLD treated as DMSG addresses. Default ".dmsg".
	DomainSuffix string `json:"domain_suffix,omitempty"`
	// UpstreamSOCKS, if set, forwards non-matching CONNECTs to this
	// upstream SOCKS5 server (e.g. "127.0.0.1:1080" for a chained
	// skysocks-client). Empty = direct connect.
	UpstreamSOCKS string `json:"upstream_socks,omitempty"`
	// UpstreamRules send chosen domains to another upstream (a second
	// skysocks-client, say) or "direct", ahead of UpstreamSOCKS. The longest
	// matching suffix wins.
	UpstreamRules []proxyroute.Rule `json:"upstream_rules,omitempty"`
	// TLSMITM enables on-the-fly TLS termination for browser
	// connections to <pk>.dmsg on TLSPort, using a leaf cert minted
	// from a locally-installed CA at TLSCAPath/TLSCAKeyPath. Off by
	// default; when off the resolver behaves exactly as before.
	// See pkg/skynetca and docs/skynet-tls.md for the trust model.
	TLSMITM bool `json:"tls_mitm,omitempty"`
	// TLSPort is the destination port treated as TLS. Default 443.
	TLSPort uint16 `json:"tls_port,omitempty"`
	// TLSUpstreamPort is the destination port a MITM'd connection is sent
	// to once decrypted. Default 80, where visors serve HTTP.
	TLSUpstreamPort uint16 `json:"tls_upstream_port,omitempty"`
	// TLSCAPath / TLSCAKeyPath point to a CA generated by
	// `skywire cli resolver ca gen`. Both required when TLSMITM
	// is true. The visor logs and falls back to non-MITM mode if
	// either is missing or unreadable; it does not refuse to start.
	TLSCAPath    string `json:"tls_ca_path,omitempty"`
	TLSCAKeyPath string `json:"tls_ca_key_path,omitempty"`
	// SelfLoopback, when nil or true (the default), serves a request whose
	// destination is THIS visor's own PK from the local service in-process
	// (net.Pipe) instead of dialing out over dmsg back to self — which dmsg
	// does not loopback and which is 202-prone. Set false to exercise the
	// full self-dial transport path (testing self-reachability).
	SelfLoopback *bool `json:"self_loopback,omitempty"`
	// Alias is a friendly hostname label for THIS visor's own PK, so
	// "<alias>.dmsg" resolves to the local visor without hardcoding its
	// public key. Defaults to "skywire" when unset (→ "skywire.dmsg").
	Alias string `json:"alias,omitempty"`
	// SelfLoopbackAuthenticated, when nil or true (the default), makes a
	// self-loopback request (skywire.dmsg / <self-pk>.dmsg served in-process
	// via SelfDial) present THIS visor's own PK as the authenticated caller.
	// The local visor's PK is always on its own landing-page whitelist, so the
	// in-process self view renders the same authenticated endpoints (pprof,
	// /visor.log, …) a survey-whitelisted remote peer sees — local self-access
	// through one's own proxy is inherently authorized. Set false to render the
	// self-loopback landing page as an anonymous (unauthenticated) caller.
	SelfLoopbackAuthenticated *bool `json:"self_loopback_authenticated,omitempty"`
	// ForwardProxy, when true, makes the visor serve a CLEARNET HTTP forward-
	// proxy over dmsg on ForwardPort: a whitelisted peer (e.g. a browser
	// wasm-visor that cannot itself do TLS) sends an absolute-URL HTTP request
	// over dmsg and this visor fetches it from the clearnet and returns the
	// response. Default off. Access is restricted to the same whitelist that
	// gates the visor's other privileged dmsg surfaces (own PK + hypervisors +
	// survey/pty whitelist) — it is NOT an open relay. Egress prefers
	// UpstreamSOCKS when set (so the exit IP is the skysocks node, not this
	// visor); only if UpstreamSOCKS is empty does this visor connect directly
	// (its own IP becomes the exit). See docs/design/dmsg-forward-proxy.md.
	ForwardProxy bool `json:"forward_proxy,omitempty"`
	// ForwardPort is the dmsg port the forward-proxy listens on. Default 84.
	ForwardPort uint16 `json:"forward_port,omitempty"`
}

// BrowseOriginConfig enables the native "real-origin" browse proxy: a loopback
// HTTP reverse-proxy origin that serves mesh (dmsg) sites so the BROWSER does
// native subresource loading, cookies, redirects, WASM and streaming — skywire
// only proxies the transport over dmsg (see pkg/visor/meshproxy.go and
// pkg/wasmhv/browseui/RFC-real-origin-browser.md). Content flows through THIS
// visor's OWN transports; it is a local listener, never a shared/central relay.
//
// The browse iframe points at http://<vhost>.<base32pk><suffix>:<port>/, which
// the browser resolves to loopback (for .mesh.localhost) or to wherever the
// operator's DNS points (a hosted domain). This is the native counterpart of the
// wasm surface's Service-Worker browse origin.
type BrowseOriginConfig struct {
	// Enable must be true for the reverse-proxy origin to start.
	Enable bool `json:"enable"`
	// Mode selects how each mesh site gets its own isolated browser origin:
	//   "subdomain" (default) — ONE listener on Addr; each site is the origin
	//     "<vhost>.<base32pk><Suffix>" routed by Host header. Needs *.<Suffix> to
	//     resolve to loopback (*.mesh.localhost does in every target browser) or,
	//     for a hosted domain, real wildcard DNS.
	//   "port" — each site gets its OWN "127.0.0.1:<port>" origin from a small
	//     pool (PortBase..PortBase+PortSpan). No DNS/wildcard dependency at all;
	//     works anywhere. Weaker isolation than subdomain (cookies are domain-
	//     scoped, not port-scoped), so prefer subdomain unless *.localhost can't
	//     resolve in the target environment.
	Mode string `json:"mode,omitempty"`
	// Addr is the listen address for subdomain mode, and the "portal" listener
	// (GET /open?host=… → 302 to the per-site port) for port mode. Default
	// "127.0.0.1:8461". Loopback-only unless you front it with real TLS.
	Addr string `json:"addr,omitempty"`
	// Suffix is the subdomain-mode origin domain; must start with "." — default
	// ".mesh.localhost" (loopback, no public cert needed). Set to a wildcard
	// domain you control (e.g. ".haltingstate.net") or your own domain to serve
	// a hosted browse origin behind real TLS.
	Suffix string `json:"suffix,omitempty"`
	// TLSCert / TLSKey, when BOTH set, serve the browse origin over HTTPS with
	// this cert/key — a real cert for <Suffix>, or a locally-trusted one (e.g.
	// from mkcert) for local https parity with the hosted origin (same scheme,
	// real secure-context, real-domain cookie isolation). Empty = plain HTTP
	// (fine for *.mesh.localhost, which is a secure context without TLS).
	TLSCert string `json:"tls_cert,omitempty"`
	TLSKey  string `json:"tls_key,omitempty"`
	// PortBase / PortSpan bound the per-site loopback port pool used in "port"
	// mode (least-recently-used eviction when full). Defaults 8470 / 64.
	PortBase int `json:"port_base,omitempty"`
	PortSpan int `json:"port_span,omitempty"`
}

// DefaultWispPort is the virtual-loopback port the embedded Wisp server binds
// and page JS dials, matching `skywire cli wisp serve`'s default so the two
// are one address in two places rather than two conventions.
const DefaultWispPort = 6001

// WispConfig tunes the embedded Wisp server: a multiplexer that carries many
// TCP and UDP sockets for a page over one connection, which is how a
// browser-side Linux guest is given a network.
//
// It binds the page's virtual loopback rather than an HTTP port, and frames
// its session rather than upgrading it to a WebSocket. Both are forced: inside
// a tab websocket.Accept does not exist, and a service worker cannot intercept
// ws:// even if it did. So the page reaches this by dialing the vnet port
// directly.
//
// Streams leave through UpstreamSOCKS, which defaults to the visor's own
// skysocks-client — putting a guest's traffic on a route to an exit instead of
// through whatever central relay the page shipped with.
//
// The server runs on every browser-tab visor and never on a native one, where
// nothing can reach it: a browser there has no raw TCP, and `skywire cli wisp
// serve` is the WebSocket backend for it. This section only tunes it.
type WispConfig struct {
	// UpstreamSOCKS is the SOCKS5 proxy that carries the streams. Empty
	// means the local skysocks-client.
	UpstreamSOCKS string `json:"upstream_socks,omitempty"`
	// Buffer is the per-stream client -> server credit, in packets. Zero
	// means the package default.
	Buffer uint32 `json:"buffer,omitempty"`
}

// SkynetWebConfig enables the embedded `.skynet` resolving proxy — the
// skywire-routing counterpart to DmsgWebConfig. Browsers pointed at
// the SOCKS5 listener can load http://<pk>.skynet[:<port>] URLs,
// which the visor serves by dialing a route to the remote visor's
// skynet server and piping bytes through. Reuses the visor's own
// router, so no additional routing setup is needed.
//
// Ports default to non-conflicting values with DmsgWebConfig so both
// resolvers can run simultaneously on a single visor.
type SkynetWebConfig struct {
	// Enable must be true for the resolver to start.
	Enable bool `json:"enable"`
	// ProxyPort is the local SOCKS5 listener. Default 4446.
	ProxyPort uint `json:"proxy_port,omitempty"`
	// ProxyAddr is the host the SOCKS5 proxy binds to. Empty = loopback
	// ("127.0.0.1"). Set to "0.0.0.0" or a LAN IP to serve other devices on
	// the network (a `.skynet` gateway for a home router's LAN). Only bind a
	// non-loopback address on a trusted network.
	ProxyAddr string `json:"proxy_addr,omitempty"`
	// WebPort is the local HTTP bridge port. Default 8081.
	WebPort uint `json:"web_port,omitempty"`
	// DomainSuffix is the TLD treated as skynet addresses. Default ".skynet".
	DomainSuffix string `json:"domain_suffix,omitempty"`
	// UpstreamSOCKS forwards non-matching CONNECTs to this upstream.
	UpstreamSOCKS string `json:"upstream_socks,omitempty"`
	// UpstreamRules send chosen domains to another upstream (a second
	// skysocks-client, say) or "direct", ahead of UpstreamSOCKS. The longest
	// matching suffix wins.
	UpstreamRules []proxyroute.Rule `json:"upstream_rules,omitempty"`
	// RouteTimeout is the keepalive duration for routes created by the
	// resolving proxy. Routes idle longer than this are expired by GC.
	// Zero means use DefaultRouteKeepAlive (10 min). A very large value
	// (e.g. "8760h") effectively keeps routes alive until the visor stops.
	RouteTimeout Duration `json:"route_timeout,omitempty"`
	// TLSMITM enables on-the-fly TLS termination for browser
	// connections to <pk>.skynet on TLSPort, using a leaf cert minted
	// from a locally-installed CA at TLSCAPath/TLSCAKeyPath. Off by
	// default; when off the resolver behaves exactly as before.
	// See pkg/skynetca and docs/skynet-tls.md for the trust model.
	TLSMITM bool `json:"tls_mitm,omitempty"`
	// TLSPort is the destination port treated as TLS. Default 443.
	TLSPort uint16 `json:"tls_port,omitempty"`
	// TLSUpstreamPort is the destination port a MITM'd connection is sent
	// to once decrypted. Default 80, where visors serve HTTP.
	TLSUpstreamPort uint16 `json:"tls_upstream_port,omitempty"`
	// TLSCAPath / TLSCAKeyPath point to a CA generated by
	// `skywire cli resolver ca gen`. Both required when TLSMITM
	// is true. The visor logs and falls back to non-MITM mode if
	// either is missing or unreadable; it does not refuse to start.
	TLSCAPath    string `json:"tls_ca_path,omitempty"`
	TLSCAKeyPath string `json:"tls_ca_key_path,omitempty"`
	// SelfLoopback, when nil or true (the default), serves a request whose
	// destination is THIS visor's own PK from the local service in-process
	// (net.Pipe) instead of dialing a skynet route back to self. Set false
	// to exercise the full self-route path (valid for skynet, useful for
	// testing self-transports).
	SelfLoopback *bool `json:"self_loopback,omitempty"`
	// Alias is a friendly hostname label for THIS visor's own PK, so
	// "<alias>.skynet" resolves to the local visor without hardcoding its
	// public key. Defaults to "skywire" when unset (→ "skywire.skynet").
	Alias string `json:"alias,omitempty"`
	// SelfLoopbackAuthenticated, when nil or true (the default), makes a
	// self-loopback request (skywire.skynet / <self-pk>.skynet served
	// in-process via SelfDial) present THIS visor's own PK as the
	// authenticated caller, so the in-process self view renders the same
	// authenticated landing-page endpoints a survey-whitelisted remote peer
	// sees. Set false to render the self-loopback landing page anonymously.
	SelfLoopbackAuthenticated *bool `json:"self_loopback_authenticated,omitempty"`
}

// SkymailBridgeConfig configures the embedded SMTP-aware bridge that
// relays recipient envelopes of either shape —
// user@<host>.<base32-pk>.skynet or user@<base32-pk>.skynet — to a
// peer visor's exposed SMTP listener over the visor's existing
// dmsg session.
//
// Structurally parallel to DmsgWebConfig — runs inside the visor
// process, lifecycled via RPC (SetEmbeddedProxyEnabled("bridge", …)),
// no separate launcher app needed. Operators who don't run a full
// visor can use the standalone binary at cmd/smb instead.
type SkymailBridgeConfig struct {
	// Enable must be true for the bridge to start.
	Enable bool `json:"enable"`
	// Addr is the local TCP listener Postfix's transport_map relays
	// to (e.g. "127.0.0.1:1025"). Default "127.0.0.1:1025".
	Addr string `json:"addr,omitempty"`
	// Mode selects the RCPT TO rewrite rule. Both modes accept both
	// address shapes (host-prefixed and bare-PK); they differ only
	// in what mode b does with the host-prefixed shape.
	//
	//   "b" (default) — strip-when-prefixed: ".<pk><suffix>" is
	//                   stripped from host-prefixed envelopes before
	//                   forwarding (so the receiver's existing
	//                   virtual_alias chain handles delivery
	//                   natively); bare-PK envelopes are forwarded
	//                   verbatim. Strict superset of mode a.
	//   "a"           — verbatim: forward both shapes unchanged.
	//                   Receiver's Postfix must accept the full
	//                   ".<pk><suffix>" domain in every envelope.
	//
	// Either way, support for the bare-PK shape requires the
	// receiver's Postfix to know the bare-PK domain — via
	// mydestination or virtual_alias_domains.
	Mode string `json:"mode,omitempty"`
	// Suffix is the TLD the bridge treats as a skywire-routed
	// recipient. Defaults to ".skynet". Independent of the resolver's
	// DomainSuffix — operators may serve mail under a different TLD
	// than the resolver if they have reason to.
	Suffix string `json:"suffix,omitempty"`
	// HeloName is the EHLO/HELO greeting the bridge sends to the
	// peer's Postfix. Mostly cosmetic (appears in Received: trace
	// headers). Default "skymail-bridge.local".
	HeloName string `json:"helo_name,omitempty"`
	// RemotePort is the dmsg routing port to dial on the peer.
	// Default 25 (matching the SMTP convention). Receiver must
	// expose Postfix's smtpd on this port via
	// `skywire cli serve add 25 --to 127.0.0.1:25`.
	RemotePort uint16 `json:"remote_port,omitempty"`
}

// SkymailConfig configures the visor's own mailbox (pkg/skymail): mail
// to <anything>@<base32-pk>.skynet or .dmsg, received over SMTP on
// port 25 and kept in a Maildir. The section is optional: absent, the
// mailbox runs with the default limits. A visor whose port 25 is
// forwarded to Postfix (`serve add 25`) leaves it to Postfix.
type SkymailConfig struct {
	// Enable starts the mailbox.
	Enable bool `json:"enable"`
	// Dir is the Maildir root. Default: "mail" beside the local path
	// (outside it, because the wasm visor never persists local/).
	Dir string `json:"dir,omitempty"`
	// MaxMessageSize, MaxTotalSize (bytes, Inbox and Sent together) and
	// MaxAge bound what the mailbox keeps: 0 means the default (10 MiB,
	// 64 MiB, 7 days), a negative value no bound.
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
	// HypervisorAutoconnect gates the background dialing of a direct (stcpr/sudph)
	// transport to each configured hypervisor. A nil pointer means "on" (default),
	// so configs written before this field existed keep the prior always-on
	// behavior; set it to false to keep the hypervisor link on the dmsg relay only.
	HypervisorAutoconnect *bool `json:"hypervisor_autoconnect,omitempty"`
	// DmsgServerTransports keeps one automatic transport to each dmsg server
	// the visor holds a session with, when the server is also a visor. Nil is on.
	DmsgServerTransports *bool `json:"dmsg_server_transports,omitempty"`
	// TCPNotSentLowat caps the unsent bytes the kernel holds for each stcpr or
	// stcp transport (TCP_NOTSENT_LOWAT). Unset is 128 KiB, 0 is the kernel's
	// default. Linux and Android only; it applies to transports opened after it.
	TCPNotSentLowat       *int            `json:"tcp_notsent_lowat,omitempty"`
	TransportSetupPKs     []cipher.PubKey `json:"transport_setup"`
	UserTransportSetupPKs []cipher.PubKey `json:"user_transport_setup,omitempty"` // user-added keys, preserved across config refresh
	TPSetupSK             *cipher.SecKey  `json:"tps_sk,omitempty"`
	TPSDmsg               *TPSDmsgConfig  `json:"tps_dmsg,omitempty"`
	LogStore              *LogStore       `json:"log_store"`
	StcprPort             int             `json:"stcpr_port"`
	SudphPort             int             `json:"sudph_port"`
	// TransportPort, when non-zero, is the single port number the transport types
	// share: QUIC + sudph on <port>/udp and stcpr + WS on <port>/tcp, each socket
	// demultiplexed by protocol (see docs/design/transport-port-unification.md),
	// instead of binding a port each. 0 (default/omitted) keeps per-type binding.
	// Per-type ports remain an override: a type whose own port (stcpr_port /
	// sudph_port / quic_port) is non-zero breaks OUT onto that dedicated port even
	// when transport_port is set; left 0 it rides the shared port. Opt-in while the
	// unified-port path proves out.
	TransportPort int `json:"transport_port,omitempty"`
	// QUICPort optionally PINS the UDP port for the QUIC transport (#2607). QUIC
	// is on by default (like stcpr/sudph); 0 (default/omitted) binds an ephemeral
	// port — exactly as sudph_port does. Set a fixed port when a stable firewall
	// rule is wanted; the bound port is registered with the address resolver
	// either way, so a random port works and survives restarts.
	QUICPort int `json:"quic_port,omitempty"`
	// WTPort optionally PINS the UDP port for the WebTransport (WT) listener,
	// mirroring quic_port. WT is HTTP/3-over-QUIC, so it needs its OWN UDP socket
	// — it cannot share the unified transport_port with the raw-QUIC (squic)
	// transport (two QUIC listeners can't bind one UDP port). 0 (default/omitted)
	// binds an ephemeral port; the bound port + cert hash are registered with the
	// address resolver either way. Set a fixed port to forward it through a NAT.
	WTPort int `json:"wt_port,omitempty"`
	// WSTable statically pins WebSocket (WS) transport peers by PK → wss:// URL —
	// the WS analog of skywire-tcp's pk_table (STCP). It lets a visor DIAL a WS
	// transport to a configured peer with NO address-resolver lookup (e.g. a peer
	// on a LAN, or any visor whose wss endpoint you know), exactly as STCP pins
	// TCP peers. Entries learned at runtime (autoconnect / a browser hook) are
	// added on top; empty/omitted = no static WS peers.
	WSTable map[cipher.PubKey]string `json:"ws_table,omitempty"`
	// WTTable statically pins WebTransport (WT) peers by PK → {url, cert_hash} —
	// the WT analog of ws_table. WT has no CA, so the dialer pins the peer's
	// self-signed cert SHA-256 (cert_hash); url is the https:// endpoint. Lets a
	// visor DIAL a WT transport to a configured peer with no address-resolver
	// lookup. Runtime entries are added on top; empty/omitted = no static WT peers.
	WTTable map[cipher.PubKey]WTPeer `json:"wt_table,omitempty"`
	// QUICTable statically pins QUIC transport peers by PK → UDP address
	// ("host:port") — the QUIC analog of skywire-tcp's pk_table (and of ws_table /
	// wt_table). Lets a visor DIAL a QUIC transport to a configured peer with no
	// address-resolver lookup. Consulted before the AR; empty/omitted = AR-only.
	QUICTable map[cipher.PubKey]string `json:"quic_table,omitempty"`
	// ARTransportLimit controls address resolver registration for privacy.
	// Only its SIGN is meaningful — it is a static switch, not a counter:
	//   >= 0 (default): register with the address resolver
	//   <  0: never register with AR at all
	// A positive value does NOT deregister after N transports. That was
	// deliberately not implemented: a running visor must never drop its AR
	// registration on a transport count, because AR discoverability is what
	// lets peers dial it. Runtime load-shedding is a separate mechanism —
	// the public-visor service-discovery drain (PublicVisorConfig.MaxTransports).
	// When never-registered, the visor cannot receive new inbound transports
	// but can still initiate outbound connections.
	ARTransportLimit int `json:"ar_transport_limit,omitempty"`
	// NoDirectTransports, when true, stops the visor from CREATING direct
	// peer-to-peer transports (stcpr/sudph/stcp/squicr/swsr/swtr/webrtc) — whether
	// via autoconnect, the on-demand route-setup hook, `tp add`, or `--direct`.
	// DMSG (a relay through a dmsg server, not a direct link) is still created, so
	// the visor keeps a baseline path and can still reach peers over existing
	// transports/routes. Inbound transports peers dial to us are unaffected.
	NoDirectTransports bool `json:"no_direct_transports,omitempty"`
	// TransportCreateDeny is an advanced/testing per-type deny list of transport
	// types the visor must not create, INCLUDING dmsg (to force a pure-direct or
	// fully-offline visor). Applied on top of no_direct_transports. Legacy type
	// aliases (quic/ws/wt) are accepted. Empty/omitted denies nothing.
	TransportCreateDeny []string `json:"transport_create_deny,omitempty"`
	// NetworkWatchInterval is how often the visor checks its interface
	// addresses and route for a move to another network. Zero means 12s and
	// a negative value turns the check off.
	NetworkWatchInterval Duration `json:"network_watch_interval,omitempty"`
	// PublicIPCheckInterval is how often the visor asks the dmsg servers
	// for its public IP to notice a change the watcher cannot see. Zero
	// means 12m and a negative value turns the check off.
	PublicIPCheckInterval Duration `json:"public_ip_check_interval,omitempty"`
	// Network limits the interfaces and addresses the visor advertises to
	// peers. Nil advertises every non-virtual interface.
	Network *NetworkPolicy `json:"network,omitempty"`
}

// WTPeer is a statically-configured WebTransport peer (transport.wt_table): the
// peer's https:// WebTransport endpoint and the lowercase-hex SHA-256 of its
// self-signed cert, which the dialer pins (WT has no CA).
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
	// NoTransit, when true, makes this visor refuse to be an INTERMEDIATE hop
	// on anyone else's route. It still originates its own routes and still
	// accepts routes that END here, and it is unaffected by anything that does
	// not install a routing rule — dmsg-over-skynet relaying rides VStreamMux
	// at route ID 0 and is deliberately not a route, so a visor hosting a dmsg
	// server can carry that traffic while refusing transit.
	//
	// This is the ENFORCING half and needs nobody's cooperation. The route
	// finder is told separately so it stops proposing routes that would be
	// refused here; a stale or missing advertisement costs a failed setup and
	// a retry, never a transited visor.
	NoTransit bool `json:"no_transit,omitempty"`
	// CalculateRoutes enables local route calculation instead of using the route finder service.
	// When enabled, routes are calculated locally using cached TPD data.
	// Can be overridden at runtime with --use-rf flag.
	CalculateRoutes bool `json:"calculate_routes,omitempty"`
	// MuxRoutes is the number of parallel routes to establish per connection.
	// 0 or 1 = single route (default), >1 = route multiplexing across transports.
	// ParallelRouteSetup is the number of candidate route groups whose setup
	// DialRoutes races concurrently per attempt (first to complete its
	// handshake wins). 0 (unset) uses the built-in default (a small N); 1
	// forces the legacy strictly-sequential setup (clean rollback switch).
	// This is the steady-connection fix: it stops a run of dead candidates
	// from burning the dial ceiling and wedging an app in "starting".
	ParallelRouteSetup int `json:"parallel_route_setup,omitempty"`

	// ExcludeSameLanHops, when nil or true (the default), makes route
	// calculation drop candidate INTERMEDIATE hops that sit on this visor's own
	// local network — a peer reached over a private/RFC1918 endpoint, or (the
	// NAT-hairpin case) a peer reached at this visor's own public IP / its /24.
	// Routing a remote-destination path through a same-LAN peer adds a hop but
	// no path diversity (same first-mile link, NAT and failure domain) and
	// starves a mux of genuinely-diverse aux legs (the same-LAN peer wins on
	// latency and is re-picked every rotation). Same-LAN peers remain usable as
	// direct dial DESTINATIONS; only their use as intermediates is suppressed.
	// Set to false only for deliberate LAN-relay topologies. Pointer so an
	// absent field (older configs) defaults ON.
	ExcludeSameLanHops *bool `json:"exclude_same_lan_hops,omitempty"`
	// TransportPreference is the transport-type priority order, most-preferred
	// first. It decides both which existing transport a route rides when
	// several reach the same peer, and which type the visor tries to CREATE
	// first when a route needs a transport that isn't there yet — so the first
	// entry is the primary transport and the rest are the fallbacks, in order.
	// Valid values are the names in tptypes.Known() ("stcpr", "squicr",
	// "sudph", "stcp", "webrtc", "swsr", "swtr", "dmsg"; the pre-rename
	// "quic"/"ws"/"wt" are accepted too). If empty, the built-in default order
	// (stcpr > squicr > sudph > stcp > webrtc > swsr > swtr > dmsg) is used.
	// Types not listed here sort last. Settable at runtime, without a restart,
	// via PUT /api/visors/{pk}/router-settings.
	TransportPreference []string `json:"transport_preference,omitempty"`

	// RouteExcludeTransportTypes hard-EXCLUDES routes that traverse any of these
	// transport types, rather than merely deprioritizing them like
	// TransportPreference does. A route (in either direction) is dropped from the
	// candidate set if ANY of its hops rides an excluded type — so an excluded type
	// never enters the mux leg pool. Intended for types whose flakiness poisons the
	// mux (e.g. "webrtc": a stalled webrtc leg wedges the no-skip reorder frontier
	// and truncates downloads). Empty by default (nothing excluded), so it stays
	// opt-in — a visor that NEEDS a type (e.g. webrtc for a wasm/browser peer) simply
	// leaves it off its own list. Values use the same names as TransportPreference.
	RouteExcludeTransportTypes []string `json:"route_exclude_transport_types,omitempty"`

	// MuxFEC opts INTO forward error correction on mux route groups: repair
	// frames (K=8, R=2) are striped alongside data so a lost frame can be
	// rebuilt without a retransmit. OFF by default: the legs ride reliable
	// transports and SACK recovery already refills a gap, so the repair
	// traffic was a flat 25%+ wire overhead on every multi-leg group (measured
	// live: 5 MB of repair for 6 MB of payload on one leg). Both ends must
	// enable it for a group to negotiate it.
	MuxFEC bool `json:"mux_fec,omitempty"`

	// RouterSettings is the visor-wide router knob catalog: one map of
	// catalog-name to formatted value, holding only the knobs an operator has
	// explicitly SET (`skywire cli route settings k=v`). A knob absent from the
	// map runs the value the binary compiled with, so the file stays small and a
	// new release's changed default is picked up rather than pinned. Restored at
	// boot by init_router, which is what makes a sweep survive a restart — the
	// 17 router atomics used to reset.
	//
	// It is one map rather than a field per knob on purpose: the catalog grows
	// every time a constant becomes live, and a field per knob would mean a
	// config migration each time.
	RouterSettings map[string]string `json:"router_settings,omitempty"`

	// RouterAppSettings holds the same shape per APP name: the overrides
	// `route settings --app <name> k=v` installs for the route groups that app
	// owns, so a subject client and its paired reference keep their different
	// values across a restart.
	RouterAppSettings map[string]map[string]string `json:"router_app_settings,omitempty"`

	// EnableCascadeRouteSetup opts INTO the source-driven cascade route-setup
	// path (RSN signs, source injects the cascade down its own transports,
	// avoiding the RSN's dmsg dependency). It is OFF by default: the cascade
	// currently has a multihop data-plane bug (control plane succeeds on every
	// hop, but the set-up route does not carry traffic), so the legacy path —
	// where the setup node dials each hop directly over dmsg to install rules —
	// is the default until that is fixed. Flip this to true (or change the
	// default) once the cascade data plane is corrected.
	EnableCascadeRouteSetup bool `json:"enable_cascade_route_setup,omitempty"`

	// PolicyPerDial is an optional operator-supplied routing
	// policy. Accepts either:
	//   "preset:<name>"          — a curated policy embedded in the
	//                              binary, no file or compile needed
	//                              (e.g. "preset:spread-bw"); presets
	//                              live in pkg/router/policy/presets
	//   "@/path/to/policy.star"  — Starlark, file-backed, hot-reloaded
	//   "@/path/to/policy.wasm"  — WASM, file-backed, hot-reloaded
	//   "<inline script source>" — small inline Starlark policies
	//   "" / unset                — no policy, built-in defaults
	//
	// The visor picks the backend by file extension when the
	// value starts with "@" (`.wasm` → WASM, anything else →
	// Starlark). Inline values are always Starlark — compiled
	// WASM doesn't fit in a JSON string. Both backends produce
	// the same RouteSpec per dial and route through the same
	// router.DialHook.
	//
	// See docs/routing_policy_rfc.md for the Starlark DSL,
	// docs/examples/routing-policies/wasm/README.md for the
	// WASM ABI + trade-offs, and `skywire cli route policy
	// test/bench` for iteration tools.
	PolicyPerDial string `json:"policy_per_dial,omitempty"`

	// PolicyOnControlPorts opts the routing policy (PolicyPerDial / per-app)
	// BACK IN for control-plane destination ports (pty 22, dmsgctrl 7, setup
	// 36, hypervisor RPC 46, transport-setup 47/48, …). Default false: those
	// small noise-XK control channels bypass the policy and take a plain base
	// route, because a bandwidth-spreading policy (e.g. the adaptive default)
	// destabilizes their handshakes — the pty 32-leg-mux footgun. Set true
	// only with a policy purpose-built for control traffic.
	PolicyOnControlPorts bool `json:"policy_on_control_ports,omitempty"`
}

// PublicVisorConfig configures public visor behavior and service discovery registration.
type PublicVisorConfig struct {
	// RegistrationTimeout is how long to wait for an external STCPR connection
	// before deregistering from service discovery. This validates the visor is
	// actually reachable from the internet (has port forwarding configured).
	// Set to 0 to skip this check (stay registered regardless).
	// Default: 10m
	RegistrationTimeout Duration `json:"registration_timeout,omitempty"`

	// MaxTransports is the DISTINCT-PEER count at which a public visor
	// drain-pauses its service-discovery registration, resuming when the
	// count drops back below it. It counts unique remote visors, not raw
	// transports — several transport types to the same peer count as one.
	// Set to 0 to never drain based on peer count.
	// Default: PublicVisorMaxTransports (2048).
	MaxTransports int `json:"max_transports,omitempty"`
}

// Launcher configures the app
type Launcher struct {
	ServiceDisc     string `json:"service_discovery"`
	ServiceDiscDmsg string `json:"service_discovery_dmsg,omitempty"` // DMSG-HTTP URL for service discovery
	// Apps uses the appsList wrapper so on-disk JSON renders each
	// AppConfig's Args as a single shell-like string (much easier
	// to hand-edit than the array form). Old configs with array-
	// form args still load. Behaviorally this is a []appserver.AppConfig
	// — readers that take the Apps field unchanged still work.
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

// ProxyExitPinDropOnce removes appName's --srv once per config and returns the
// key it removed. Browser visors persisted the exit they chose (#4415) and later
// boots treated it as a pin (#4931). Their default is a random live exit.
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

// UpdateHypervisors persists the visor's configured hypervisor PKs so a runtime
// add/remove survives a restart. Same lock+flush shape as UpdateMinHops /
// UpdatePersistentTransports. A no-op flush on a non-file-backed config (STDIN /
// in-memory) returns its error to the caller, which may ignore it (the runtime
// connection change still took effect).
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

// mergePubKeys returns the union of the given public key slices, preserving
// the order of the first slice and appending any unique keys from the second.
// nil slices are handled transparently.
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

/*
// V100Name is the semantic version string for v1.0.0.
const V100Name = "v1.0.0"

// V101Name is the semantic version string for v1.0.1.
const V101Name = "v1.0.1"

// V110Name is the semantic version string for v1.1.0.
// Added MinHops field to V1Routing section of config
// Removed public_trusted_visor field from root section
// Removed trusted_visors field from transport section
// Added is_public field to root section
// Added public_autoconnect field to transport section
// Added transport_setup_nodes field to transport section
// Removed authorization_file field from dmsgpty section
// Default urls are changed to newer shortened ones
// Added stun_servers field to the config
// Added persistent_transports field to the config
// Changed proxy_discovery_addr field to service_discovery
// Changed V1AppDisc struct to V1ServiceDisc
// Changed stcp field to skywire-tcp
// Changed local_address field to listening_address
// Changed port field in dmsgpty to dmsg_port
// Added dmsghttp_path field to the config
const V110Name = "v1.1.0"

// V111Name is the semantic version string for v1.1.1.
// Added support for dmsghttp
// Added servers field in dmsg for dmsghttp
const V111Name = "v1.1.1"

// V1Name is the semantic version string for the most recent version of V1.
const V1Name = V111Name

//(0pcom)
//Version the config using the version of the program.
//Remove previous version parsing compatibility - visor no longer updates it's own config
// Config will be updated on new version via script provided with the installation
*/

// AppSettingsEntry is one app's persisted live knobs: the numeric payloads and
// the list ones, exactly as pkg/skysocks/skysettings encodes them. The config
// carries them without knowing what any of them mean — a knob added to the
// client needs no change here.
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

// HostBridgeConfig is the host bridge a browser visor uses for the sockets
// of its host, kept so the visor reconnects to it at boot. See
// pkg/hostbridge and `skywire cli visor hostbridge`.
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
