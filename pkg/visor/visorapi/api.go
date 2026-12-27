// Package visorapi pkg/visor/visorapi/api.go c3-vis-core
package visorapi

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/proxyroute"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/router/setupmetrics"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/serviceuptime"
	"github.com/skycoin/skywire/pkg/skywireconfig/autoconfigcmd"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/visor/dmsgtracker"
	"github.com/skycoin/skywire/pkg/visor/logserver"
	"github.com/skycoin/skywire/pkg/visor/netview"
	"github.com/skycoin/skywire/pkg/visor/rewardconfig"
)

// API is everything a visor answers over RPC. Callers that need one part of
// it can take the narrower interface it embeds.
type API interface {
	Node
	Hypervisors
	Chat
	CXO
	Proxies
	Apps
	Forwarding
	Diagnostics
	Dmsg
	Routing
	Transports
	Mail
	Alerts
	Contacts
	DmsgAsync
}

// Node is the visor itself: status, lifecycle, configuration, rewards and
// the UI server.
type Node interface {
	Overview() (*Overview, error)
	Summary() (*Summary, error)
	StateSnapshot() (*StateSnapshot, error)
	StateSnapshotProjected(fields []string) (*StateSnapshot, error)
	Health() (*HealthInfo, error)
	StartupComplete() bool
	EnableHypervisor() error
	DisableHypervisor() error
	EnableHypervisorPersist(persist bool) error
	DisableHypervisorPersist(persist bool) error
	HypervisorEnabled() bool
	EnableHypervisorUIPersist(persist bool) error
	DisableHypervisorUIPersist(persist bool) error
	HypervisorUIServing() bool
	SetHypervisorAuthPersist(enable, persist bool) error
	HypervisorAuthEnabled() bool
	Uptime() (float64, error)
	UptimeHistory(args UptimeHistoryArgs) (*UptimeHistoryResponse, error)
	RuntimeStats() (*RuntimeStatsInfo, error)
	GoroutineDump() (string, error)
	Reload() error
	Suspend() error
	Resume() error
	Suspended() (bool, error)
	Shutdown() error
	RuntimeLogs() (string, error)
	RuntimeLogsSince(since int64) (RuntimeLogsDelta, error)
	HostStats() (*HostStatsInfo, error)
	NetworkView() (*NetworkViewResponse, error)
	Ports() (map[string]PortDetail, error)
	SetRewardAddress(string) (string, error)
	// SetSingleRewardAddress sets a single address with the opt-in, refusing one that has sent coins.
	SetSingleRewardAddress(string) (string, error)
	GetRewardAddress() (string, error)
	RewardAddressExposure(addr string) (rewardconfig.AddressExposure, error)
	DeleteRewardAddress() error
	GetRuntimeConfig() ([]byte, error)
	SetRuntimeConfig(rawJSON []byte) error
	SetConfigFields(fields map[string]json.RawMessage) ([]ConfigFieldChange, error)
	// Skyenv reads /etc/skywire.conf, the settings each config regen is built from. SetSkyenv
	// edits it as `skywire autoconfig --<flag>` does, effective at the next regen.
	Skyenv() (SkyenvState, error)
	SetSkyenv(edits SkyenvEdits) (SkyenvState, error)
	GetConfigPath() (string, error)
	ReinitiateModule(module string) error
	DeregisterService(pks []cipher.PubKey, serviceType string) error
	StartUIServer(addr string) error
	StopUIServer() error
	UIServerStatus() (*UIServerStatus, error)
	CheckAREntry(pk string) ([]string, error)
	ARSelfInfo() (*ARSelfRegistration, error)
	// EmbeddedServiceControl stops, starts or restarts an embedded service that
	// runs under its own key.
	EmbeddedServiceControl(name, action string) error
	// HostBridgeConnect connects the visor to the host bridge at url and
	// keeps it connected. HostBridgeDisconnect ends it.
	HostBridgeConnect(url string) error
	HostBridgeDisconnect() error
	HostBridgeStatus() (HostBridgeStatus, error)
	// HostBridgeForward listens on host, an address on the bridge's host,
	// and passes each connection to local. HostBridgeUnforward stops it.
	HostBridgeForward(host, local string) (HostBridgeForward, error)
	HostBridgeUnforward(host string) error
	// Close closes the API connection (for RPC clients)
	Close() error
}

// Hypervisors is pairing this visor with hypervisors, and a hypervisor's control of the visors paired with it.
type Hypervisors interface {
	RemoteVisors() ([]string, error)
	AddHypervisor(pk cipher.PubKey) error
	// PendingHypervisors lists peers waiting to be approved as hypervisors
	// (a same-origin transport or a refused RPC), by fingerprint.
	PendingHypervisors() ([]PendingHypervisor, error)
	// ApproveHypervisor approves a pending key by public key or fingerprint
	// (or unique prefix); it is AddHypervisor with a lookup in front.
	ApproveHypervisor(sel string) (cipher.PubKey, error)
	// NewPairCode mints a one-time pairing code valid for ttl (0 = default).
	NewPairCode(ttl time.Duration) (PairCode, error)
	RemoveHypervisor(pk cipher.PubKey) error
	RemoveAllHypervisors() (int, error)
	// HypervisorNotice waits up to 15s for the goodbye owed to the calling hypervisor ("",
	// "detached" or "restarting"). Served only to a hypervisor, over its managing link.
	HypervisorNotice() (string, error)
	SetHypervisorPassword(oldPassword, newPassword string) error
	SetHypervisorPasswordForce(newPassword string) error
	TransportRPCCall(remotePK cipher.PubKey, method string, args json.RawMessage) (json.RawMessage, error)
	HVListVisors() ([]HVVisorEntry, error)
	HVListDirectVisors() ([]HVVisorEntry, error)
	HVListVisorsTree() (*HVVisorTree, error)
	HVVisorHostnames() ([]VisorHostname, error)
	HVVisorSummary(pk cipher.PubKey) (*Summary, error)
	HVForgetVisor(pk cipher.PubKey) error
	HVStartApp(pk cipher.PubKey, appName string) error
	HVStopApp(pk cipher.PubKey, appName string) error
	HVAppCatalog(pk cipher.PubKey) ([]CatalogEntry, error)
	HVAddApp(pk cipher.PubKey, appName, binaryName string) error
	HVSetMinHops(pk cipher.PubKey, hops uint16) error
	HVSetRewardAddress(pk cipher.PubKey, addr string) (string, error)
	HVSetSingleRewardAddress(pk cipher.PubKey, addr string) (string, error)
	HVRemoveTransport(pk cipher.PubKey, tid uuid.UUID) error
	HVRemoveRoutingRule(pk cipher.PubKey, key routing.RouteID) error
	HVAddTransport(pk, remote cipher.PubKey, tpType, label string, timeout time.Duration) (*TransportSummary, error)
	HVSetPublicAutoconnect(pk cipher.PubKey, enable bool) error
	HVSetCalculateRoutes(pk cipher.PubKey, enable bool) error
	HVReload(pk cipher.PubKey) error
	HVShutdown(pk cipher.PubKey) error
	HVServiceHealth(pk cipher.PubKey) ([]ServiceHealthEntry, error)
	HVHostStats(pk cipher.PubKey) (*HostStatsInfo, error)
	HVDmsgSessions(pk cipher.PubKey) (*DmsgClientSessions, error)
	HVDmsgConnectAll(pk cipher.PubKey) (*DmsgConnectAllResult, error)
	HVSetDmsgSessionsCount(pk cipher.PubKey, count int) (*DmsgConnectAllResult, error)
	HVLogsSince(pk cipher.PubKey, since time.Time, appName string) ([]string, error)
	HVSetAutoStart(pk cipher.PubKey, appName string, autostart bool) error
	HVEmbeddedProxies(pk cipher.PubKey) (*EmbeddedProxiesStatus, error)
	HVSetEmbeddedProxyEnabled(pk cipher.PubKey, kind string, enable bool) error
	HVSetEmbeddedProxyUpstream(pk cipher.PubKey, kind, addr string) error
	HVListTCPPorts(pk cipher.PubKey) ([]int, error)
	HVRegisterTCPPort(pk cipher.PubKey, port int) error
	HVDeregisterTCPPort(pk cipher.PubKey, port int) error
	HVListForwardedPorts(pk cipher.PubKey) ([]ForwardedPort, error)
	HVRegisterForwardedPort(pk cipher.PubKey, p ForwardedPort) error
	HVUpdateForwardedPort(pk cipher.PubKey, p ForwardedPort) error
}

