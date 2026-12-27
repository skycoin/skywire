// Package autoconfigcmd pkg/skywireconfig/autoconfigcmd/autoconfigcmd.go c3-vis-core
// autoconfig` as a freestanding factory. The CLI binary in
// cmd/skywire/commands wires the returned command into the root
// hierarchy and attaches its RunE; external consumers — TinyGo/Go
// WASM, doc generators, the apt-repo install-page form — call New()
// to introspect the flag set and render help text without dragging
// in the visor's transitive package graph.
//
// Why a factory: cobra.Command and its flag bindings hold mutable
// state (flag values, parse results, Changed bits). A fresh command
// per call means multiple consumers can coexist without trampling
// each other's state. The flag *values* are returned alongside the
// command so the caller can both register a custom Run (for the
// CLI binary) and read the parsed values (for the .conf edit
// computation).
//
// Why expose env-var metadata: each autoconfig flag corresponds to
// a SKYENV variable in /etc/skywire.conf. Encoding that mapping in
// the same place as the flag definition keeps the two from drifting
// apart, and lets WASM consumers render a form that shows operators
// exactly which line they're toggling.
//
// Parity with `skywire cli config gen`: the autoconfig surface is
// designed to be a strict superset over the SKYENV-reading subset
// of `cli config gen` flags. Every variable config gen looks up via
// scriptExec*("${VAR…}") in cmd/skywire-cli/commands/config/gen.go
// has an autoconfig flag whose effect on skywire.conf produces the
// same downstream behavior. The non-SKYENV flags (--stdout, --regen,
// the per-service generators --sn/--dmsgdisc/etc., the OS selector
// --os) are intentionally NOT exposed — they have no persistence
// surface so autoconfig has nothing to do with them.
package autoconfigcmd

import (
	"maps"

	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/skyenv"
)

// EnvFormat describes how a flag's runtime value is rendered into
// its /etc/skywire.conf line.
type EnvFormat string

const (
	// EnvFormatBool emits `KEY=true` or `KEY=false`.
	EnvFormatBool EnvFormat = "bool"
	// EnvFormatString emits `KEY='value'` with single-quote wrap.
	EnvFormatString EnvFormat = "string"
	// EnvFormatInt emits `KEY=N`. Zero values are skipped at the
	// edit-collection layer (matches the "0 = leave unchanged"
	// semantic in the autoconfig --help text for port flags).
	EnvFormatInt EnvFormat = "int"
	// EnvFormatBashArray emits `KEY=('a' 'b' …)` from a
	// comma-separated input — the shape HYPERVISORPKS,
	// DMSGPTYPKS, and similar array-typed env vars use.
	EnvFormatBashArray EnvFormat = "bashArray"
)

// EnvMapping ties a CLI flag to the SKYENV variable it writes when
// the operator passes the flag.
type EnvMapping struct {
	// Key is the SKYENV variable name (e.g. "ISHYPERVISOR").
	Key string
	// Format is the wire encoding for KEY=… in /etc/skywire.conf.
	Format EnvFormat
	// Negate inverts the emit for bool flags. A negation flag like
	// --no-ishv has Negate=true so passing it (which sets the
	// bool to true) writes ISHYPERVISOR=false to the .conf file.
	Negate bool
	// Default is the effective default the visor's `cli config gen`
	// uses when the SKYENV variable is unset/commented. Empty when
	// the underlying default is "" (no useful hint to show). This
	// field exists so the WASM install-page can display the actual
	// default as a placeholder hint — operators see "default:
	// 127.0.0.1:8001" rather than the misleading "(unset)" the
	// flag's own DefValue reports (which is "" because autoconfig
	// itself defaults every flag to empty, deferring to skywire.conf
	// / config-gen for the real default).
	//
	// Source of truth: the `:-` fallbacks in
	// cmd/skywire-cli/commands/config/gen.go's scriptExec* calls,
	// plus the skyenv constants those calls reference for the
	// string-typed defaults. Keep in sync — if config-gen's
	// defaults change, update this table too.
	Default string
	// Note is operator-facing guidance that does not fit the flag's
	// own one-line description because it is about how this variable
	// interacts with ANOTHER one: a dependency ("pin TRANSPORTPORT
	// when you turn this on") or a conflict ("this and DMSGSERVERCONF
	// are mutually exclusive"). The install-page form renders it
	// beside the field; the CLI does not print it, since --help
	// already shows every flag at once and the cross-references read
	// as noise there.
	//
	// Empty for the vast majority of variables, which stand alone.
	Note string
}