// Chat is skychat's pairing, profiles, groups and voice calls.
type Chat interface {
	SkychatPasswordIsSet() (bool, error)
	SetSkychatPassword(oldPassword, newPassword string) error
	ClearSkychatPassword(oldPassword string) error
	SkychatLocalAddr() (string, error)
	// SkychatHTTP sends one HTTP request to the local skychat app, including a
	// portless in-process one. The response is buffered, so not for its streams.
	SkychatHTTP(in SkychatHTTPIn) (SkychatHTTPOut, error)
	// Chat-pair feeds — per-partner CXO feeds with read-side
	// allowlists. See pkg/visor/pairing.go.
	PairAdd(peerPK cipher.PubKey) error
	PairList() ([]PairInfo, error)
	PairRemove(peerPK cipher.PubKey) error
	PairMarkActive(peerPK cipher.PubKey) error
	PairSend(peerPK cipher.PubKey, text string) (string, error)
	PairDelete(peerPK cipher.PubKey, id string) error
	PairPoll(since time.Time) ([]PairMessage, error)
	// Skychat profile — this visor's published display name and avatar,
	// and a peer's. See pkg/visor/profile.go.
	ProfileGet() (Profile, error)
	ProfileSet(args ProfileSetArgs) (Profile, error)
	ProfileFetch(pk cipher.PubKey) (Profile, error)
	// Chat-group feeds — D1 owner-centric CXO feeds with multi-PK
	// allowlists. See pkg/visor/group.go.
	GroupCreate(args GroupCreateArgs) (GroupInfo, string, error)
	GroupJoin(args GroupJoinArgs) (GroupInfo, error)
	GroupResolve(args GroupResolveArgs) (GroupResolveResult, error)
	GroupAskAgain(id string) (GroupInfo, error)
	GroupList() ([]GroupInfo, error)
	GroupGet(id string) (GroupInfo, error)
	GroupInvite(id string) (string, error)
	GroupAddMember(id string, pk cipher.PubKey) (GroupInfo, error)
	GroupJoinRequests(id string) ([]GroupJoinRequest, error)
	GroupApproveJoin(id string, pk cipher.PubKey) (GroupInfo, error)
	GroupDenyJoin(id string, pk cipher.PubKey) error
	GroupRemoveMember(id string, pk cipher.PubKey) (GroupInfo, error)
	GroupBanMember(id string, pk cipher.PubKey) (GroupInfo, error)
	GroupUnbanMember(id string, pk cipher.PubKey) (GroupInfo, error)
	GroupMuteMember(id string, pk cipher.PubKey) (GroupInfo, error)
	GroupUnmuteMember(id string, pk cipher.PubKey) (GroupInfo, error)
	GroupSetReadOnly(id string, readOnly bool) (GroupInfo, error)
	GroupSetListed(id string, listed bool) (GroupInfo, error)
	GroupSetMeta(args GroupSetMetaArgs) (GroupInfo, error)
	GroupRefreshMeta(id string) (GroupInfo, error)
	GroupCatalog(host cipher.PubKey) ([]GroupCatalogEntry, bool, error)
	GroupPromoteAdmin(id string, pk cipher.PubKey) (GroupInfo, error)
	GroupDemoteAdmin(id string, pk cipher.PubKey) (GroupInfo, error)
	GroupRotateKey(id string) (GroupInfo, error)
	GroupSetPeerBackfill(id string, enabled bool) (GroupInfo, error)
	GroupSetJoinPoW(id string, bits uint8) (GroupInfo, error)
	GroupSend(args GroupSendArgs) error
	GroupFileKey(args GroupFileKeyArgs) (GroupFileKeyResult, error)
	GroupUnsend(args GroupUnsendArgs) error
	GroupRemoveMessage(args GroupRemoveMessageArgs) error
	GroupPin(args GroupPinArgs) (GroupInfo, error)
	GroupSetPermissions(args GroupPermissionsArgs) (GroupInfo, error)
	GroupPoll(since time.Time) ([]GroupMessage, error)
	GroupWait(since time.Time, wait time.Duration) ([]GroupMessage, error)
	GroupDelete(id string) error
	GroupLeave(id string) error
	GroupForget(id string) error
	GroupHistory(groupID string, limit int) ([]GroupMessage, error)
	GroupHistoryPage(args GroupHistoryPageArgs) ([]GroupMessage, error)
	GroupHistoryGroups() ([]string, error)
	// Skychat 1:1 voice calls (pkg/skychat/call).
	VoiceCall(peer cipher.PubKey) (string, error)
	// VoiceDial places a call and returns its id without waiting for an answer, as UIs and HTTP
	// handlers need. See Visor.VoiceDial.
	VoiceDial(peer cipher.PubKey) (string, error)
	VoiceHangup(callID string) error
	VoiceActive() ([]string, error)
	VoiceAnswer(callID string) error
	VoiceDecline(callID string) error
	VoiceIncoming() ([]string, error)
	// VoiceDialing lists unanswered outgoing calls. Until an invite is answered, this is the
	// only source of the call id needed to hang up.
	VoiceDialing() ([]VoiceDialingInfo, error)
	// VoiceSetRingback sets the tone callers hear while this visor rings;
	// empty Data clears it. It is kept across restarts.
	VoiceSetRingback(tone VoiceRingback) error
	// VoiceRingback returns this visor's own ringback tone.
	VoiceRingback() (VoiceRingback, error)
	// VoiceSetBlocked replaces the callers whose calls never ring here. Skychat
	// owns the block list and hands it over.
	VoiceSetBlocked(peers []cipher.PubKey) error
	// VoiceSetApproval hands over skychat's message approval, so a caller
	// it has not let in is declined without ringing.
	VoiceSetApproval(approval VoiceApproval) error
	// VoiceRefused lists the calls turned away without ringing in the last
	// minute, busy or not accepted, so skychat can log who tried.
	VoiceRefused() ([]VoiceRefusedInfo, error)
	// VoiceDialRingback returns the ringback tone the peer of an outbound
	// call plays, once it has arrived (VoiceDialingInfo.Ringback).
	VoiceDialRingback(callID string) (VoiceRingback, error)
	VoiceCallAudio(callID string) (sent, recv []int16, err error)
	// VoiceCallDevices reports whether an active call has a real mic and speaker.
	VoiceCallDevices(callID string) (VoiceDevices, error)
	VoiceMute(callID string, mic, speaker bool) error
}

// CXO is the visor's CXO feeds.
type CXO interface {
	FetchCXO(args FetchCXOArgs) (*FetchCXOResult, error)
	CXOStatus() ([]FeedStatus, error)
	CXORefreshFeed(args CXORefreshArgs) (*FeedStatus, error)
	// CXO user feeds — visor-published TreeStore feeds beyond the
	// always-on telemetry one. See pkg/visor/cxo_user_feeds.go.
	RegisterCXOFeed(name string, dmsgPort uint16, description string) error
	UnregisterCXOFeed(name string) error
	ListCXOFeeds() []logserver.CXOFeedEntry
}

// Proxies is the visor's embedded proxies.
type Proxies interface {
	// EmbeddedProxies reports the runtime state of the in-process .dmsg and .skynet resolving
	// proxies.
	EmbeddedProxies() (*EmbeddedProxiesStatus, error)
	// SetEmbeddedProxyEnabled turns the "dmsg" or "skynet" resolver on or off, idempotently.
	// The config is unchanged, so a restart reverts to its Enable flag.
	SetEmbeddedProxyEnabled(kind string, enable bool) error
	SetEmbeddedProxyUpstream(kind, addr string) error
	SetEmbeddedProxyBind(kind, addr string) error
}