// Values holds the destination addresses for every flag binding
// installed by New. Callers pass a Values they own (typically a
// package-level var in cmd/skywire/commands/autoconfig.go) so that
// post-parse reads stay simple field access — no double-indirection.
//
// Field groupings mirror the help-output sections in the
// `skywire cli config gen --all` output so that operators familiar
// with config gen find each autoconfig flag in roughly the same
// neighborhood.
type Values struct {
	// --- Display-only ---
	Verbose bool

	// --- Hypervisor / identity ---
	Hvpks        string
	WSPeers      string // WSPEERS: <pk>@<ws(s)://…> peers held as WebSocket transports
	Ishv         bool
	NoIshv       bool
	HvDeskAddr   string // HVDESKADDR
	PkEndpoint   bool   // ENABLEPKENDPOINT
	NoPkEndpoint bool
	HvAuth       bool // HVAUTH
	NoHvAuth     bool
	HvAddr       string // HVHTTPADDR
	SecretKey    string // SK — security-sensitive; see flag description
	Version      string // VERSION — testing override

	// --- Visor public/private + autoconnect ---
	RewardAddr     string
	AlertEmail     string // ALERTEMAIL
	Public         bool
	NoPublic       bool
	PublicIP       bool // DISPLAYNODEIP
	DisablePubAuto bool

	// --- Service discovery / deployment ---
	URL         string // SVCCONFADDR (services conf URL — accepts comma-list)
	SvcConf     string // SVCCONF (fallback service-configuration file)
	MinSess     int    // MINDMSGSESS
	StunServers string // STUNSERVERS (comma-separated)
	DmsgServers string // DMSGSERVERS (comma-separated pk@ip:port, the only servers used)

	// --- Public-visor transport limit ---
	MaxTransports int // MAXTRANSPORTS (pause service-discovery registration at this DISTINCT-PEER count)

	// --- Transport ports ---
	StcprPort      int
	SudphPort      int
	TransportPort  int
	LanDmsgPort    int
	LanDmsgPublic  string
	DmsgServerConf string
	// DmsgServer runs a dmsg server inside the visor on the visor's OWN key,
	// sharing its transport port — writes DMSGSERVER. NoDmsgServer turns it
	// back off, the way every other boolean here is unset.
	DmsgServer   bool
	NoDmsgServer bool
	// DmsgServerPublic is the address that server advertises — writes
	// DMSGSERVERPUBLIC.
	DmsgServerPublic string

	// DmsgServerWSTLS is where that server self-terminates TLS for its wss
	// front (":443") instead of leaving it to a reverse proxy on the host —
	// writes DMSGSERVERWSTLS. Which is right differs per host: some already
	// run Caddy on :443, and on the rest the standalone dmsg server WAS the
	// terminator, so folding it left the advertised wss front with nothing
	// listening behind it.
	DmsgServerWSTLS string

	// Deployment runs a whole deployment in the visor, reached at this public
	// host[:port] — writes DEPLOYMENT. DeploymentRedis is its redis — writes
	// DEPLOYMENTREDIS. DeploymentWSSSuffix names its dmsg server's wss front —
	// writes DEPLOYMENTWSSSUFFIX.
	Deployment          string
	DeploymentRedis     string
	DeploymentWSSSuffix string
	// Skydeploy is the services-config the visor uses in place of prod's,
	// for a visor that joins a private deployment — writes SKYDEPLOY.
	Skydeploy string

	// DmsgRelayAddr is a loopback host:port for the local dmsg relay acceptor —
	// writes DMSGRELAYADDR. The unix socket is served by default and needs no
	// config, but it carries the VISOR's uid at 0600, so a service running as a
	// different user cannot open it. A loopback acceptor has no such problem;
	// its gate is DmsgRelayKeys instead of file permissions.
	DmsgRelayAddr string
	// DmsgRelayKeys are the public keys allowed to attach, comma-separated —
	// writes DMSGRELAYKEYS. Required with DmsgRelayAddr.
	DmsgRelayKeys string
	// NoDmsgRelay turns the acceptor off entirely — writes NODMSGRELAY.
	NoDmsgRelay bool

	// --- Privacy / routing knobs ---
	MinHops            int  // MINHOPS (>=2 forces multihop for sender privacy)
	ARTransportLimit   int  // ARTRANSPORTLIMIT (address-resolver registration policy)
	NoDirectTransports bool // NODIRECTTRANSPORTS (never create direct p2p transports)
	PtyRPCExec         bool // PTYRPCEXEC (allow visor-RPC-initiated dmsgpty exec)

	// --- Whitelists ---
	DmsgptyPks     string
	SurveyPks      string // SURVEYPKS
	RouteSetupPKs  string // ROUTESETUPPKS
	TransportSetup string // TPSETUPPKS

	// --- Route calculation ---
	CalculateRoutes bool // CALCULATEROUTES
	FlightRecorder  bool // FLIGHTRECORDER
	MuxFEC          bool // MUXFEC
	HvUIDisable     bool // HVUIDISABLE

	// --- Memory and autoconnect limits ---
	MemoryLimit        string // MEMORYLIMIT
	PolicyPerDial      string // POLICYPERDIAL
	AutoconnMaxTotal   int    // AUTOCONNMAXTOTAL
	AutoconnSiteLinks  int    // AUTOCONNSITELINKS
	AutoconnMaxPerType string // AUTOCONNMAXPERTYPE

	// --- VPN server feature ---
	VpnServer           bool
	NoVpnServer         bool
	VpnRouter           bool   // VPNROUTER
	VpnRouterLanIfc     string // VPNROUTERLANIFC
	VpnRouterSubnet     string // VPNROUTERSUBNET
	VpnRouterWifi       bool   // VPNROUTERWIFI
	VpnRouterSSID       string // VPNROUTERSSID
	VpnRouterPassphrase string // VPNROUTERPASSPHRASE
	VpnRouterBand       string // VPNROUTERBAND
	VpnRouterChannel    int    // VPNROUTERCHANNEL
	VpnRouterCountry    string // VPNROUTERCOUNTRY
	VpnRouterOpenWiFi   bool   // VPNROUTEROPEN
	VpnRouterMeshGW     bool   // VPNROUTERMESHGW
	VpnRouterMeshGWCIDR string // VPNROUTERMESHGWCIDR
	VpnRouterMeshTLS    bool   // VPNROUTERMESHTLS
	VpnKillSw           string // VPNKS
	AddVpn              string // ADDVPNPK
	VpnWl               string // VPNSERVERWL (comma-separated)
	VpnSecure           string // VPNSEVERSECURE (sic — typo retained for compat with config gen's env-var name)
	VpnNetIfc           string // VPNSEVERNETIFC (sic — same)

	// --- Proxy feature ---
	ProxyServer   bool
	NoProxyServer bool
	ProxyClientPK string // PROXYCLIENTPK
	StartProxyCli bool   // STARTPROXYCLIENT
	ProxyWl       string // PROXYSERVERWL (comma-separated)

	// --- SOCKS5 web bridges ---
	Dmsgweb           bool
	NoDmsgweb         bool
	Skynetweb         bool
	NoSkynetweb       bool
	DmsgwebUpstream   string // DMSGWEBUPSTREAM
	SkynetwebUpstream string // SKYNETWEBUPSTREAM
	DmsgwebAddr       string // DMSGWEBADDR
	// DmsgwebSK runs the embedded resolver under this secret key instead of the
	// visor's — writes DMSGWEBSK. For a key the deployment already knows and
	// cannot rotate, such as a survey whitelist.
	DmsgwebSK     string // DMSGWEBSK
	SkynetwebAddr string // SKYNETWEBADDR
	// Resolvers (RESOLVERS) declares ADDITIONAL resolving proxies beyond
	// the DMSGWEB/SKYNETWEB pair, one comma-separated spec each. See the
	// flag's help text for the spec grammar.
	Resolvers string

	// --- Embedded Wisp server ---
	//
	// The backend a browser-side Linux guest asks to open its connections.
	// Every browser-tab visor runs it and no native one does, so there is
	// nothing to turn on; only its egress is a setting. It lives in the conf
	// because a wasm visor regenerates its config on every load, so a
	// hand-edited wisp section does not survive.
	WispSOCKS string // WISPSOCKS

	// --- Skychat ---
	Skychat         bool
	NoSkychat       bool
	ChatAddr        string // SKYCHATADDR
	ChatPortless    bool   // SKYCHATPORTLESS — no TCP port, hypervisor-only
	NoChatPortless  bool
	ServeChatPair   bool // SKYCHATPAIR — default true in config gen
	NoServeChatPair bool

	// --- Skymail bridge (SMTP↔skywire) ---
	SkymailBridge   bool // SKYMAILBRIDGE
	NoSkymailBridge bool

	// --- Skycoin daemon (legacy + multi-instance) ---
	Skycoind          bool
	NoSkycoind        bool
	SkycoindFiber     string // SKYCOIND_FIBER_TOML
	SkycoindAPI       string // SKYCOIND_API_SETS
	SkycoindUser      string // SKYCOIND_USER
	SkycoindInstances string // SKYCOIND_INSTANCES (comma-separated)
	SkycoindFlags     string // SKYCOIND_FLAGS

	// --- Skycoin web wallet ---
	Skycoinweb         bool
	NoSkycoinweb       bool
	SkycoinwebAddr     string // SKYCOINWEBADDR
	SkycoinwebNodes    string // SKYCOINWEBNODES (comma-separated)
	SkycoinwebWallet   string // SKYCOINWEBWALLET
	SkycoinwebElectrum string // SKYCOINWEBELECTRUM
	SkycoinwebUser     string // SKYCOINWEBUSER

	// --- Visor runtime ---
	BinPath         string // BINPATH
	LogLevel        string // LOGLVL
	ShutdownTimeout string // SHUTDOWNTIMEOUT
	RegTimeout      string // REGTIMEOUT

	// --- Runtime behavior (NOT written to skywire.conf) ---
	// NoRestart generates/writes the config but skips the
	// systemctl restart of skywire.service at the end. This is the
	// pty-safe update path: when the operator is connected over the
	// visor's own dmsgpty, restarting skywire.service kills that pty
	// session (and any in-flight apt/autoconfig process with it). With
	// --no-restart the config is applied without the restart; the
	// operator then triggers the restart out-of-band as the LAST step
	// via `systemctl start --no-block skywire-autoconfig.service`,
	// which runs decoupled from the session.
	NoRestart bool
}