// Apps is starting, stopping and configuring apps, the VPN and skysocks clients among them.
type Apps interface {
	App(appName string) (*appserver.AppState, error)
	Apps() ([]*appserver.AppState, error)
	// AppCatalog lists every app this visor can run, merged with its configured instances.
	AppCatalog() ([]CatalogEntry, error)
	StartApp(appName string) error
	StartAppWithMode(appName, launcherMode string) error
	// SetAppRoutingPolicy sets or clears ("" or "none") an app's policy, live from its next
	// dial. "@/path.star" uses Starlark and "@/path.wasm" uses WASM.
	SetAppRoutingPolicy(appName, path string) error
	AddApp(appName, binaryName string) error
	DeleteApp(appName string) error
	RegisterApp(procConf appcommon.ProcConfig) (appcommon.ProcKey, error)
	DeregisterApp(procKey appcommon.ProcKey) error
	StopApp(appName string) error
	KillApp(appName string) error
	SetAppDetailedStatus(appName, state string) error
	SetAppError(appName, stateErr string) error
	RestartApp(appName string) error
	SetAutoStart(appName string, autostart bool) error
	SetAppWhitelist(appName, whitelist string) error
	// AddPtyWhitelist merges PKs into the shared peer whitelist, for a hypervisor pushing its
	// own hypervisors to get transitive pty and RPC trust.
	AddPtyWhitelist(pks []cipher.PubKey) error
	// PtyWhitelist lists the keys allowed to use the pty, marking the
	// ones the hypervisor config or the visor itself allows implicitly.
	PtyWhitelist() (*PtyWhitelist, error)
	// PtyWhitelistEdit applies op ("add", "rm" or "clear") to
	// pty.whitelist, live and persisted. Implicit keys are never removed.
	PtyWhitelistEdit(op string, pks []cipher.PubKey) (*PtyWhitelist, error)
	SetAppPK(appName string, pk cipher.PubKey) error
	SetAppSecure(appName string, secure bool) error
	SetAppAddress(appName string, address string) error
	SetAppKillswitch(appName string, killswitch bool) error
	SetAppNetworkInterface(appName string, netifc string) error
	SetAppDNS(appName string, dnsaddr string) error
	DoCustomSetting(appName string, customSetting map[string]any) error
	SetAppArgs(appName string, args []string) error
	// GetAppSettings / SetAppSettings carry the live tuning knobs held for an
	// app (pulled by the app, persisted by the visor; see api_app_settings.go).
	GetAppSettings(appName string) (AppSettings, error)
	SetAppSettings(appName string, vals map[string]int64, text map[string]string) (AppSettings, error)
	// CutAppTunnel closes exactly one of an app's tunnels — the route group
	// whose port is rgPort — and lets the app's own pool replace it.
	CutAppTunnel(appName string, rgPort uint16) (uint64, error)
	SetAppEnv(appName, key, value string) error
	SetAppEnvBatch(appName string, env map[string]string) error
	SetAppEnvFull(appName string, env []string) error
	SetAppLauncherMode(appName, mode string) error
	AppHelp(appName string) (string, error)
	// AppFlags describes the flags an app accepts and the values its args set.
	AppFlags(appName string) (AppFlags, error)
	LogsSince(timestamp time.Time, appName string) ([]string, error)
	RecentAppLog(appName, level string) ([]string, error)
	GetAppStats(appName string) (appserver.AppStats, error)
	GetAppError(appName string) (string, error)
	GetAppConnectionsSummary(appName string) ([]appserver.ConnectionSummary, error)
	StartVPNClient(pk cipher.PubKey) error
	StartVPNClientWithMode(pk cipher.PubKey, launcherMode string) error
	StopVPNClient(appName string) error
	VPNServers(version, country string) ([]servicedisc.Service, error)
	StartSkysocksClient(pk string) error
	StopSkysocksClients() error
	ProxyServers(version, country string) ([]servicedisc.Service, error)
	TestProxy(config ProxyTestConfig) ([]ProxyTestResult, error)
	// AppDirectStreams reports an app's live 0-hop direct streams (all apps if empty), which
	// build no route group and so are invisible to the route group queries.
	AppDirectStreams(appName string) ([]transport.VStreamInfo, error)
}

// Forwarding is exposing local ports over skynet and dmsg, and forwarding remote ones.
type Forwarding interface {
	RegisterTCPPort(localPort int) error
	DeregisterTCPPort(localPort int) error
	ListTCPPorts() ([]int, error)
	RegisterForwardedPort(p ForwardedPort) error
	UpdateForwardedPort(p ForwardedPort) error
	ListForwardedPorts() ([]ForwardedPort, error)
	// DialUDPForward, StopUDPForward and ListUDPForwards drive client-side UDP forwarding
	// (#2607) to a remote forwarded_ports.udp service.
	DialUDPForward(remotePK cipher.PubKey, remotePort, localPort int) error
	StopUDPForward(localPort int) error
	ListUDPForwards() ([]int, error)
	ConnectRawTCP(network string, remotePK cipher.PubKey, remotePort, localPort int, shared bool) (uuid.UUID, error)
	DisconnectRawTCP(id uuid.UUID) error
	ListRawTCP() (map[uuid.UUID]*appnet.RawTCPForwardConn, error)
}

// Diagnostics is pings, bandwidth tests and probes.
type Diagnostics interface {
	DialPing(config PingConfig) error
	Ping(config PingConfig) ([]time.Duration, error)
	PingOnce(config PingConfig) (time.Duration, error)
	StopPing(pk cipher.PubKey) error
	StopAllPings() (int, []string, error)
	DialDmsgPing(pk cipher.PubKey) error
	DialDmsgPingViaServer(pk cipher.PubKey, serverPK cipher.PubKey) error
	DmsgPing(conf PingConfig) ([]time.Duration, error)
	DmsgPingOnce(conf PingConfig) (time.Duration, error)
	StopDmsgPing(pk cipher.PubKey) error
	GetDmsgPingServerPK(pk cipher.PubKey) (cipher.PubKey, error)
	GetRemoteDmsgServers(pk cipher.PubKey) ([]cipher.PubKey, error)
	GetPreferredDmsgServer(remotePK cipher.PubKey) (cipher.PubKey, error)
	BandwidthTest(conf BandwidthTestConfig) (BandwidthResult, error)
	DmsgBandwidthTest(conf BandwidthTestConfig) (BandwidthResult, error)
	TestVisor(config PingConfig) ([]TestResult, error)
	DmsgProbe(pk cipher.PubKey, port uint16) (bool, error)
	DmsgProbeReason(pk cipher.PubKey, port uint16) (bool, string, error)
	DmsgProbeViaServer(pk cipher.PubKey, port uint16, serverPK cipher.PubKey) (bool, error)
	SkynetProbe(pk cipher.PubKey, port uint16) (bool, error)
}

// Dmsg is the visor's dmsg client and the requests it makes over dmsg and skynet.
type Dmsg interface {
	DmsgPortHits() []dmsg.PortHit
	DmsgPtyExec(args DmsgPtyExecArgs) (*pty.CommandExecResult, error)
	DMSGClientReady() (bool, error)
	DMSGServers() ([]DMSGServerInfo, error)
	// LAN DMSG server
	SetLANDmsgServer(LANDmsgServerInfo) error
	DialDmsgRPC(pk cipher.PubKey) (net.Conn, error)
	DmsgHTTP(req DmsgHTTPRequest) (*DmsgHTTPResponse, error)
	SkynetHTTP(req SkynetHTTPRequest) (*SkynetHTTPResponse, error)
	VisorSCP(req VisorSCPRequest) error
	VisorSCPCancel(id string) error
	VisorSCPProgress(id string) (*VisorSCPTransferred, error)
	VisorSCPTree(req VisorSCPTreeRequest) (*VisorSCPTreeResult, error)
	VisorCat(req VisorCatRequest) (*VisorCatResponse, error)
	DmsgConnectAll() (*DmsgConnectAllResult, error)
	SetDmsgSessionsCount(count int) (*DmsgConnectAllResult, error)
	DmsgSessions() (*DmsgClientSessions, error)
	DmsgConverge(carriers []string) (*DmsgConvergeResult, error)
	// DMSG diagnostics
	DmsgPorterStats() (*DmsgPorterStatus, error)
	DmsgPorterReset() (*DmsgPorterStatus, error)
	DmsgPorterDiag() (*netutil.EphemeralDiagResult, error)
	DmsgReconnect() (int, error)
	DmsgSetMinSessions(n int) error
	// NetworkMoved makes the visor refresh its public IP, NAT class, LAN
	// addresses and every registration, as after a move to another network.
	NetworkMoved(reason string) error
	// NetworkSet changes the network policy (transport.network) live.
	NetworkSet(in NetworkSettings) error
	// NetworkEvent takes an app's report of a network change or of the
	// network becoming metered or not.
	NetworkEvent(ev NetworkEvent) error
}