// New returns a freshly-constructed autoconfig cobra command with
// flag bindings pointed at v's fields. The command has no RunE /
// Run — callers (the CLI binary) attach their own; WASM consumers
// only need cmd.UsageString() and cmd.Flags() and don't run it at
// all.
//
// v must outlive the returned command. Passing nil triggers a
// panic at flag-registration time (cobra's BoolVar et al. require
// a non-nil destination).
func New(v *Values) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "autoconfig",
		Short: "Automatic visor configuration",
		Long:  longDesc,
	}

	// Flag descriptions mirror `skywire cli config gen`'s equivalent
	// flag where one exists, so the autoconfig surface and the
	// config-gen surface stay in sync. Operators (and the WASM-
	// rendered install-page form) see what the flag actually DOES,
	// not just which env var it writes.

	// --- Display ---
	cmd.Flags().BoolVarP(&v.Verbose, "verbose", "v", false, "show reward address, support links, and other details")

	// --- Hypervisor / identity ---
	cmd.Flags().StringVar(&v.Hvpks, "hvpks", "", "comma-separated remote hypervisor PKs to dial — writes HYPERVISORPKS in skywire.conf")
	cmd.Flags().StringVar(&v.WSPeers, "ws-peer", "", "peers held as WebSocket transports, <pk>@<ws(s)://host[:port]/path>, comma-separated — writes WSPEERS in skywire.conf")
	cmd.Flags().BoolVar(&v.Ishv, "ishv", false, "enable local hypervisor — writes ISHYPERVISOR=true in skywire.conf")
	cmd.Flags().BoolVar(&v.NoIshv, "no-ishv", false, "disable local hypervisor — writes ISHYPERVISOR=false in skywire.conf")
	cmd.Flags().StringVar(&v.HvDeskAddr, "hvdeskaddr", "", "hypervisor desk address (host:port): where the wasm-visor hypervisor UI is served, beside the dashboard — writes HVDESKADDR in skywire.conf")
	cmd.Flags().BoolVar(&v.PkEndpoint, "pk-endpoint", false, "expose unauthenticated GET /api/pk on the hypervisor — writes ENABLEPKENDPOINT=true in skywire.conf (skybian / Arch-ARM image builds set this)")
	cmd.Flags().BoolVar(&v.NoPkEndpoint, "no-pk-endpoint", false, "do not expose GET /api/pk — writes ENABLEPKENDPOINT=false in skywire.conf")
	cmd.Flags().BoolVar(&v.HvAuth, "hv-auth", false, "require a password on the hypervisor UI — writes HVAUTH=true in skywire.conf")
	cmd.Flags().BoolVar(&v.NoHvAuth, "no-hv-auth", false, "serve the hypervisor UI with no password gate — writes HVAUTH=false in skywire.conf")
	cmd.Flags().StringVar(&v.HvAddr, "hvaddr", "", "hypervisor HTTP address (host:port) — writes HVHTTPADDR in skywire.conf")
	cmd.Flags().StringVar(&v.SecretKey, "sk", "", "pin visor secret key (64-hex) — writes SK in skywire.conf. SECURITY: appears in shell history; prefer letting the visor generate its own SK on first boot.")
	cmd.Flags().StringVar(&v.Version, "version", "", "custom version override for testing — writes VERSION in skywire.conf")

	// --- Visor public/private + autoconnect ---
	cmd.Flags().StringVar(&v.RewardAddr, "rewardaddr", "", "reward account xpub (BIP44, account level) — writes REWARDSKYADDR in skywire.conf")
	cmd.Flags().StringVar(&v.AlertEmail, "alert-email", "", "email address(es), comma separated, to alert when a watched visor goes offline — writes ALERTEMAIL in skywire.conf")
	cmd.Flags().BoolVar(&v.Public, "public", false, "publicize visor in service discovery — writes VISORISPUBLIC=true in skywire.conf")
	cmd.Flags().BoolVar(&v.NoPublic, "no-public", false, "unpublish visor from service discovery — writes VISORISPUBLIC=false in skywire.conf")
	cmd.Flags().BoolVar(&v.PublicIP, "publicip", false, "display visor IP in service discovery — writes DISPLAYNODEIP=true in skywire.conf")
	cmd.Flags().BoolVar(&v.DisablePubAuto, "disable-public-autoconn", false, "disable autoconnect to public visors — writes DISABLEPUBLICAUTOCONN=true in skywire.conf")

	// --- Service discovery / deployment ---
	cmd.Flags().StringVar(&v.URL, "url", "", "services-config URL(s), comma-separated — writes SVCCONFADDR in skywire.conf")
	cmd.Flags().StringVar(&v.SvcConf, "svcconf", "", "fallback service-configuration file path — writes SVCCONF in skywire.conf")
	cmd.Flags().IntVar(&v.MinSess, "minsess", 0, "number of dmsg servers to connect to (0 = unlimited; leave unset to keep default 2) — writes MINDMSGSESS in skywire.conf")
	cmd.Flags().IntVar(&v.MaxTransports, "maxtransports", 0, "public visor peer limit — pause service-discovery registration once this many DISTINCT PEERS are connected, resuming when it drops (0 = leave unset; default 2048) — writes MAXTRANSPORTS in skywire.conf")
	cmd.Flags().StringVar(&v.StunServers, "stun", "", "STUN servers, comma-separated — writes STUNSERVERS in skywire.conf")
	cmd.Flags().StringVar(&v.DmsgServers, "dmsg-servers", "", "use only these dmsg servers, comma-separated <pk>@<ip:port> — writes DMSGSERVERS in skywire.conf")

	// --- Transport ports ---
	cmd.Flags().IntVar(&v.StcprPort, "stcpr", 0, "stcp transport listening port (0 = leave unchanged, random at runtime) — writes STCPRPORT in skywire.conf")
	cmd.Flags().IntVar(&v.SudphPort, "sudph", 0, "sudp transport listening port (0 = leave unchanged, random at runtime) — writes SUDPHPORT in skywire.conf")
	cmd.Flags().IntVar(&v.TransportPort, "transport-port", 0, "ONE shared master port for ALL transport types — stcpr+WS on <port>/tcp, sudph+quic+wt+webrtc on <port>/udp, and the in-visor dmsg server when --dmsg-server is on, so pin it to a forwarded port in that case (0 = per-type ports) — writes TRANSPORTPORT in skywire.conf")
	cmd.Flags().IntVar(&v.MinHops, "min-hops", 1, "minimum hops per route (1 allows a direct route, 2 puts one visor in between, 0 turns routing off), writes MINHOPS in skywire.conf")
	cmd.Flags().IntVar(&v.ARTransportLimit, "ar-transport-limit", 0, "address-resolver registration: >=0 = register (default), <0 = never register (inbound-invisible). Only the sign is used; a positive value does NOT deregister after N transports — writes ARTRANSPORTLIMIT in skywire.conf")
	cmd.Flags().BoolVar(&v.NoDirectTransports, "no-direct-transports", false, "never create direct p2p transports; dmsg relay still allowed — writes NODIRECTTRANSPORTS=true in skywire.conf")
	cmd.Flags().BoolVar(&v.PtyRPCExec, "pty-rpc-exec", false, "allow visor-RPC-initiated dmsgpty exec (control/jump node opt-in; off closes a local privilege-escalation vector) — writes PTYRPCEXEC=true in skywire.conf")
	cmd.Flags().IntVar(&v.LanDmsgPort, "lan-dmsg-port", 0, "LAN dmsg-server listening port (0 = leave unchanged) — writes LANDMSGPORT in skywire.conf")
	cmd.Flags().StringVar(&v.LanDmsgPublic, "lan-dmsg-public", "", "public host:port for the LAN dmsg-server entry in dmsg discovery — writes LANDMSGPUBLIC in skywire.conf")
	cmd.Flags().StringVar(&v.DmsgServerConf, "dmsg-server-conf", "", "run a STANDALONE dmsg-server config file inside the visor instead of a separate unit — that server keeps its OWN key, ports and wss domain, so the host publishes two discovery entries. Takes precedence over --dmsg-server — writes DMSGSERVERCONF in skywire.conf")
	cmd.Flags().BoolVar(&v.DmsgServer, "dmsg-server", false, "run a dmsg server inside the visor on the VISOR's OWN key, sharing --transport-port (one identity, one discovery entry, one forwarded port). Pin --transport-port to a port reachable from outside. Ignored when --dmsg-server-conf is set — writes DMSGSERVER in skywire.conf")
	cmd.Flags().BoolVar(&v.NoDmsgServer, "no-dmsg-server", false, "stop running a dmsg server inside the visor — writes DMSGSERVER=false in skywire.conf")
	cmd.Flags().StringVar(&v.Deployment, "deployment", "", "run a whole deployment in this visor and use it instead of prod. Takes the public host[:port] of its dmsg server (port 8080 by default); the address resolver takes UDP port+13 — writes DEPLOYMENT in skywire.conf")
	cmd.Flags().StringVar(&v.DeploymentRedis, "deployment-redis", "", "redis URL or socket path for the deployment; empty keeps its entries in memory — writes DEPLOYMENTREDIS in skywire.conf")
	cmd.Flags().StringVar(&v.DeploymentWSSSuffix, "deployment-wss-suffix", "", "domain suffix of the deployment dmsg server's wss front, wss://<pk label>.<suffix>/dmsg, for browser visors — writes DEPLOYMENTWSSSUFFIX in skywire.conf")
	cmd.Flags().StringVar(&v.Skydeploy, "skydeploy", "", "services-config file of a private deployment to join, used in place of prod's; autoconfig sets it on the skywire unit — writes SKYDEPLOY in skywire.conf")
	cmd.Flags().StringVar(&v.DmsgServerPublic, "dmsg-server-public", "", "host:port the in-visor dmsg server advertises; empty advertises whatever its listener resolves to, which is only right on a LAN — writes DMSGSERVERPUBLIC in skywire.conf")
	cmd.Flags().StringVar(&v.DmsgServerWSTLS, "dmsg-server-ws-tls", "", "address (\":443\") where the in-visor dmsg server self-terminates TLS for its wss front via Let's Encrypt; empty leaves TLS to a reverse proxy on this host — writes DMSGSERVERWSTLS in skywire.conf")
	cmd.Flags().StringVar(&v.DmsgRelayAddr, "dmsg-relay-addr", "", "loopback host:port for the local dmsg relay acceptor, for services that run as a different user than the visor and so cannot open its 0600 unix socket. Requires --dmsg-relay-keys — writes DMSGRELAYADDR in skywire.conf")
	cmd.Flags().StringVar(&v.DmsgRelayKeys, "dmsg-relay-keys", "", "public keys allowed to attach to the dmsg relay, comma-separated. Required with --dmsg-relay-addr: a TCP acceptor has no filesystem gate — writes DMSGRELAYKEYS in skywire.conf")
	cmd.Flags().BoolVar(&v.NoDmsgRelay, "no-dmsg-relay", false, "do not serve the local dmsg relay acceptor at all (served by default) — writes NODMSGRELAY in skywire.conf")

	// --- Whitelists ---
	cmd.Flags().StringVar(&v.DmsgptyPks, "dmsgpty-pks", "", "additional dmsgpty-whitelist PKs (hypervisor PKs are already implicit) — writes DMSGPTYPKS in skywire.conf")
	cmd.Flags().StringVar(&v.SurveyPks, "survey", "", "survey whitelist PKs, comma-separated — writes SURVEYPKS in skywire.conf")
	cmd.Flags().StringVar(&v.RouteSetupPKs, "routesetup", "", "route setup node PKs, comma-separated — writes ROUTESETUPPKS in skywire.conf")
	cmd.Flags().StringVar(&v.TransportSetup, "tpsetup", "", "transport setup node PKs, comma-separated — writes TPSETUPPKS in skywire.conf")

	// --- Route calculation ---
	cmd.Flags().BoolVar(&v.CalculateRoutes, "calculate-routes", false, "enable local route calculation — writes CALCULATEROUTES=true in skywire.conf")
	cmd.Flags().BoolVar(&v.FlightRecorder, "flight-recorder", false, "keep a rolling execution trace — writes FLIGHTRECORDER=true in skywire.conf")
	cmd.Flags().BoolVar(&v.MuxFEC, "mux-fec", false, "forward error correction on mux routes — writes MUXFEC=true in skywire.conf")
	cmd.Flags().BoolVar(&v.HvUIDisable, "hv-ui-disable", false, "run the hypervisor without its web UI — writes HVUIDISABLE=true in skywire.conf")

	// --- Memory and autoconnect limits ---
	cmd.Flags().StringVar(&v.PolicyPerDial, "policy", "", "routing policy for each dial, none, preset:<name> or @<file>, writes POLICYPERDIAL in skywire.conf")
	cmd.Flags().StringVar(&v.MemoryLimit, "memory-limit", "", "Go memory limit of the visor, none, auto or a size like 256MiB — writes MEMORYLIMIT in skywire.conf")
	cmd.Flags().IntVar(&v.AutoconnMaxTotal, "autoconn-max-total", 0, "cap on transports autoconnect dials of all types, 0 for no cap — writes AUTOCONNMAXTOTAL in skywire.conf")
	cmd.Flags().IntVar(&v.AutoconnSiteLinks, "autoconn-site-links", 2, "transports autoconnect keeps between two sites, 0 for no limit — writes AUTOCONNSITELINKS in skywire.conf")
	cmd.Flags().StringVar(&v.AutoconnMaxPerType, "autoconn-max-per-type", "", "cap on transports autoconnect dials per type, like sudph=40,webrtc=10 — writes AUTOCONNMAXPERTYPE in skywire.conf")

	// --- VPN server ---
	cmd.Flags().BoolVar(&v.VpnServer, "vpnserver", false, "autostart vpn-server — writes VPNSERVER=true in skywire.conf")
	cmd.Flags().BoolVar(&v.NoVpnServer, "no-vpnserver", false, "do not autostart vpn-server — writes VPNSERVER=false in skywire.conf")
	cmd.Flags().BoolVar(&v.VpnRouter, "vpnrouter", false, "autostart the vpn-router LAN/WiFi gateway — writes VPNROUTER=true in skywire.conf")
	cmd.Flags().StringVar(&v.VpnRouterLanIfc, "vpnrouter-lan-ifc", "", "downstream LAN/WiFi interface the vpn-router serves — writes VPNROUTERLANIFC in skywire.conf")
	cmd.Flags().StringVar(&v.VpnRouterSubnet, "vpnrouter-subnet", "", "vpn-router gateway+subnet <gateway-ip>/<prefix> — writes VPNROUTERSUBNET in skywire.conf")
	cmd.Flags().BoolVar(&v.VpnRouterWifi, "vpnrouter-wifi", false, "vpn-router WiFi-out (run hostapd on the downstream interface) — writes VPNROUTERWIFI=true in skywire.conf")
	cmd.Flags().StringVar(&v.VpnRouterSSID, "vpnrouter-ssid", "", "vpn-router WiFi SSID — writes VPNROUTERSSID in skywire.conf")
	cmd.Flags().StringVar(&v.VpnRouterPassphrase, "vpnrouter-passphrase", "", "vpn-router WiFi WPA2 passphrase — writes VPNROUTERPASSPHRASE in skywire.conf")
	cmd.Flags().StringVar(&v.VpnRouterBand, "vpnrouter-band", "", "vpn-router WiFi band 2.4 or 5 — writes VPNROUTERBAND in skywire.conf")
	cmd.Flags().IntVar(&v.VpnRouterChannel, "vpnrouter-channel", 0, "vpn-router WiFi channel (0 = default for the band) — writes VPNROUTERCHANNEL in skywire.conf")
	cmd.Flags().StringVar(&v.VpnRouterCountry, "vpnrouter-country", "", "vpn-router WiFi country code — writes VPNROUTERCOUNTRY in skywire.conf")
	cmd.Flags().BoolVar(&v.VpnRouterOpenWiFi, "vpnrouter-open", false, "vpn-router WiFi open network (no passphrase) — writes VPNROUTEROPEN=true in skywire.conf")
	cmd.Flags().BoolVar(&v.VpnRouterMeshGW, "vpnrouter-mesh-gateway", false, "vpn-router mesh gateway (resolve *.dmsg / *.skynet for clients) — writes VPNROUTERMESHGW=true in skywire.conf")
	cmd.Flags().StringVar(&v.VpnRouterMeshGWCIDR, "vpnrouter-mesh-gateway-cidr", "", "vpn-router mesh-gateway synthetic-IP pool — writes VPNROUTERMESHGWCIDR in skywire.conf")
	cmd.Flags().BoolVar(&v.VpnRouterMeshTLS, "vpnrouter-mesh-gateway-tls", false, "vpn-router mesh gateway TLS-MITM for HTTPS to *.dmsg/*.skynet — writes VPNROUTERMESHTLS=true in skywire.conf")
	cmd.Flags().StringVar(&v.VpnKillSw, "killsw", "", "vpn client killswitch — writes VPNKS in skywire.conf")
	cmd.Flags().StringVar(&v.AddVpn, "addvpn", "", "vpn server public key for vpn client — writes ADDVPNPK in skywire.conf")
	cmd.Flags().StringVar(&v.VpnWl, "vpnwl", "", "vpn server whitelist PKs, comma-separated (empty = allow all) — writes VPNSERVERWL in skywire.conf")
	cmd.Flags().StringVar(&v.VpnSecure, "secure", "", "true (default) keeps vpn clients out of the server's local network, false lets them reach it — writes VPNSEVERSECURE in skywire.conf (spelled that way)")
	cmd.Flags().StringVar(&v.VpnNetIfc, "netifc", "", "vpn server network interface — writes VPNSEVERNETIFC in skywire.conf (env var name has a typo upstream)")

	// --- Proxy ---
	cmd.Flags().BoolVar(&v.ProxyServer, "proxyserver", false, "autostart skysocks (proxy server) — writes PROXYSERVER=true in skywire.conf")
	cmd.Flags().BoolVar(&v.NoProxyServer, "no-proxyserver", false, "do not autostart skysocks — writes PROXYSERVER=false in skywire.conf")
	cmd.Flags().StringVar(&v.ProxyClientPK, "proxyclientpk", "", "proxy server public key for proxy client — writes PROXYCLIENTPK in skywire.conf")
	cmd.Flags().BoolVar(&v.StartProxyCli, "startproxyclient", false, "autostart proxy client — writes STARTPROXYCLIENT=true in skywire.conf")
	cmd.Flags().StringVar(&v.ProxyWl, "proxywl", "", "proxy server whitelist PKs, comma-separated (empty = allow all) — writes PROXYSERVERWL in skywire.conf")

	// --- SOCKS5 web bridges ---
	cmd.Flags().BoolVar(&v.Dmsgweb, "dmsgweb", false, "enable embedded .dmsg resolving SOCKS5 proxy on 127.0.0.1:4445 — writes DMSGWEB=true in skywire.conf")
	cmd.Flags().BoolVar(&v.NoDmsgweb, "no-dmsgweb", false, "disable embedded .dmsg resolving SOCKS5 proxy — writes DMSGWEB=false in skywire.conf")
	cmd.Flags().BoolVar(&v.Skynetweb, "skynetweb", false, "enable embedded .skynet resolving SOCKS5 proxy on 127.0.0.1:4446 — writes SKYNETWEB=true in skywire.conf")
	cmd.Flags().BoolVar(&v.NoSkynetweb, "no-skynetweb", false, "disable embedded .skynet resolving SOCKS5 proxy — writes SKYNETWEB=false in skywire.conf")
	cmd.Flags().StringVar(&v.DmsgwebUpstream, "dmsgweb-upstream", "", "upstream SOCKS5 for non-.dmsg traffic (empty chains to skynetweb) — writes DMSGWEBUPSTREAM in skywire.conf")
	cmd.Flags().StringVar(&v.SkynetwebUpstream, "skynetweb-upstream", "", "upstream SOCKS5 for non-.skynet traffic — writes SKYNETWEBUPSTREAM in skywire.conf")
	cmd.Flags().StringVar(&v.DmsgwebAddr, "dmsgweb-addr", "", "host the .dmsg SOCKS5 proxy binds to (empty=127.0.0.1; 0.0.0.0 or a LAN IP to serve the LAN) — writes DMSGWEBADDR in skywire.conf")
	cmd.Flags().StringVar(&v.DmsgwebSK, "dmsgweb-sk", "", "secret key the embedded resolver answers under, instead of the visor's; attached in-process so it costs one session and no discovery entry — writes DMSGWEBSK in skywire.conf")
	cmd.Flags().StringVar(&v.SkynetwebAddr, "skynetweb-addr", "", "host the .skynet SOCKS5 proxy binds to — writes SKYNETWEBADDR in skywire.conf")
	cmd.Flags().StringVar(&v.Resolvers, "resolvers", "", "additional resolving proxies beyond the two above, comma-separated: <kind>:<port>[;name=|addr=|suffix=|sk=|upstream=|chain=|alias=] (kind is dmsg or skynet) — writes RESOLVERS in skywire.conf")

	// --- Embedded Wisp server ---
	cmd.Flags().StringVar(&v.WispSOCKS, "wisp-socks", "", "SOCKS5 proxy a browser visor's embedded Wisp server carries streams over (empty = the local skysocks-client) — writes WISPSOCKS in skywire.conf")

	// --- Skychat ---
	cmd.Flags().BoolVar(&v.Skychat, "skychat", false, "autostart skychat — writes SKYCHAT=true in skywire.conf")
	cmd.Flags().BoolVar(&v.NoSkychat, "no-skychat", false, "do not autostart skychat — writes SKYCHAT=false in skywire.conf")
	cmd.Flags().StringVar(&v.ChatAddr, "chataddr", "", "skychat local address (host:port) — writes SKYCHATADDR in skywire.conf")
	cmd.Flags().BoolVar(&v.ChatPortless, "chatportless", false, "run skychat with no TCP port, reachable only through the hypervisor — writes SKYCHATPORTLESS=true in skywire.conf")
	cmd.Flags().BoolVar(&v.NoChatPortless, "no-chatportless", false, "let skychat bind its local address — writes SKYCHATPORTLESS=false in skywire.conf")
	cmd.Flags().BoolVar(&v.ServeChatPair, "servechatpair", false, "enable skychat pair RPC channel (required for group chat) — writes SKYCHATPAIR=true in skywire.conf")
	cmd.Flags().BoolVar(&v.NoServeChatPair, "no-servechatpair", false, "disable skychat pair RPC channel — writes SKYCHATPAIR=false in skywire.conf")

	// --- Skymail bridge ---
	cmd.Flags().BoolVar(&v.SkymailBridge, "skymail-bridge", false, "enable SMTP↔skywire bridge on 127.0.0.1:1025 — writes SKYMAILBRIDGE=true in skywire.conf")
	cmd.Flags().BoolVar(&v.NoSkymailBridge, "no-skymail-bridge", false, "disable SMTP↔skywire bridge — writes SKYMAILBRIDGE=false in skywire.conf")

	// --- Skycoin daemon ---
	cmd.Flags().BoolVar(&v.Skycoind, "skycoind", false, "autostart skycoin daemon (legacy single instance) — writes SKYCOIND=true in skywire.conf")
	cmd.Flags().BoolVar(&v.NoSkycoind, "no-skycoind", false, "do not autostart skycoin daemon — writes SKYCOIND=false in skywire.conf")
	cmd.Flags().StringVar(&v.SkycoindFiber, "skycoindfiber", "", "legacy FIBER_TOML path (single skycoin daemon instance) — writes SKYCOIND_FIBER_TOML in skywire.conf")
	cmd.Flags().StringVar(&v.SkycoindAPI, "skycoindapi", "", "legacy api sets (single skycoin daemon instance) — writes SKYCOIND_API_SETS in skywire.conf")
	cmd.Flags().StringVar(&v.SkycoindUser, "skycoindUSER", "", "skycoin daemon UID (applies to every instance) — writes SKYCOIND_USER in skywire.conf")
	cmd.Flags().StringVar(&v.SkycoindInstances, "skycoindinstances", "", "skycoin daemon instances, comma-separated (skycoin or fiber.toml path) — writes SKYCOIND_INSTANCES in skywire.conf")
	cmd.Flags().StringVar(&v.SkycoindFlags, "skycoindflags", "", "extra flags appended to every skycoin daemon (port + data dir auto-allocated) — writes SKYCOIND_FLAGS in skywire.conf")

	// --- Skycoin web wallet ---
	cmd.Flags().BoolVar(&v.Skycoinweb, "skycoinweb", false, "autostart skycoin web wallet (thin client) — writes SKYCOINWEB=true in skywire.conf")
	cmd.Flags().BoolVar(&v.NoSkycoinweb, "no-skycoinweb", false, "do not autostart skycoin web wallet — writes SKYCOINWEB=false in skywire.conf")
	cmd.Flags().StringVar(&v.SkycoinwebAddr, "skycoinwebaddr", "", "skycoin web bind address (host:port) — writes SKYCOINWEBADDR in skywire.conf")
	cmd.Flags().StringVar(&v.SkycoinwebNodes, "skycoinwebnodes", "", "node URLs the skycoin web wallet talks to, comma-separated — writes SKYCOINWEBNODES in skywire.conf")
	cmd.Flags().StringVar(&v.SkycoinwebWallet, "skycoinwebwallet", "", "skycoin web wallet dir override — writes SKYCOINWEBWALLET in skywire.conf")
	cmd.Flags().StringVar(&v.SkycoinwebElectrum, "skycoinwebelectrum", "", "skycoin web electrum servers, default, or none — writes SKYCOINWEBELECTRUM in skywire.conf")
	cmd.Flags().StringVar(&v.SkycoinwebUser, "skycoinwebuser", "", "skycoin web UID (empty inherits visor UID) — writes SKYCOINWEBUSER in skywire.conf")

	// --- Visor runtime ---
	cmd.Flags().StringVar(&v.BinPath, "binpath", "", "bin_path for visor native apps — writes BINPATH in skywire.conf")
	cmd.Flags().StringVar(&v.LogLevel, "loglvl", "", "log level (debug/info/warn/error) — writes LOGLVL in skywire.conf")
	cmd.Flags().StringVar(&v.ShutdownTimeout, "timeout", "", "graceful shutdown timeout (e.g. 10s) — writes SHUTDOWNTIMEOUT in skywire.conf")
	cmd.Flags().StringVar(&v.RegTimeout, "regtimeout", "", "public visor registration timeout (e.g. 10m) — writes REGTIMEOUT in skywire.conf")

	// Runtime behavior — not written to skywire.conf.
	cmd.Flags().BoolVar(&v.NoRestart, "no-restart", false, "apply config but do NOT restart skywire.service — pty-safe update path (then run: systemctl start --no-block skywire-autoconfig.service as the last step)")

	return cmd
}