// Routing is routes, route groups, their multiplexing and the router's settings.
type Routing interface {
	SetExistingTPOnly(enabled bool) error
	SetForceLocalRoutes(enabled bool) error
	GetRouterSettings() (RouterSettings, error)
	SetRouterSettings(s RouterSettings) error
	SetMuxMode(mode string) error
	SetMuxCap(n int) error
	SetMuxWidth(n int) error
	SetMuxStandby(n int) error
	RoutingRules() ([]routing.Rule, error)
	RoutingRule(key routing.RouteID) (routing.Rule, error)
	SaveRoutingRule(rule routing.Rule) error
	RemoveRoutingRule(key routing.RouteID) error
	RouteGroups() ([]RouteGroupInfo, error)
	RoutingStats() (routing.RoutingTableStats, error)
	// RoutingPolicies returns the visor-wide default policy and per-app overrides, an empty
	// struct when none are configured.
	RoutingPolicies() (*RoutingPoliciesSummary, error)
	// RouteGroupMuxInfo returns per-leg byte, packet and latency counters for every active
	// route group of the app, empty when nothing is dialed.
	RouteGroupMuxInfo(appName string) ([]MuxRouteGroupInfo, error)
	ActiveRoutes() ([]AppRouteStatus, error)
	AddMuxRoute(appName string, fwd, rev []routing.Hop, srcPort uint16) error
	GrowMuxRoute(appName string, target, minHops int, srcPort uint16) (int, error)
	// GrowMuxFromPool adds `legs` mux legs to the app's tunnel from the plans of its standby
	// tunnels to the same exit, falling back to GrowMuxRoute's route finder.
	GrowMuxFromPool(appName string, legs, minHops int, srcPort uint16) (int, error)
	RemoveMuxRoute(appName string, tpID uuid.UUID, srcPort uint16) error
	// SetMuxDirection pins ("default", "flipped") or releases ("auto") the direction to leg
	// class mapping on all of the app's directional route groups, coordinated with the peer.
	SetMuxDirection(appName, mode string) error
	// AddMuxRouteForward is AddMuxRoute with the reverse direction dropped:
	// the leg adds UPSTREAM send capacity only (`proxy mux add --forward-only`).
	AddMuxRouteForward(appName string, fwd, rev []routing.Hop, srcPort uint16) error
	// SetMuxWeights, ClearMuxWeights and MuxWeights are the operator's per-leg send-weight
	// override on one route group (WeightModeExplicit). Clearing returns to ECF.
	SetMuxWeights(appName string, weights map[string]float64, srcPort uint16) (router.MuxWeightsView, error)
	ClearMuxWeights(appName string, srcPort uint16) (router.MuxWeightsView, error)
	MuxWeights(appName string, srcPort uint16) (router.MuxWeightsView, error)
	// RouteGroupMuxNegotiated reports, per route group, the capabilities the
	// two ends negotiated and the send-window shape this end is applying.
	RouteGroupMuxNegotiated(appName string) ([]router.MuxNegotiated, error)
	// RehomeTunnelLeg moves a standby tunnel's chain into an active tunnel as a mux leg with no
	// setup-node dial. Ports are the dst_port from `proxy mux info`.
	RehomeTunnelLeg(appName string, targetPort, standbyPort uint16) error
	// GetRouterDialSettings and SetRouterDialSettings cover dial-time router knobs such as
	// ranking priors, candidate counts, warm-plan cache and preferred peers.
	GetRouterDialSettings() (RouterDialSettings, error)
	SetRouterDialSettings(RouterDialSettings) error
	ServiceHealth() ([]ServiceHealthEntry, error)
	FetchServiceData(service, path string) ([]byte, error)
	SetMinHops(uint16) error
	GetMinHops() (uint16, error)
	SetCalculateRoutes(enabled bool) error
	GetCalculateRoutes() (bool, error)
	GetRouteSetupNodesSorted() ([]cipher.PubKey, error)
	GetRSNHealth() ([]NodeHealth, error)
	// Embedded Route Setup Node (RSN) stats
	RouteSetupStats() (*setupmetrics.StatsSnapshot, error)
	ResetRouteSetupStats() error
}

// Transports is the visor's transports, transport discovery and transport setup.
type Transports interface {
	TransportTypes() ([]string, error)
	Transports(types []string, pks []cipher.PubKey, logs bool) ([]*TransportSummary, error)
	Transport(tid uuid.UUID) (*TransportSummary, error)
	AddTransport(remote cipher.PubKey, tpType string, timeout time.Duration, label string, noRegister bool, skipLatencyProbe bool) (*TransportSummary, error)
	SetSTCPAddr(pk cipher.PubKey, addr string) error
	RemoveTransport(tid uuid.UUID) error
	RemoveAllTransports() error
	SetPublicAutoconnect(pAc bool) error
	SetIsPublic(public bool) error
	GetIsPublic() bool
	LocalTransportStats() (*LocalTransportStatsResponse, error)
	VisorCharts(args VisorChartsArgs) (*VisorCharts, error)
	LocalUptimeStats(args LocalUptimeArgs) (*LocalUptimeResponse, error)
	StartPublicAutoconnect() error
	StopPublicAutoconnect() error
	PublicAutoconnectStatus() (bool, error)
	GetPersistentTransports() ([]transport.PersistentTransports, error)
	SetPersistentTransports([]transport.PersistentTransports) error
	GetTransportLogs(days int) ([]TransportLogEntry, error)
	DiscoverTransportsByPK(pk cipher.PubKey) ([]*transport.Entry, error)
	DiscoverTransportByID(id uuid.UUID) (*transport.Entry, error)
	// Embedded Transport Setup Node (TPS) controls
	TPSStatus() (*TPSStatus, error)
	TPSAddTransport(targetPK, remotePK cipher.PubKey, tpType string) (*TPSTransportResponse, error)
	TPSRemoveTransport(targetPK cipher.PubKey, tpID uuid.UUID) error
	TPSGetTransports(targetPK cipher.PubKey) ([]TPSTransportResponse, error)
	// External TPS operations (dial external TPS over dmsg)
	GetTransportSetupNodes() ([]cipher.PubKey, error)
	GetTransportSetupNodesSorted() ([]cipher.PubKey, error)
	GetTPSHealth() ([]NodeHealth, error)
	TPSExternalHealthCheck(tpsPK cipher.PubKey) error
	TPSExternalAddTransport(tpsPK, targetPK, remotePK cipher.PubKey, tpType string) (*TPSTransportResponse, error)
	TPSExternalGetTransports(tpsPK, targetPK cipher.PubKey) ([]TPSTransportResponse, error)
}

// UIServerStatus contains the status of the UI server.
type UIServerStatus struct {
	Running   bool   `json:"running"`
	LocalAddr string `json:"local_addr,omitempty"`
	DmsgPort  uint16 `json:"dmsg_port,omitempty"`
}

// EmbeddedProxyInfo describes one in-process resolving proxy (dmsgweb or skynetweb).
type EmbeddedProxyInfo struct {
	// Enabled is the config flag, Running the observed state. They differ briefly during Start
	// and Stop or while a dependency bootstraps.
	Enabled bool `json:"enabled"`
	// Running is true once the resolver goroutine has been spawned.
	Running bool `json:"running"`
	// DomainSuffix is the TLD matched by the resolver (e.g. ".dmsg").
	DomainSuffix string `json:"domain_suffix,omitempty"`
	// SocksAddr is the localhost SOCKS5 listener (e.g. "127.0.0.1:4445").
	// Empty when disabled or when Config.ProxyPort is 0.
	SocksAddr string `json:"socks_addr,omitempty"`
	// UpstreamSOCKS is the configured fallthrough, empty for direct.
	UpstreamSOCKS string `json:"upstream_socks,omitempty"`
	// UpstreamRules are the per-domain upstreams, longest suffix first.
	UpstreamRules []proxyroute.Rule `json:"upstream_rules,omitempty"`
	// Stats is the cumulative request counter snapshot. Zero-valued
	// when the resolver has never been constructed.
	Stats *EmbeddedProxyStats `json:"stats,omitempty"`
}

// EmbeddedProxyStats is a stats snapshot of dmsgweb and skynetweb, duplicating their
// StatsSnapshot shapes so the RPC stays decoupled from internal types.
type EmbeddedProxyStats struct {
	StartedAt     time.Time  `json:"started_at,omitempty"`
	UptimeSec     int64      `json:"uptime_sec,omitempty"`
	TotalRequests uint64     `json:"total_requests"`
	Successful    uint64     `json:"successful"`
	Failed        uint64     `json:"failed"`
	Active        int64      `json:"active"`
	LastRequestAt *time.Time `json:"last_request_at,omitempty"`
	LastSuccessAt *time.Time `json:"last_success_at,omitempty"`
	LastFailureAt *time.Time `json:"last_failure_at,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
}

// EmbeddedProxiesStatus bundles every in-process resolving proxy, as separate fields so the
// UI can hard-code each toggle.
type EmbeddedProxiesStatus struct {
	DmsgWeb       *EmbeddedProxyInfo   `json:"dmsg_web,omitempty"`
	SkynetWeb     *EmbeddedProxyInfo   `json:"skynet_web,omitempty"`
	SkymailBridge *EmbeddedSkymailInfo `json:"skymail_bridge,omitempty"`
}

// EmbeddedSkymailInfo is the in-process SMTP bridge's snapshot. It is separate because the
// listener is SMTP, not SOCKS5, with no upstream SOCKS.
type EmbeddedSkymailInfo struct {
	Enabled bool   `json:"enabled"`
	Running bool   `json:"running"`
	Addr    string `json:"addr,omitempty"`
	Mode    string `json:"mode,omitempty"`
	Suffix  string `json:"suffix,omitempty"`
}

// TPSStatus contains the status of the embedded Transport Setup Node.
type TPSStatus struct {
	Enabled bool          `json:"enabled"`
	PubKey  cipher.PubKey `json:"pub_key,omitempty"`
}

// TPSTransportResponse contains information about a transport managed by TPS.
type TPSTransportResponse struct {
	ID     uuid.UUID     `json:"id"`
	Local  cipher.PubKey `json:"local"`
	Remote cipher.PubKey `json:"remote"`
	Type   string        `json:"type"`
}

// Overview provides a range of basic information about a Visor.
type Overview struct {
	PubKey          cipher.PubKey         `json:"local_pk"`
	BuildInfo       *buildinfo.Info       `json:"build_info"`
	AppProtoVersion string                `json:"app_protocol_version"`
	Apps            []*appserver.AppState `json:"apps"`
	Transports      []*TransportSummary   `json:"transports"`
	RoutesCount     int                   `json:"routes_count"`
	LocalIP         string                `json:"local_ip"`
	PublicIP        string                `json:"public_ip"`
	SymmetricNAT    bool                  `json:"is_symmetic_nat"`
	// NATType is the STUN NAT type found once at startup, so `cli visor ip` need not re-run STUN.
	NATType             string          `json:"nat_type,omitempty"`
	CountryCode         string          `json:"country_code,omitempty"`
	RegionName          string          `json:"region_name,omitempty"`
	CityName            string          `json:"city_name,omitempty"`
	Latitude            float64         `json:"latitude,omitempty"`
	Longitude           float64         `json:"longitude,omitempty"`
	Hypervisors         []cipher.PubKey `json:"hypervisors"`
	ConnectedHypervisor []cipher.PubKey `json:"connected_hypervisor"`
	// Hostname is the OS hostname, the UI's fallback label. It is empty if os.Hostname fails,
	// as in some sandboxes.
	Hostname string `json:"hostname,omitempty"`
}

// RoundTripSample is one timed round trip and when it was taken.
type RoundTripSample struct {
	RoundTrip  time.Duration `json:"round_trip"`
	MeasuredAt time.Time     `json:"measured_at"`
}

// Summary provides detailed info including overview and health of the visor.
type Summary struct {
	Overview    *Overview         `json:"overview"`
	Health      *HealthInfo       `json:"health"`
	Uptime      float64           `json:"uptime"`
	Routes      []RoutingRuleResp `json:"routes"`
	RouteGroups []RouteGroupInfo  `json:"route_groups,omitempty"`
	Hypervisor  bool              `json:"is_hypervisor,omitempty"`
	// HypervisorAddr is the host:port of the hypervisor UI (v.conf.Hypervisor.HTTPAddr), empty
	// when this visor hosts none.
	HypervisorAddr string                         `json:"hypervisor_addr,omitempty"`
	DmsgStats      *dmsgtracker.DmsgClientSummary `json:"dmsg_stats"`
	// HypervisorRoundTrip is the hypervisor's own timing of a small RPC to
	// this visor, nil until the first sample. DmsgStats can be shared by visors.
	HypervisorRoundTrip  *RoundTripSample `json:"hypervisor_round_trip,omitempty"`
	ConnectedDmsgServers []string         `json:"connected_dmsg_servers"` // Deprecated: use DMSGServers instead
	DMSGServers          []DMSGServerInfo `json:"dmsg_servers"`           // Connected DMSG servers with latencies
	// DmsgRelays is the visors this visor reaches dmsg through as a relay
	// (skynet carrier sessions). They are not dmsg servers.
	DmsgRelays []string `json:"dmsg_relays,omitempty"`
	Online     bool     `json:"online"`
	// State is one of the alerts.State values for a managed visor, as
	// HVVisorEntry.State.
	State string `json:"state,omitempty"`
	// OfflineSince is set on cached summaries served when the live RPC fails, nil when online.
	OfflineSince *time.Time `json:"offline_since,omitempty"`
	// LastSeenAt is the last successful live summary fetch, set on fresh and cached responses.
	// It is nil only when never seen.
	LastSeenAt           *time.Time                       `json:"last_seen_at,omitempty"`
	MinHops              uint16                           `json:"min_hops"`
	PersistentTransports []transport.PersistentTransports `json:"persistent_transports"`
	RewardAddress        string                           `json:"reward_address"`
	// RewardEligible is the reward system's verdict on the last survey push. False means
	// rejected, nil means no verdict (never pushed or no reward address).
	RewardEligible         *bool  `json:"reward_eligible,omitempty"`
	RewardIneligibleReason string `json:"reward_ineligible_reason,omitempty"`
	BuildTag               string `json:"build_tag"`
	ConfigVersion          string `json:"config_version"`
	PublicAutoconnect      bool   `json:"public_autoconnect"`
	Public                 bool   `json:"is_public"`
	// Load is a resource snapshot (load, mem %, disk %) for `hv ls --load`, omitempty since
	// older visors do not send it.
	Load *LoadStats `json:"load,omitempty"`
	// Connectivity is whether the visor can reach the skywire network, nil
	// from visors older than the field.
	Connectivity *Connectivity `json:"connectivity,omitempty"`
}

// HealthInfo is the visor's services health. ServicesHealth is "healthy" only when all
// subsystems are, else "connecting", and the other fields show the blocker.
type HealthInfo struct {
	ServicesHealth         string `json:"services_health"`
	UptimeTrackerHealth    string `json:"uptime_tracker_health,omitempty"`
	AutoconnectHealth      string `json:"autoconnect_health,omitempty"`
	TransportabilityHealth string `json:"transportability_health,omitempty"`
}

// DmsgPtyExecArgs is the request for API.DmsgPtyExec, with RemotePort default 22. Scheme
// "dmsg" skips skynet, whose dial can block past ctx so dmsg is never tried.
type DmsgPtyExecArgs struct {
	RemotePK   cipher.PubKey
	RemotePort uint16
	Req        pty.CommandExecReq
	// Scheme is "" (MultiDialer), "dmsg", "skynet" or "tcp" (direct-TCP pty at Addr). Unknown
	// values are an error, not a fallback.
	Scheme string
	// Addr is the host:port of the direct-TCP listener for Scheme "tcp".
	Addr string
}

// UptimeHistoryArgs is the request for API.UptimeHistory. All optional: empty Since reads all
// retained, zero Limit returns all rows, IncludeTimeline=false skips the bytes.
type UptimeHistoryArgs struct {
	Since           time.Time
	Limit           int
	IncludeTimeline bool
	// TimelineDate, when set with IncludeTimeline, returns the bitmap
	// for that UTC date instead of today.
	TimelineDate time.Time
}

// UptimeHistoryResponse carries the current session and retained Sessions, oldest first.
// Timeline is the 36-byte, 288-slot bitmap for TimelineDate.
type UptimeHistoryResponse struct {
	Current      serviceuptime.SessionRecord   `json:"current"`
	Sessions     []serviceuptime.SessionRecord `json:"sessions"`
	Timeline     []byte                        `json:"timeline,omitempty"`
	TimelineDate string                        `json:"timeline_date,omitempty"`
}

// RuntimeStatsInfo carries Go runtime statistics for the visor process.
type RuntimeStatsInfo struct {
	NumGoroutine int    `json:"num_goroutine"`
	NumCPU       int    `json:"num_cpu"`
	GOMAXPROCS   int    `json:"gomaxprocs"`
	GoVersion    string `json:"go_version"`
	// Memory stats in bytes
	MemAlloc      uint64 `json:"mem_alloc"`
	MemTotalAlloc uint64 `json:"mem_total_alloc"`
	MemSys        uint64 `json:"mem_sys"`
	MemHeapAlloc  uint64 `json:"mem_heap_alloc"`
	MemHeapSys    uint64 `json:"mem_heap_sys"`
	NumGC         uint32 `json:"num_gc"`
}

// RouteHopInfo contains detailed information about a single hop in a route.
type RouteHopInfo struct {
	TpID   string
	From   string
	To     string
	TpType string
}

// PingConfig use as configuration for ping command
type PingConfig struct {
	PK          cipher.PubKey
	Tries       int
	PcktSize    int
	PubVisCount int
	LocalRoute  bool           // Skip route finder and use local route calculation
	TransportID string         // Optional: use specific transport (skips route calculation)
	ForwardHops []RouteHopInfo // Optional: explicit forward route (skips route calculation)
	ReverseHops []RouteHopInfo // Optional: explicit reverse route (skips route calculation)
	// RouteIndex picks one of several parallel routes to a peer (0 is the single route), so mux
	// pings do not overwrite each other's conns. See PingRouteRef.
	RouteIndex int
	// MinHops, when above 0, overrides routing.min_hops for this dial, so the direct transport
	// fast path cannot short-circuit a multihop measurement.
	MinHops int
	// SetupTimeout overrides DialPing's 30s default when above 0, because setup through 4 or
	// more hops can take 30-120s.
	SetupTimeout time.Duration
	// Timeout bounds one PingOnce round trip (0 = 10s), so a stuck probe cannot outlive the
	// measurement.
	Timeout time.Duration
}

// TestResult type of test result
type TestResult struct {
	PK     string
	Max    string
	Min    string
	Mean   string
	Status string
}

// ProxyTestConfig configures proxy testing
type ProxyTestConfig struct {
	Servers []cipher.PubKey `json:"servers"`  // Proxy servers to test
	TestURL string          `json:"test_url"` // URL to fetch through proxy (default from deployment.Prod.GeoIP)
	Timeout time.Duration   `json:"timeout"`  // Timeout per test (default: 30s)
}

// ProxyTestResult contains the result of a single proxy test
type ProxyTestResult struct {
	PK       string `json:"pk"`       // Proxy server public key
	Status   string `json:"status"`   // "OK", "FAIL", "TIMEOUT"
	Duration int64  `json:"duration"` // Duration in milliseconds
	IP       string `json:"ip"`       // IP returned by test
	Location string `json:"location"` // Geo location (City, Country)
	Error    string `json:"error"`    // Error message if failed
}

// AppRouteStatus combines route status with the app that owns it.
type AppRouteStatus struct {
	AppName string             `json:"app_name"`
	Route   router.RouteStatus `json:"route"`
}

// ServiceHealthEntry represents the health status of a deployment service.
type ServiceHealthEntry struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	Status    string `json:"status"`
	Version   string `json:"version,omitempty"`
	Error     string `json:"error,omitempty"`
	LatencyMs int64  `json:"latency_ms"`
	Transport string `json:"transport,omitempty"` // "dmsg" or "http"
	// IP is a DMSG server's public ip:port from dmsg-discovery all_servers. Only DMSG servers
	// have one.
	IP string `json:"ip,omitempty"`
}

// PortDetail type of port details
type PortDetail struct {
	Port string
	Type string
}

// DMSGServerInfo contains information about a connected DMSG server including latency.
type DMSGServerInfo struct {
	PK      cipher.PubKey `json:"pk"`
	Latency time.Duration `json:"latency"` // Round-trip latency via self-ping, 0 if not measured
	// Carrier is the session transport (tcp, ws, wt, quic) and Protocol its label. Both are
	// empty when the session cannot be matched.
	Carrier  string `json:"carrier,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	// Streams is the open mux streams on the session, 0 meaning idle and reapable above
	// min_sessions. -1 means unmeasurable (quic or unmatched), which the reaper counts as busy.
	Streams int `json:"streams"`
}