// EnvMap returns the flag → SKYENV-var mapping. Keys are CLI flag
// long names (without leading "--"). Flags absent from the map
// (--verbose and --no-restart) have no .conf-file effect — they only
// affect this run's behavior, not the persisted configuration.
//
// A fresh map is returned each call so callers can mutate it
// without affecting the package-level data.
func EnvMap() map[string]EnvMapping {
	out := make(map[string]EnvMapping, len(envMap))
	maps.Copy(out, envMap)
	return out
}

// envMap is the package-level flag-name → SKYENV-mapping table.
// Negation flags (--no-X) carry Negate=true so the bool literal
// passed at the CLI (always true when the flag is present) gets
// inverted to "false" at .conf-render time.
//
// Kept in the same group order as the New() flag-registration
// section comments so cross-referencing stays one-to-one.
var envMap = map[string]EnvMapping{
	// Hypervisor / identity
	"hvpks":   {Key: "HYPERVISORPKS", Format: EnvFormatBashArray},
	"ws-peer": {Key: "WSPEERS", Format: EnvFormatBashArray},
	"ishv":    {Key: "ISHYPERVISOR", Format: EnvFormatBool},
	"no-ishv": {Key: "ISHYPERVISOR", Format: EnvFormatBool, Negate: true},
	"hvdeskaddr": {Key: "HVDESKADDR", Format: EnvFormatString, Default: "127.0.0.1:8010",
		Note: "Only affects a visor that serves the hypervisor web UI — ISHYPERVISOR=true, or enabled later with `skywire cli visor hv enable`."},
	"pk-endpoint":    {Key: "ENABLEPKENDPOINT", Format: EnvFormatBool},
	"no-pk-endpoint": {Key: "ENABLEPKENDPOINT", Format: EnvFormatBool, Negate: true},
	"hv-auth":        {Key: "HVAUTH", Format: EnvFormatBool},
	"no-hv-auth":     {Key: "HVAUTH", Format: EnvFormatBool, Negate: true},
	"hvaddr":         {Key: "HVHTTPADDR", Format: EnvFormatString},
	"sk":             {Key: "SK", Format: EnvFormatString},
	"version":        {Key: "VERSION", Format: EnvFormatString},

	// Visor public/private + autoconnect
	"rewardaddr":              {Key: "REWARDSKYADDR", Format: EnvFormatString},
	"alert-email":             {Key: "ALERTEMAIL", Format: EnvFormatString},
	"public":                  {Key: "VISORISPUBLIC", Format: EnvFormatBool},
	"no-public":               {Key: "VISORISPUBLIC", Format: EnvFormatBool, Negate: true},
	"publicip":                {Key: "DISPLAYNODEIP", Format: EnvFormatBool},
	"disable-public-autoconn": {Key: "DISABLEPUBLICAUTOCONN", Format: EnvFormatBool},

	// Service discovery / deployment
	"url":           {Key: "SVCCONFADDR", Format: EnvFormatBashArray},
	"svcconf":       {Key: "SVCCONF", Format: EnvFormatString},
	"minsess":       {Key: "MINDMSGSESS", Format: EnvFormatInt, Default: "2"},
	"maxtransports": {Key: "MAXTRANSPORTS", Format: EnvFormatInt, Default: "2048"},
	"stun":          {Key: "STUNSERVERS", Format: EnvFormatBashArray},
	"dmsg-servers":  {Key: "DMSGSERVERS", Format: EnvFormatBashArray, Note: "The visor connects to these dmsg servers and to no other, not even to reach a visor on one."},

	// Transport ports. 0 = OS-assigned random port at runtime;
	// stays unchanged across visor restarts only when pinned to a
	// non-zero value.
	"stcpr": {Key: "STCPRPORT", Format: EnvFormatInt, Default: "0 (random)"},
	"sudph": {Key: "SUDPHPORT", Format: EnvFormatInt, Default: "0 (random)"},
	"transport-port": {Key: "TRANSPORTPORT", Format: EnvFormatInt, Default: "0 (per-type ports)",
		Note: "Pin this to a forwarded, externally reachable port when DMSGSERVER is on: the in-visor dmsg server serves its peers on this same port, so a random one leaves it unreachable."},

	// In-visor dmsg server. Two mutually exclusive modes, and the
	// distinction matters because they produce different identities:
	// DMSGSERVER runs on the VISOR's key (one entry, both roles),
	// DMSGSERVERCONF runs a standalone server config on that file's
	// OWN key (two entries). gen.go gives the config path precedence
	// when an operator somehow sets both.
	"dmsg-server-conf": {Key: "DMSGSERVERCONF", Format: EnvFormatString,
		Note: "Runs a standalone dmsg-server config file inside the visor, on that file's OWN key and ports. Takes precedence over DMSGSERVER. Stop and disable the separate dmsg server unit first."},
	"dmsg-server": {Key: "DMSGSERVER", Format: EnvFormatBool, Default: "false",
		Note: "Runs the dmsg server on the VISOR's own key, sharing TRANSPORTPORT — pin TRANSPORTPORT to a reachable port. Ignored when DMSGSERVERCONF is set."},
	"no-dmsg-server": {Key: "DMSGSERVER", Format: EnvFormatBool, Negate: true, Default: "false"},
	"deployment": {Key: "DEPLOYMENT", Format: EnvFormatString,
		Note: "Runs dmsg discovery, a dmsg server on the visor's key, setup and transport setup nodes, transport and service discovery, the address resolver and the route finder in this visor, and points the visor at them instead of prod. The dmsg server port, which becomes the transport port, and UDP port+13 must be reachable. `skywire cli config deployment` prints the services-config other visors join with."},
	"deployment-redis": {Key: "DEPLOYMENTREDIS", Format: EnvFormatString,
		Note: "Redis URL or socket path for the deployment. Empty keeps every entry in memory, so a restart starts the deployment empty."},
	"deployment-wss-suffix": {Key: "DEPLOYMENTWSSSUFFIX", Format: EnvFormatString,
		Note: "Domain suffix of the deployment dmsg server's wss front, wss://<pk label>.<suffix>/dmsg, for browser visors. Point a DNS name for that host at this one."},
	"skydeploy": {Key: "SKYDEPLOY", Format: EnvFormatString,
		Note: "The services-config of a private deployment, used in place of prod's, from `skywire cli config deployment` on its host. Autoconfig sets it on the skywire unit as well. A deployment host gets it set to its own export."},
	"dmsg-server-public": {Key: "DMSGSERVERPUBLIC", Format: EnvFormatString,
		Note: "host:port the DMSGSERVER entry advertises. Empty advertises whatever the listener resolves to, which is only right on a LAN."},
	"dmsg-relay-addr": {Key: "DMSGRELAYADDR", Format: EnvFormatString,
		Note: "Loopback host:port for the local dmsg relay acceptor. The unix socket is served by default but carries the VISOR's uid at 0600, so a service running as another user cannot open it; this gives those services a way in. Requires DMSGRELAYKEYS."},
	"dmsg-relay-keys": {Key: "DMSGRELAYKEYS", Format: EnvFormatString,
		Note: "Comma-separated public keys allowed to attach to the dmsg relay. Required with DMSGRELAYADDR — a TCP acceptor has no filesystem gate, so the key allowlist IS the gate."},
	"no-dmsg-relay": {Key: "NODMSGRELAY", Format: EnvFormatBool, Default: "false",
		Note: "Turns the local dmsg relay acceptor off entirely. It is served by default; a process that can open its socket could already read the visor's secret key, so the acceptor grants no more than it has."},

	// Privacy / routing knobs.
	"min-hops":             {Key: "MINHOPS", Format: EnvFormatInt, Default: "1"},
	"ar-transport-limit":   {Key: "ARTRANSPORTLIMIT", Format: EnvFormatInt, Default: "0 (stay registered)"},
	"no-direct-transports": {Key: "NODIRECTTRANSPORTS", Format: EnvFormatBool},
	"pty-rpc-exec":         {Key: "PTYRPCEXEC", Format: EnvFormatBool},
	"lan-dmsg-port":        {Key: "LANDMSGPORT", Format: EnvFormatInt, Default: "0 (random)"},
	"lan-dmsg-public":      {Key: "LANDMSGPUBLIC", Format: EnvFormatString},

	// Whitelists
	"dmsgpty-pks": {Key: "DMSGPTYPKS", Format: EnvFormatBashArray},
	"survey":      {Key: "SURVEYPKS", Format: EnvFormatBashArray},
	"routesetup":  {Key: "ROUTESETUPPKS", Format: EnvFormatBashArray},
	"tpsetup":     {Key: "TPSETUPPKS", Format: EnvFormatBashArray},

	// Route calculation
	"calculate-routes": {Key: "CALCULATEROUTES", Format: EnvFormatBool},
	"flight-recorder":  {Key: "FLIGHTRECORDER", Format: EnvFormatBool},
	"mux-fec":          {Key: "MUXFEC", Format: EnvFormatBool},
	"hv-ui-disable":    {Key: "HVUIDISABLE", Format: EnvFormatBool},

	// Memory and autoconnect limits
	"policy":                {Key: "POLICYPERDIAL", Format: EnvFormatString, Default: "none"},
	"memory-limit":          {Key: "MEMORYLIMIT", Format: EnvFormatString, Default: "none"},
	"autoconn-max-total":    {Key: "AUTOCONNMAXTOTAL", Format: EnvFormatInt, Default: "0"},
	"autoconn-site-links":   {Key: "AUTOCONNSITELINKS", Format: EnvFormatInt, Default: "2"},
	"autoconn-max-per-type": {Key: "AUTOCONNMAXPERTYPE", Format: EnvFormatString},

	// VPN server
	"vpnserver":                   {Key: "VPNSERVER", Format: EnvFormatBool},
	"no-vpnserver":                {Key: "VPNSERVER", Format: EnvFormatBool, Negate: true},
	"vpnrouter":                   {Key: "VPNROUTER", Format: EnvFormatBool},
	"vpnrouter-lan-ifc":           {Key: "VPNROUTERLANIFC", Format: EnvFormatString},
	"vpnrouter-subnet":            {Key: "VPNROUTERSUBNET", Format: EnvFormatString},
	"vpnrouter-wifi":              {Key: "VPNROUTERWIFI", Format: EnvFormatBool},
	"vpnrouter-ssid":              {Key: "VPNROUTERSSID", Format: EnvFormatString},
	"vpnrouter-passphrase":        {Key: "VPNROUTERPASSPHRASE", Format: EnvFormatString},
	"vpnrouter-band":              {Key: "VPNROUTERBAND", Format: EnvFormatString},
	"vpnrouter-channel":           {Key: "VPNROUTERCHANNEL", Format: EnvFormatInt},
	"vpnrouter-country":           {Key: "VPNROUTERCOUNTRY", Format: EnvFormatString},
	"vpnrouter-open":              {Key: "VPNROUTEROPEN", Format: EnvFormatBool},
	"vpnrouter-mesh-gateway":      {Key: "VPNROUTERMESHGW", Format: EnvFormatBool},
	"vpnrouter-mesh-gateway-cidr": {Key: "VPNROUTERMESHGWCIDR", Format: EnvFormatString},
	"vpnrouter-mesh-gateway-tls":  {Key: "VPNROUTERMESHTLS", Format: EnvFormatBool},
	"killsw":                      {Key: "VPNKS", Format: EnvFormatString},
	"addvpn":                      {Key: "ADDVPNPK", Format: EnvFormatString},
	"vpnwl":                       {Key: "VPNSERVERWL", Format: EnvFormatBashArray},
	"secure":                      {Key: "VPNSEVERSECURE", Format: EnvFormatString},
	"netifc":                      {Key: "VPNSEVERNETIFC", Format: EnvFormatString},

	// Proxy
	"proxyserver":      {Key: "PROXYSERVER", Format: EnvFormatBool},
	"no-proxyserver":   {Key: "PROXYSERVER", Format: EnvFormatBool, Negate: true},
	"proxyclientpk":    {Key: "PROXYCLIENTPK", Format: EnvFormatString},
	"startproxyclient": {Key: "STARTPROXYCLIENT", Format: EnvFormatBool},
	"proxywl":          {Key: "PROXYSERVERWL", Format: EnvFormatBashArray},

	// SOCKS5 web bridges
	"dmsgweb":          {Key: "DMSGWEB", Format: EnvFormatBool},
	"no-dmsgweb":       {Key: "DMSGWEB", Format: EnvFormatBool, Negate: true},
	"skynetweb":        {Key: "SKYNETWEB", Format: EnvFormatBool},
	"no-skynetweb":     {Key: "SKYNETWEB", Format: EnvFormatBool, Negate: true},
	"dmsgweb-upstream": {Key: "DMSGWEBUPSTREAM", Format: EnvFormatString},
	"dmsgweb-addr":     {Key: "DMSGWEBADDR", Format: EnvFormatString},
	"dmsgweb-sk": {Key: "DMSGWEBSK", Format: EnvFormatString,
		Note: "Secret key the embedded resolver answers under instead of the visor's. For a key the deployment already knows and cannot rotate (a survey whitelist). Attached in-process: one session, no discovery entry."},
	"skynetweb-addr": {Key: "SKYNETWEBADDR", Format: EnvFormatString},

	// Embedded Wisp server
	"wisp-socks":         {Key: "WISPSOCKS", Format: EnvFormatString},
	"skynetweb-upstream": {Key: "SKYNETWEBUPSTREAM", Format: EnvFormatString},
	"resolvers": {Key: "RESOLVERS", Format: EnvFormatBashArray,
		Note: "Additional proxies only — DMSGWEB/SKYNETWEB stay the primaries on 4445/4446. Each spec needs its own port; " +
			"config gen refuses a set where two enabled resolvers claim one port. A LAN-facing entry (addr=0.0.0.0) should " +
			"normally carry its own sk= and chain=false, so it is attributable to a revocable key and is not an open clearnet proxy."},

	// Skychat
	"skychat":          {Key: "SKYCHAT", Format: EnvFormatBool},
	"no-skychat":       {Key: "SKYCHAT", Format: EnvFormatBool, Negate: true},
	"chataddr":         {Key: "SKYCHATADDR", Format: EnvFormatString, Default: skyenv.SkychatAddr},
	"chatportless":     {Key: "SKYCHATPORTLESS", Format: EnvFormatBool},
	"no-chatportless":  {Key: "SKYCHATPORTLESS", Format: EnvFormatBool, Negate: true},
	"servechatpair":    {Key: "SKYCHATPAIR", Format: EnvFormatBool},
	"no-servechatpair": {Key: "SKYCHATPAIR", Format: EnvFormatBool, Negate: true},

	// Skymail bridge
	"skymail-bridge":    {Key: "SKYMAILBRIDGE", Format: EnvFormatBool},
	"no-skymail-bridge": {Key: "SKYMAILBRIDGE", Format: EnvFormatBool, Negate: true},

	// Skycoin daemon
	"skycoind":          {Key: "SKYCOIND", Format: EnvFormatBool},
	"no-skycoind":       {Key: "SKYCOIND", Format: EnvFormatBool, Negate: true},
	"skycoindfiber":     {Key: "SKYCOIND_FIBER_TOML", Format: EnvFormatString},
	"skycoindapi":       {Key: "SKYCOIND_API_SETS", Format: EnvFormatString},
	"skycoindUSER":      {Key: "SKYCOIND_USER", Format: EnvFormatString},
	"skycoindinstances": {Key: "SKYCOIND_INSTANCES", Format: EnvFormatBashArray},
	"skycoindflags":     {Key: "SKYCOIND_FLAGS", Format: EnvFormatString},

	// Skycoin web wallet
	"skycoinweb":         {Key: "SKYCOINWEB", Format: EnvFormatBool},
	"no-skycoinweb":      {Key: "SKYCOINWEB", Format: EnvFormatBool, Negate: true},
	"skycoinwebaddr":     {Key: "SKYCOINWEBADDR", Format: EnvFormatString, Default: "127.0.0.1:8002"},
	"skycoinwebnodes":    {Key: "SKYCOINWEBNODES", Format: EnvFormatBashArray},
	"skycoinwebwallet":   {Key: "SKYCOINWEBWALLET", Format: EnvFormatString},
	"skycoinwebelectrum": {Key: "SKYCOINWEBELECTRUM", Format: EnvFormatString},
	"skycoinwebuser":     {Key: "SKYCOINWEBUSER", Format: EnvFormatString},

	// Visor runtime
	"binpath":    {Key: "BINPATH", Format: EnvFormatString, Default: skyenv.AppBinPath},
	"loglvl":     {Key: "LOGLVL", Format: EnvFormatString, Default: skyenv.LogLevel},
	"timeout":    {Key: "SHUTDOWNTIMEOUT", Format: EnvFormatString},
	"regtimeout": {Key: "REGTIMEOUT", Format: EnvFormatString},
}

// longDesc matches the pre-factory autoconfig command's Long field
// verbatim so --help output is unchanged.
const longDesc = `Automatic visor configuration. Reads /etc/skywire.conf (or whatever
SKYENV points at), generates the visor config, manages the systemd
drop-in, and restarts (or prompts to start) the service.

Mode is selected by PKGENV/USRENV in the env file:

  PKGENV=true            → system install at /opt/skywire,
                           system-level systemd unit
  PKGENV=true
  SKYWIRE_USER=_skywire  → same, but visor runs as _skywire (drop-in
                           writes User=_skywire, /opt/skywire chowned)

  USRENV=true            → user install at $HOME, systemctl --user

  neither set            → falls back to PKGENV when run as root,
                           USRENV otherwise.

Every flag below corresponds to a SKYENV variable in skywire.conf.
Passing a flag rewrites that line (uncommenting it if necessary);
omitting a flag leaves the existing line untouched. The downstream
'cli config gen' invocation then sources skywire.conf so the new
values take effect on the same run.

Run "skywire autoconfig i" for an interactive form that lists every
setting with its current value and help text. Add --port N to serve the
form on a local web page instead, guarded by a one-time token. Either
form can print the equivalent autoconfig command instead of applying it.`