// DmsgClientSessions lists every dmsg client in the visor and its server sessions. Embedded
// RSN and TPS use separate keys, so their sessions differ from the main visor's.
type DmsgClientSessions struct {
	Main           *DmsgClientSessionInfo `json:"main,omitempty"`
	RouteSetup     *DmsgClientSessionInfo `json:"route_setup,omitempty"`
	TransportSetup *DmsgClientSessionInfo `json:"transport_setup,omitempty"`
}

// DmsgClientSessionInfo is one dmsg client's current session state.
type DmsgClientSessionInfo struct {
	PK      cipher.PubKey   `json:"pk"`
	Role    string          `json:"role"` // "main" | "route_setup" | "transport_setup"
	Count   int             `json:"count"`
	Servers []cipher.PubKey `json:"servers"`
	// Sessions is the same servers with each one's protocol, parallel to Servers and sorted
	// alike so Servers consumers keep working.
	Sessions []DmsgServerSession `json:"sessions,omitempty"`
	// RelayPeers are the current relay nominees for skynet-carried sessions. RelayClients are
	// peers attached to this visor's relay acceptor.
	RelayPeers   []cipher.PubKey `json:"relay_peers,omitempty"`
	RelayClients []cipher.PubKey `json:"relay_clients,omitempty"`
}

// DmsgServerSession is one active dmsg-server session and the protocol the
// local client used to reach it.
type DmsgServerSession struct {
	PK cipher.PubKey `json:"pk"`
	// Carrier is the raw dmsg carrier: tcp | ws | wt | quic, or skynet for a
	// relay session to a visor.
	Carrier string `json:"carrier"`
	// Protocol is a human-readable label distinguishing ws from wss:
	// tcp | ws | wss | webtransport | quic.
	Protocol string `json:"protocol"`
	// Address is the endpoint the carrier dialed (host:port or ws(s)://…).
	Address string `json:"address,omitempty"`
	// Streams is the number of open mux streams on this session (0 = idle,
	// -1 = unmeasurable/quic). Same count the idle-session reaper uses.
	Streams int `json:"streams"`
}

// DmsgHTTPRequest represents an HTTP request to be made over dmsg
type DmsgHTTPRequest struct {
	URL    string            `json:"url"`
	Method string            `json:"method"`
	Header map[string]string `json:"header,omitempty"`
	Body   []byte            `json:"body,omitempty"`
}

// DmsgHTTPResponse represents an HTTP response received over dmsg
type DmsgHTTPResponse struct {
	StatusCode int               `json:"status_code"`
	Status     string            `json:"status"`
	Header     map[string]string `json:"header,omitempty"`
	Body       []byte            `json:"body,omitempty"`
}

// SkynetHTTPRequest represents an HTTP request to make over skynet.
type SkynetHTTPRequest struct {
	PK     cipher.PubKey     `json:"pk"`
	Port   uint16            `json:"port"`
	Path   string            `json:"path"`
	Method string            `json:"method"`
	Header map[string]string `json:"header,omitempty"`
	Body   []byte            `json:"body,omitempty"`
}

// SkynetHTTPResponse represents an HTTP response received over skynet.
type SkynetHTTPResponse struct {
	StatusCode int               `json:"status_code"`
	Status     string            `json:"status"`
	Header     map[string]string `json:"header,omitempty"`
	Body       []byte            `json:"body,omitempty"`
}

// VisorSCPDirection enumerates the two scp transfer directions.
const (
	// VisorSCPUpload pushes a local file to the remote host's rootDir.
	VisorSCPUpload = "upload"
	// VisorSCPDownload pulls a file from the remote host's rootDir
	// into a local path.
	VisorSCPDownload = "download"
)

// VisorSCPTransport values are the transports for dialing the peer's dmsgscp host, which is
// on dmsg and skynet at the same port.
const (
	// VisorSCPTransportDmsg dials peer:port over dmsg.
	VisorSCPTransportDmsg = "dmsg"
	// VisorSCPTransportSkynet dials peer:port over the skywire router (appnet TypeSkynet),
	// keeping the bytes off the dmsg overlay.
	VisorSCPTransportSkynet = "skynet"
	// VisorSCPTransportAuto tries skynet for up to 5 seconds, then dmsg.
	VisorSCPTransportAuto = "auto"
)

// VisorSCPRequest is a peer file transfer run inside the visor, which has the resolvers a
// standalone CLI lacks. Local files are on the visor host's filesystem.
type VisorSCPRequest struct {
	// ID names the transfer for VisorSCPCancel and VisorSCPProgress. Empty
	// means neither works.
	ID string `json:"id,omitempty"`
	// RemotePK is the peer's visor PK. The peer must have a dmsgscp
	// host bound and the caller's PK on the host's whitelist.
	RemotePK cipher.PubKey `json:"remote_pk"`
	// Port is the peer's dmsgscp port (same for both transports —
	// dmsgscp.DefaultPort is 23).
	Port uint16 `json:"port"`
	// Direction is VisorSCPUpload or VisorSCPDownload.
	Direction string `json:"direction"`
	// LocalPath is the path on the visor host's filesystem. For an
	// upload it's the source; for a download it's the destination.
	LocalPath string `json:"local_path"`
	// RemotePath is relative to the peer's rootDir. The peer rejects absolute paths and `..`.
	RemotePath string `json:"remote_path"`
	// Transport is VisorSCPTransportDmsg, VisorSCPTransportSkynet or VisorSCPTransportAuto.
	// Empty defaults to dmsg.
	Transport string `json:"transport,omitempty"`
	// Timeout bounds the whole transfer (dial + scp protocol +
	// payload). Zero falls back to a 5-minute default.
	Timeout time.Duration `json:"timeout,omitempty"`
}

// VisorSCPTransferred is how far a running VisorSCP or VisorSCPTree transfer
// is.
type VisorSCPTransferred struct {
	Copied int64 `json:"copied"`
	// Size is the size of all files, and 0 until the payload starts.
	Size int64 `json:"size"`
	// File is the running file of a VisorSCPTree, the FileNumber-th of Files.
	File       string `json:"file,omitempty"`
	FileNumber int    `json:"file_number,omitempty"`
	Files      int    `json:"files,omitempty"`
}

// VisorSCPTreeRequest is a VisorSCPRequest for several files, folders and
// wildcards.
type VisorSCPTreeRequest struct {
	// ID, RemotePK, Port, Direction, Transport and Timeout are as in
	// VisorSCPRequest. Timeout is for each connection and for a stall.
	ID        string        `json:"id,omitempty"`
	RemotePK  cipher.PubKey `json:"remote_pk"`
	Port      uint16        `json:"port"`
	Direction string        `json:"direction"`
	Transport string        `json:"transport,omitempty"`
	Timeout   time.Duration `json:"timeout,omitempty"`
	// Sources are paths or wildcard patterns on the side that is copied from.
	Sources []string `json:"sources"`
	// Destination is the name of the copy, or the folder to copy into when it
	// exists as one, ends with a slash, or there is more than one thing to copy.
	Destination string `json:"destination"`
	// Recursive copies folders.
	Recursive bool `json:"recursive,omitempty"`
}

// VisorSCPTreeResult is what a VisorSCPTree did.
type VisorSCPTreeResult struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
	// Skipped names links to folders, devices and the like.
	Skipped []string `json:"skipped,omitempty"`
	// Failed says for each path that was not copied why.
	Failed []string `json:"failed,omitempty"`
}

// VisorCatMode enumerates the two cat operation modes.
const (
	// VisorCatModeDial opens a stream to (RemotePK, Port) and exposes it to the CLI as a
	// 127.0.0.1 TCP listener that the visor splices.
	VisorCatModeDial = "dial"
	// VisorCatModeListen opens a one-shot listener on Port (dmsg and skynet), checks the first
	// stream against the dmsgscp whitelist and splices it to a loopback.
	VisorCatModeListen = "listen"
)

// VisorCatTransport values match VisorSCP's, so --transport means the same in both.
const (
	// VisorCatTransportDmsg dials/listens over dmsg.
	VisorCatTransportDmsg = "dmsg"
	// VisorCatTransportSkynet dials/listens over the skywire router
	// (appnet.TypeSkynet).
	VisorCatTransportSkynet = "skynet"
	// VisorCatTransportAuto tries skynet for up to 5 seconds, then dmsg.
	VisorCatTransportAuto = "auto"
)

// VisorCatRequest is a stream splice the visor performs. Data flows over a 127.0.0.1 TCP
// listener, never over the local RPC.
type VisorCatRequest struct {
	// Mode is VisorCatModeDial or VisorCatModeListen.
	Mode string `json:"mode"`
	// RemotePK is the peer PK, required in dial mode. Listen mode ignores it and accepts any PK
	// the dmsgscp whitelist authorizes.
	RemotePK cipher.PubKey `json:"remote_pk,omitempty"`
	// Port is the remote port to dial in dial mode, or the local
	// port to listen on in listen mode.
	Port uint16 `json:"port"`
	// Transport is VisorCatTransportDmsg, VisorCatTransportSkynet or VisorCatTransportAuto.
	// Empty defaults to dmsg.
	Transport string `json:"transport,omitempty"`
	// Timeout bounds the dial or accept wait plus the splice. Zero means 60s dial, 5m listen.
	Timeout time.Duration `json:"timeout,omitempty"`
	// Routes opens N parallel skynet mux routes in dial mode, keeping byte order. Ignored for
	// dmsg and listen mode. 0 or 1 is a single route.
	Routes int `json:"routes,omitempty"`
	// ReplyWait is how long to wait for more of the reply after the input ended. Zero is the
	// default of netutil.Join and a negative value has no limit.
	ReplyWait time.Duration `json:"reply_wait,omitempty"`
}

// VisorCatResponse carries the 127.0.0.1 address the CLI dials to complete the splice.
type VisorCatResponse struct {
	// LocalAddr is "127.0.0.1:PORT" the CLI dials to bridge stdio.
	LocalAddr string `json:"local_addr"`
	// Transport is the network the dial went over, dmsg or skynet. Older
	// visors leave it empty.
	Transport string `json:"transport,omitempty"`
}

// FetchCXOArgs names the CXO feed and path to read from the visor's subscriber cache. A new
// feed needs a case in FetchCXO and a row in the CLI's mapping table.
type FetchCXOArgs struct {
	// Feed is one of: "tpd-metrics", "tpd-uptime".
	Feed string `json:"feed"`
	// Path is the TreeStore path inside the feed, e.g.
	// "metrics/days/7" or "uptimes/days/30".
	Path string `json:"path"`
}

// FetchCXOResult is the reply to FetchCXO. Hit is true for a cached payload, else Reason
// says why.
type FetchCXOResult struct {
	Hit        bool      `json:"hit"`
	Body       []byte    `json:"body,omitempty"`
	LastRootAt time.Time `json:"last_root_at,omitempty"`
	Reason     string    `json:"reason,omitempty"`
}

// CXORefreshArgs names the feed CXORefreshFeed forces a sync cycle on. Timeout caps the
// wait for the first Root, zero meaning 10s.
type CXORefreshArgs struct {
	Feed    string        `json:"feed"`
	Timeout time.Duration `json:"timeout,omitempty"`
}

const (
	// SupportedProtocolVersion is the app protocol version a visor reports.
	SupportedProtocolVersion = "0.1.0"
)

// AppSettings is an app's live tuning knobs, version and last applied version. Version !=
// Applied means a change is in flight until the next pull (5s default).
type AppSettings struct {
	AppName string           `json:"app_name"`
	Values  map[string]int64 `json:"values,omitempty"`
	// Text carries the LIST knobs (pool.exclude_pks, pool.require_tp_types),
	// whose payload is a comma-separated set of tokens rather than an int64.
	Text    map[string]string `json:"text,omitempty"`
	Version uint64            `json:"version"`
	Applied uint64            `json:"applied"`
}

// RuntimeLogsDelta is the entries newer than the caller's cursor, the new cursor and the
// count that aged out of the ring.
type RuntimeLogsDelta struct {
	// Entries is the JSON-encoded log lines (each is one full JSON
	// object, same shape returned by RuntimeLogs's array elements).
	Entries []string `json:"entries"`
	// Latest is the highest log_line currently buffered. Pass it as
	// `since` on the next call to receive only newly-arrived entries.
	Latest int64 `json:"latest"`
	// Dropped is the number of entries missed because the buffer wrapped, 0 when keeping up.
	Dropped int64 `json:"dropped"`
}

// NodeHealth represents the health status of a setup node.
type NodeHealth struct {
	PK          cipher.PubKey `json:"pk"`
	Healthy     bool          `json:"healthy"`
	LastChecked time.Time     `json:"last_checked"`
	LastError   string        `json:"last_error,omitempty"`
	Latency     time.Duration `json:"latency_ms"`
}

type NetworkViewResponse = netview.Response

// ARSelfEntry is one transport type of our AR registration. RemoteAddrV6 is set only with
// an IPv6 bind, and is empty on older AR servers.
type ARSelfEntry struct {
	Type         string   `json:"type"`                     // "stcpr", "sudph" or "wt"
	RemoteAddr   string   `json:"remote_addr,omitempty"`    // public IPv4 as AR sees the visor
	RemoteAddrV6 string   `json:"remote_addr_v6,omitempty"` // public IPv6 as AR sees the visor (#1525 Phase 4a)
	Port         string   `json:"port,omitempty"`           // listen port
	Addresses    []string `json:"addresses,omitempty"`      // local interface addresses the visor advertised
	// CertHash is the hex SHA-256 of the WebTransport certificate to pin, WT only. Empty from
	// older visors means "not said", not "not registered".
	CertHash string `json:"cert_hash,omitempty"`
	// CertHashNext is the hash of the certificate served after the next
	// rotation, pinned alongside CertHash. WT only; empty when not advertised.
	CertHashNext string `json:"cert_hash_next,omitempty"`
}

// ARSelfRegistration is the visor's own AR record, one entry per registered transport type,
// empty before any bind.
type ARSelfRegistration struct {
	Entries []ARSelfEntry `json:"entries,omitempty"`
	// Queried lists the types actually checked, to tell "not registered" from "never asked".
	// It is empty from older remote visors, where an absent type proves nothing.
	Queried []string `json:"queried,omitempty"`
}

// Profile is the RPC shape of a skychat profile. It is not an alias because it adds display
// fields (public key, data URI) the protocol type does not need.
type Profile struct {
	// PK is whose profile this is. The visor fills it from the key asked about, never from the
	// response body, which could name someone else's key.
	PK cipher.PubKey `json:"pk"`

	Name string `json:"name,omitempty"`

	// Avatar is the image as a data URI, limited by profile.MaxAvatarDim and MaxAvatarBytes.
	// The URI keeps the MIME type the visor actually decoded.
	Avatar string `json:"avatar,omitempty"`

	Updated time.Time `json:"updated,omitzero"`

	// Address is the canonical skychat:// form of this key.
	Address string `json:"address,omitempty"`
}

// ProfileSetArgs is the RPC input for ProfileSet.
type ProfileSetArgs struct {
	Name string `json:"name"`

	// Avatar is the new image as a data URI, as canvas.toDataURL() gives it, or raw base64.
	// Empty clears the avatar. See Clear to remove the profile.
	Avatar string `json:"avatar,omitempty"`

	// Clear removes the published profile entirely rather than saving an empty one.
	Clear bool `json:"clear,omitempty"`
}

// ForwardedPort describes a single forwarded port with its metadata.
type ForwardedPort struct {
	// Port is the DMSG/skynet port exposed to the network.
	Port int `json:"port"`
	// LocalPort is the TCP port on localhost to forward to. If zero,
	// defaults to Port (same port number locally and remotely).
	LocalPort     int             `json:"local_port,omitempty"`
	Label         string          `json:"label,omitempty"`
	Description   string          `json:"description,omitempty"`
	ShowOnLanding bool            `json:"show_on_landing"`
	Whitelist     []cipher.PubKey `json:"whitelist,omitempty"` // empty = accessible to all authenticated peers
	Skynet        bool            `json:"skynet"`              // forward over skynet (sky-forwarding server)
	DMSG          bool            `json:"dmsg"`                // forward over DMSG (service registry)
	// UDP makes this forward use datagrams over DatagramRouteGroup (#2607), with loss and no
	// head-of-line blocking. The listener binds UDP on EffectiveLocalPort().
	UDP bool `json:"udp,omitempty"`
	// ProxyAddr is an optional local address to reverse-proxy to. On port 80 it replaces the
	// visor's landing page.
	ProxyAddr string `json:"proxy_addr,omitempty"`
	// PreserveHost keeps the incoming Host header (port-80 proxy only) for backends that route
	// virtual hosts by it. False rewrites Host to the backend address.
	PreserveHost bool `json:"preserve_host,omitempty"`
	// InjectPK proxies HTTP, setting X-Skywire-Remote-PK and -Transport after stripping client
	// copies. HTTP only, and bind the backend to loopback. See skynet-website-auth.md.
	InjectPK bool `json:"inject_pk,omitempty"`
	// VisorPages serves the visor's own pages on this port instead of a local
	// service.
	VisorPages bool `json:"visor_pages,omitempty"`
	// ModelKeyFile makes this port answer POST /v1/messages for whitelisted peers with the key
	// in the file, so they need not hold it.
	ModelKeyFile string `json:"model_key_file,omitempty"`
	// Vhosts are sites on port 80 chosen by the request's Host, each a local
	// service reverse-proxied without Caddy. Set on the port 80 entry.
	Vhosts []Vhost `json:"vhosts,omitempty"`
	// HideSites keeps the sites served on port 80 off the landing page and
	// GET /.skywire/sites. They are still served. Set on the port 80 entry.
	HideSites bool `json:"hide_sites,omitempty"`
	// Peers are the keys that have used this port since the visor started.
	// ListForwardedPorts fills it, and a stored entry never holds it.
	Peers []ForwardedPortPeer `json:"peers,omitempty"`
}

// ForwardedPortPeer is a key that has used a forwarded port.
type ForwardedPortPeer struct {
	PK cipher.PubKey `json:"pk"`
	// Conns is how many connections it holds open now.
	Conns    int       `json:"conns"`
	LastSeen time.Time `json:"last_seen"`
}

// Vhost is a port-80 site for Host names as the resolving proxy rewrites them, such as
// "status" for status.<pk>.skynet.
type Vhost struct {
	Name      string          `json:"name"`
	Aliases   []string        `json:"aliases,omitempty"`
	ProxyAddr string          `json:"proxy_addr"`
	Whitelist []cipher.PubKey `json:"whitelist,omitempty"` // empty = everyone
	// PreserveHost passes the request's Host to the backend, as for a port 80
	// forward; by default the backend sees its own address.
	PreserveHost bool `json:"preserve_host,omitempty"`
	// VisorPages serves the visor's own pages under this name, without a backend.
	VisorPages bool `json:"visor_pages,omitempty"`
	// Sites are names the backend serves, linked from the landing page. A
	// catch-all to a local Caddy adds the ones Caddy reports.
	Sites []string `json:"sites,omitempty"`
}

// Names are the Host names v answers to, lower case.
func (v Vhost) Names() []string {
	out := []string{strings.ToLower(v.Name)}
	for _, a := range v.Aliases {
		out = append(out, strings.ToLower(a))
	}
	return out
}

// EffectiveLocalPort returns the local TCP port to forward to.
// Returns LocalPort if set, otherwise Port.
func (fp *ForwardedPort) EffectiveLocalPort() int {
	if fp.LocalPort > 0 {
		return fp.LocalPort
	}
	return fp.Port
}

// DialTarget returns where forwarded connections are proxied, ProxyAddr if set, else
// localhost:EffectiveLocalPort.
func (fp *ForwardedPort) DialTarget() string {
	if fp.ProxyAddr != "" {
		return fp.ProxyAddr
	}
	return fmt.Sprintf("localhost:%d", fp.EffectiveLocalPort())
}

// AddPtyWhitelistIn carries the PKs to merge into the visor's shared
// peer whitelist (a hypervisor pushing its own hypervisors).
type AddPtyWhitelistIn struct {
	PKs []cipher.PubKey
}

// SetHypervisorAuthIn is the argument of SetHypervisorAuth.
type SetHypervisorAuthIn struct {
	Enable  bool
	Persist bool
}

// StateSnapshotReq is the argument to StateSnapshotProjected: the subtree keys
// (see the StateSelect* constants) to build. Empty builds the full snapshot.
type StateSnapshotReq struct {
	Fields []string
}

// ConfigFieldChange reports one field's before/after from SetConfigFields.
type ConfigFieldChange struct {
	// Path is the dotted config path as the caller supplied it.
	Path string `json:"path"`
	// Old and New are the field's JSON values before and after.
	// Old is null when the path addressed an absent map key.
	Old json.RawMessage `json:"old"`
	New json.RawMessage `json:"new"`
	// Live is true when a running subsystem took the value; false
	// means it is on disk and applies at the next visor start.
	Live bool `json:"live"`
	// SkyenvKey is the skywire.conf variable the value was saved in.
	SkyenvKey string `json:"skyenv_key,omitempty"`
	// SkyenvMissing is true when the visor has a skywire.conf but no variable in
	// it holds this field.
	SkyenvMissing bool `json:"skyenv_missing,omitempty"`
}

// String renders one change the way `config set` prints it.
func (c ConfigFieldChange) String() string {
	state := "restart-required"
	if c.Live {
		state = "live"
	}
	if c.SkyenvKey != "" {
		state += ", saved as " + c.SkyenvKey + " in skywire.conf"
	}
	return fmt.Sprintf("%s: %s -> %s (%s)", c.Path, string(c.Old), string(c.New), state)
}

// SkyenvState is the visor's /etc/skywire.conf as a settings form needs it.
type SkyenvState struct {
	// Path is the file the visor resolved (SKYENV, else the OS default).
	Path string `json:"path"`
	// Exists is false before the first `skywire autoconfig` run creates it.
	Exists bool `json:"exists"`
	// Writable is whether this visor can edit the file. If not, a form should show the
	// `sudo skywire autoconfig --<flag>` command instead.
	Writable bool `json:"writable"`
	// Values holds the ACTIVE assignments only; a commented line means the
	// variable is at its default and is absent here.
	Values map[string]string `json:"values"`
	// Flags describes every autoconfig flag and the variable it writes.
	Flags []autoconfigcmd.Flag `json:"flags"`
}

// SkyenvRedacted is what Skyenv reports in place of a secret's value, and
// what SetSkyenv ignores when a form sends it back unchanged.
const SkyenvRedacted = "(set)"

// SkyenvSecret reports variables whose value never leaves the visor: Skyenv
// reports only that they are set.
func SkyenvSecret(key string) bool {
	switch key {
	case "SK", "DMSGWEBSK", "VPNROUTERPASSPHRASE":
		return true
	}
	return false
}

// SkyenvEdits is one SetSkyenv request, addressed by autoconfig flag name.
type SkyenvEdits struct {
	// Set maps a flag name (e.g. "ishv", "hvpks") to its value as the flag
	// would take it: "true"/"false", a number, or a comma-separated list.
	Set map[string]string `json:"set,omitempty"`
	// Unset lists flag names whose variable returns to its default.
	Unset []string `json:"unset,omitempty"`
}
