// Package visor pkg/visor/proxy_default_api.go c3-vis-core
// Generated from api.go. proxyDefaultAPI returns ErrProxyNotSupported or zero values.
// Regenerate with: go run /tmp/gen_proxy_stubs.go > pkg/visor/proxy_default_api.go
package visor

import (
	"encoding/json"
	"net"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/alerts"
	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/contacts"
	"github.com/skycoin/skywire/pkg/cxo/feedlist"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgasync"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/router/setupmetrics"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/skymail"
	"github.com/skycoin/skywire/pkg/skywireconfig/autoconfigcmd"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/visor/dmsgtracker"
	"github.com/skycoin/skywire/pkg/visor/logserver"
	"github.com/skycoin/skywire/pkg/visor/rewardconfig"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// Suppresses unused import warnings.
var _ = json.RawMessage(nil)
var _ net.Conn
var _ time.Duration
var _ uuid.UUID
var _ appcommon.LogStore
var _ = appnet.Addr{}
var _ appserver.AppState
var _ cipher.PubKey
var _ pty.CommandExecResult
var _ netutil.EphemeralDiagResult
var _ setupmetrics.Metrics
var _ routing.Rule
var _ servicedisc.Service
var _ transport.Entry
var _ dmsgtracker.DmsgClientSummary
var _ logserver.ServiceEntry
var _ visorconfig.Duration

type proxyDefaultAPI struct{}

func (proxyDefaultAPI) Overview() (*visorapi.Overview, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) Summary() (*visorapi.Summary, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) StateSnapshot() (*visorapi.StateSnapshot, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) StateSnapshotProjected(_ []string) (*visorapi.StateSnapshot, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) Health() (*visorapi.HealthInfo, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) StartupComplete() bool {
	return false
}

func (proxyDefaultAPI) EnableHypervisor() error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) DisableHypervisor() error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) EnableHypervisorPersist(_ bool) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) DisableHypervisorPersist(_ bool) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) HypervisorEnabled() bool {
	return false
}

func (proxyDefaultAPI) EnableHypervisorUIPersist(_ bool) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) DisableHypervisorUIPersist(_ bool) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetHypervisorAuthPersist(_, _ bool) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) HypervisorAuthEnabled() bool {
	return false
}

func (proxyDefaultAPI) HypervisorUIServing() bool {
	return false
}

func (proxyDefaultAPI) DmsgPortHits() []dmsg.PortHit {
	return nil
}

func (proxyDefaultAPI) Uptime() (float64, error) {
	return 0, ErrProxyNotSupported
}

func (proxyDefaultAPI) UptimeHistory(_ visorapi.UptimeHistoryArgs) (*visorapi.UptimeHistoryResponse, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) RuntimeStats() (*visorapi.RuntimeStatsInfo, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) GoroutineDump() (string, error) {
	return "", ErrProxyNotSupported
}

func (proxyDefaultAPI) Reload() error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) Shutdown() error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) RuntimeLogs() (string, error) {
	return "", ErrProxyNotSupported
}

func (proxyDefaultAPI) RuntimeLogsSince(_ int64) (visorapi.RuntimeLogsDelta, error) {
	return visorapi.RuntimeLogsDelta{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) HostStats() (*visorapi.HostStatsInfo, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) NetworkView() (*visorapi.NetworkViewResponse, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) SkychatPasswordIsSet() (bool, error) {
	return false, ErrProxyNotSupported
}

func (proxyDefaultAPI) SetSkychatPassword(_ string, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SkychatHTTP(_ visorapi.SkychatHTTPIn) (visorapi.SkychatHTTPOut, error) {
	return visorapi.SkychatHTTPOut{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) ClearSkychatPassword(_ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SkychatLocalAddr() (string, error) {
	return "", ErrProxyNotSupported
}

func (proxyDefaultAPI) RemoteVisors() ([]string, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgPtyExec(_ visorapi.DmsgPtyExecArgs) (*pty.CommandExecResult, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DMSGClientReady() (bool, error) {
	return false, ErrProxyNotSupported
}

func (proxyDefaultAPI) DMSGServers() ([]visorapi.DMSGServerInfo, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) Ports() (map[string]visorapi.PortDetail, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) SetRewardAddress(_ string) (string, error) {
	return "", ErrProxyNotSupported
}

func (proxyDefaultAPI) GetRewardAddress() (string, error) {
	return "", ErrProxyNotSupported
}

func (proxyDefaultAPI) DeleteRewardAddress() error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetLANDmsgServer(_ visorapi.LANDmsgServerInfo) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) App(_ string) (*appserver.AppState, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) Apps() ([]*appserver.AppState, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) AppCatalog() ([]visorapi.CatalogEntry, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) StartApp(_ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) StartAppWithMode(_ string, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetAppRoutingPolicy(_ string, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) AddApp(_ string, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) DeleteApp(_ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) RegisterApp(_ appcommon.ProcConfig) (appcommon.ProcKey, error) {
	return appcommon.ProcKey{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) DeregisterApp(_ appcommon.ProcKey) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) StopApp(_ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) KillApp(_ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetAppDetailedStatus(_ string, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetAppError(_ string, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) RestartApp(_ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetAutoStart(_ string, _ bool) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetAppWhitelist(_ string, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) AddPtyWhitelist(_ []cipher.PubKey) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) PtyWhitelist() (*visorapi.PtyWhitelist, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) PtyWhitelistEdit(_ string, _ []cipher.PubKey) (*visorapi.PtyWhitelist, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) SetAppPK(_ string, _ cipher.PubKey) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetAppSecure(_ string, _ bool) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetAppAddress(_ string, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetAppKillswitch(_ string, _ bool) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetAppNetworkInterface(_ string, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetAppDNS(_ string, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) DoCustomSetting(_ string, _ map[string]any) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetAppArgs(_ string, _ []string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) GetAppSettings(_ string) (visorapi.AppSettings, error) {
	return visorapi.AppSettings{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) SetAppSettings(_ string, _ map[string]int64, _ map[string]string) (visorapi.AppSettings, error) {
	return visorapi.AppSettings{}, ErrProxyNotSupported
}

// CutAppTunnel implements API.
func (proxyDefaultAPI) CutAppTunnel(_ string, _ uint16) (uint64, error) {
	return 0, ErrProxyNotSupported
}

func (proxyDefaultAPI) SetAppEnv(_ string, _ string, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetAppEnvBatch(_ string, _ map[string]string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetAppEnvFull(_ string, _ []string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetAppLauncherMode(_ string, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) AppHelp(_ string) (string, error) {
	return "", ErrProxyNotSupported
}

func (proxyDefaultAPI) AppFlags(_ string) (visorapi.AppFlags, error) {
	return visorapi.AppFlags{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) LogsSince(_ time.Time, _ string) ([]string, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) RecentAppLog(_, _ string) ([]string, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) GetAppStats(_ string) (appserver.AppStats, error) {
	return appserver.AppStats{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GetAppError(_ string) (string, error) {
	return "", ErrProxyNotSupported
}

func (proxyDefaultAPI) GetAppConnectionsSummary(_ string) ([]appserver.ConnectionSummary, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) StartVPNClient(_ cipher.PubKey) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) StartVPNClientWithMode(_ cipher.PubKey, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) StopVPNClient(_ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) VPNServers(_ string, _ string) ([]servicedisc.Service, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) StartSkysocksClient(_ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) StopSkysocksClients() error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) ProxyServers(_ string, _ string) ([]servicedisc.Service, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) TestProxy(_ visorapi.ProxyTestConfig) ([]visorapi.ProxyTestResult, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) SetExistingTPOnly(_ bool) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetForceLocalRoutes(_ bool) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) GetRouterSettings() (visorapi.RouterSettings, error) {
	return visorapi.RouterSettings{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) SetRouterSettings(_ visorapi.RouterSettings) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetMuxMode(_ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetMuxCap(_ int) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetMuxWidth(_ int) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetMuxStandby(_ int) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) TransportTypes() ([]string, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) Transports(_ []string, _ []cipher.PubKey, _ bool) ([]*visorapi.TransportSummary, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) Transport(_ uuid.UUID) (*visorapi.TransportSummary, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) AddTransport(_ cipher.PubKey, _ string, _ time.Duration, _ string, _ bool, _ bool) (*visorapi.TransportSummary, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) SetSTCPAddr(_ cipher.PubKey, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) RemoveTransport(_ uuid.UUID) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) RemoveAllTransports() error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetPublicAutoconnect(_ bool) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetIsPublic(_ bool) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) GetIsPublic() bool {
	return false
}

func (proxyDefaultAPI) GetRuntimeConfig() ([]byte, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) SetRuntimeConfig(_ []byte) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetConfigFields(_ map[string]json.RawMessage) ([]visorapi.ConfigFieldChange, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) LocalTransportStats() (*visorapi.LocalTransportStatsResponse, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) VisorCharts(_ visorapi.VisorChartsArgs) (*visorapi.VisorCharts, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) LocalUptimeStats(_ visorapi.LocalUptimeArgs) (*visorapi.LocalUptimeResponse, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) FetchCXO(_ visorapi.FetchCXOArgs) (*visorapi.FetchCXOResult, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) CXOStatus() ([]visorapi.FeedStatus, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) CXORefreshFeed(_ visorapi.CXORefreshArgs) (*visorapi.FeedStatus, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) GetConfigPath() (string, error) {
	return "", ErrProxyNotSupported
}

func (proxyDefaultAPI) StartPublicAutoconnect() error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) StopPublicAutoconnect() error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) PublicAutoconnectStatus() (bool, error) {
	return false, ErrProxyNotSupported
}

func (proxyDefaultAPI) GetPersistentTransports() ([]transport.PersistentTransports, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) SetPersistentTransports(_ []transport.PersistentTransports) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) GetTransportLogs(_ int) ([]visorapi.TransportLogEntry, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DiscoverTransportsByPK(_ cipher.PubKey) ([]*transport.Entry, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DiscoverTransportByID(_ uuid.UUID) (*transport.Entry, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) RoutingRules() ([]routing.Rule, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) RoutingRule(_ routing.RouteID) (routing.Rule, error) {
	return routing.Rule{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) SaveRoutingRule(_ routing.Rule) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) RemoveRoutingRule(_ routing.RouteID) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) RouteGroups() ([]visorapi.RouteGroupInfo, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) RoutingStats() (routing.RoutingTableStats, error) {
	return routing.RoutingTableStats{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) RoutingPolicies() (*visorapi.RoutingPoliciesSummary, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) AppDirectStreams(_ string) ([]transport.VStreamInfo, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) RouteGroupMuxInfo(_ string) ([]visorapi.MuxRouteGroupInfo, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) ActiveRoutes() ([]visorapi.AppRouteStatus, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) AddMuxRoute(_ string, _ []routing.Hop, _ []routing.Hop, _ uint16) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) GrowMuxRoute(_ string, _, _ int, _ uint16) (int, error) {
	return 0, ErrProxyNotSupported
}

func (proxyDefaultAPI) GrowMuxFromPool(_ string, _, _ int, _ uint16) (int, error) {
	return 0, ErrProxyNotSupported
}

func (proxyDefaultAPI) RemoveMuxRoute(_ string, _ uuid.UUID, _ uint16) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetMuxDirection(_, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) ServiceHealth() ([]visorapi.ServiceHealthEntry, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) FetchServiceData(_ string, _ string) ([]byte, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) SetMinHops(_ uint16) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) GetMinHops() (uint16, error) {
	return 0, ErrProxyNotSupported
}

func (proxyDefaultAPI) SetCalculateRoutes(_ bool) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) GetCalculateRoutes() (bool, error) {
	return false, ErrProxyNotSupported
}

func (proxyDefaultAPI) RegisterTCPPort(_ int) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) DeregisterTCPPort(_ int) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) DialUDPForward(_ cipher.PubKey, _, _ int) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) StopUDPForward(_ int) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) ListUDPForwards() ([]int, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) ListTCPPorts() ([]int, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) RegisterForwardedPort(_ visorapi.ForwardedPort) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) UpdateForwardedPort(_ visorapi.ForwardedPort) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) ListForwardedPorts() ([]visorapi.ForwardedPort, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) ConnectRawTCP(_ string, _ cipher.PubKey, _ int, _ int, _ bool) (uuid.UUID, error) {
	return uuid.UUID{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) DisconnectRawTCP(_ uuid.UUID) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) ListRawTCP() (map[uuid.UUID]*appnet.RawTCPForwardConn, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DialPing(_ visorapi.PingConfig) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) Ping(_ visorapi.PingConfig) ([]time.Duration, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) PingOnce(_ visorapi.PingConfig) (time.Duration, error) {
	return 0, ErrProxyNotSupported
}

func (proxyDefaultAPI) StopPing(_ cipher.PubKey) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) StopAllPings() (int, []string, error) {
	return 0, nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DialDmsgPing(_ cipher.PubKey) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) DialDmsgPingViaServer(_ cipher.PubKey, _ cipher.PubKey) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) DialDmsgRPC(_ cipher.PubKey) (net.Conn, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgPing(_ visorapi.PingConfig) ([]time.Duration, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgPingOnce(_ visorapi.PingConfig) (time.Duration, error) {
	return 0, ErrProxyNotSupported
}

func (proxyDefaultAPI) StopDmsgPing(_ cipher.PubKey) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) GetDmsgPingServerPK(_ cipher.PubKey) (cipher.PubKey, error) {
	return cipher.PubKey{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GetRemoteDmsgServers(_ cipher.PubKey) ([]cipher.PubKey, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) GetPreferredDmsgServer(_ cipher.PubKey) (cipher.PubKey, error) {
	return cipher.PubKey{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) BandwidthTest(_ visorapi.BandwidthTestConfig) (visorapi.BandwidthResult, error) {
	return visorapi.BandwidthResult{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgBandwidthTest(_ visorapi.BandwidthTestConfig) (visorapi.BandwidthResult, error) {
	return visorapi.BandwidthResult{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) TestVisor(_ visorapi.PingConfig) ([]visorapi.TestResult, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) ReinitiateModule(_ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) DeregisterService(_ []cipher.PubKey, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) StartUIServer(_ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) StopUIServer() error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) UIServerStatus() (*visorapi.UIServerStatus, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgProbe(_ cipher.PubKey, _ uint16) (bool, error) {
	return false, ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgProbeReason(_ cipher.PubKey, _ uint16) (bool, string, error) {
	return false, "", ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgProbeViaServer(_ cipher.PubKey, _ uint16, _ cipher.PubKey) (bool, error) {
	return false, ErrProxyNotSupported
}

func (proxyDefaultAPI) SkynetProbe(_ cipher.PubKey, _ uint16) (bool, error) {
	return false, ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgHTTP(_ visorapi.DmsgHTTPRequest) (*visorapi.DmsgHTTPResponse, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) SkynetHTTP(_ visorapi.SkynetHTTPRequest) (*visorapi.SkynetHTTPResponse, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) VisorSCP(_ visorapi.VisorSCPRequest) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) VisorSCPProgress(_ string) (*visorapi.VisorSCPTransferred, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) VisorSCPTree(_ visorapi.VisorSCPTreeRequest) (*visorapi.VisorSCPTreeResult, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) VisorSCPCancel(_ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) VisorCat(_ visorapi.VisorCatRequest) (*visorapi.VisorCatResponse, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgConnectAll() (*visorapi.DmsgConnectAllResult, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) SetDmsgSessionsCount(_ int) (*visorapi.DmsgConnectAllResult, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgSessions() (*visorapi.DmsgClientSessions, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgConverge(_ []string) (*visorapi.DmsgConvergeResult, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) RegisterCXOFeed(_ string, _ uint16, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) UnregisterCXOFeed(_ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) ListCXOFeeds() []feedlist.Entry {
	return nil
}

func (proxyDefaultAPI) PairAdd(_ cipher.PubKey) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) PairList() ([]visorapi.PairInfo, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) PairRemove(_ cipher.PubKey) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) PairMarkActive(_ cipher.PubKey) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) PairSend(_ cipher.PubKey, _ string) (string, error) {
	return "", ErrProxyNotSupported
}

func (proxyDefaultAPI) PairDelete(_ cipher.PubKey, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) PairPoll(_ time.Time) ([]visorapi.PairMessage, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupCreate(_ visorapi.GroupCreateArgs) (visorapi.GroupInfo, string, error) {
	return visorapi.GroupInfo{}, "", ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupJoin(_ visorapi.GroupJoinArgs) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupResolve(_ visorapi.GroupResolveArgs) (visorapi.GroupResolveResult, error) {
	return visorapi.GroupResolveResult{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) ProfileGet() (visorapi.Profile, error) {
	return visorapi.Profile{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) ProfileSet(_ visorapi.ProfileSetArgs) (visorapi.Profile, error) {
	return visorapi.Profile{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) ProfileFetch(_ cipher.PubKey) (visorapi.Profile, error) {
	return visorapi.Profile{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupSetListed(_ string, _ bool) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupSetMeta(_ visorapi.GroupSetMetaArgs) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupRefreshMeta(_ string) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupCatalog(_ cipher.PubKey) ([]visorapi.GroupCatalogEntry, bool, error) {
	return nil, false, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupAskAgain(_ string) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupList() ([]visorapi.GroupInfo, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupGet(_ string) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupInvite(_ string) (string, error) {
	return "", ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupAddMember(_ string, _ cipher.PubKey) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupJoinRequests(_ string) ([]visorapi.GroupJoinRequest, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupApproveJoin(_ string, _ cipher.PubKey) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupDenyJoin(_ string, _ cipher.PubKey) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupRemoveMember(_ string, _ cipher.PubKey) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupBanMember(_ string, _ cipher.PubKey) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupUnbanMember(_ string, _ cipher.PubKey) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupMuteMember(_ string, _ cipher.PubKey) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupUnmuteMember(_ string, _ cipher.PubKey) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupSetReadOnly(_ string, _ bool) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupPromoteAdmin(_ string, _ cipher.PubKey) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupSetJoinPoW(_ string, _ uint8) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupSetPeerBackfill(_ string, _ bool) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupRotateKey(_ string) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupDemoteAdmin(_ string, _ cipher.PubKey) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupSend(_ visorapi.GroupSendArgs) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupFileKey(_ visorapi.GroupFileKeyArgs) (visorapi.GroupFileKeyResult, error) {
	return visorapi.GroupFileKeyResult{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupUnsend(_ visorapi.GroupUnsendArgs) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupRemoveMessage(_ visorapi.GroupRemoveMessageArgs) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupPin(_ visorapi.GroupPinArgs) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupSetPermissions(_ visorapi.GroupPermissionsArgs) (visorapi.GroupInfo, error) {
	return visorapi.GroupInfo{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupPoll(_ time.Time) ([]visorapi.GroupMessage, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupWait(_ time.Time, _ time.Duration) ([]visorapi.GroupMessage, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupDelete(_ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupLeave(_ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupForget(_ string) error {
	return ErrProxyNotSupported
}

// VoiceCall implements API (not proxied).
func (proxyDefaultAPI) VoiceCall(_ cipher.PubKey) (string, error) {
	return "", ErrProxyNotSupported
}

// VoiceHangup implements API (not proxied).
func (proxyDefaultAPI) VoiceHangup(_ string) error {
	return ErrProxyNotSupported
}

// VoiceActive implements API (not proxied).
func (proxyDefaultAPI) VoiceActive() ([]string, error) {
	return nil, ErrProxyNotSupported
}

// VoiceAnswer implements API (not proxied).
func (proxyDefaultAPI) VoiceAnswer(_ string) error { return ErrProxyNotSupported }

// VoiceDecline implements API (not proxied).
func (proxyDefaultAPI) VoiceDecline(_ string) error { return ErrProxyNotSupported }

// VoiceIncoming implements API (not proxied).
func (proxyDefaultAPI) VoiceIncoming() ([]string, error) {
	return nil, ErrProxyNotSupported
}

// VoiceDial implements API (not proxied).
func (proxyDefaultAPI) VoiceDial(_ cipher.PubKey) (string, error) {
	return "", ErrProxyNotSupported
}

// VoiceDialing implements API (not proxied).
func (proxyDefaultAPI) VoiceDialing() ([]visorapi.VoiceDialingInfo, error) {
	return nil, ErrProxyNotSupported
}

// VoiceSetRingback implements API (not proxied).
func (proxyDefaultAPI) VoiceSetRingback(_ visorapi.VoiceRingback) error {
	return ErrProxyNotSupported
}

// VoiceSetBlocked implements API (not proxied).
func (proxyDefaultAPI) VoiceSetBlocked(_ []cipher.PubKey) error { return ErrProxyNotSupported }

// VoiceSetApproval implements API (not proxied).
func (proxyDefaultAPI) VoiceSetApproval(_ visorapi.VoiceApproval) error { return ErrProxyNotSupported }

// VoiceRefused implements API (not proxied).
func (proxyDefaultAPI) VoiceRefused() ([]visorapi.VoiceRefusedInfo, error) {
	return nil, ErrProxyNotSupported
}

// VoiceRingback implements API (not proxied).
func (proxyDefaultAPI) VoiceRingback() (visorapi.VoiceRingback, error) {
	return visorapi.VoiceRingback{}, ErrProxyNotSupported
}

// VoiceDialRingback implements API (not proxied).
func (proxyDefaultAPI) VoiceDialRingback(_ string) (visorapi.VoiceRingback, error) {
	return visorapi.VoiceRingback{}, ErrProxyNotSupported
}

// VoiceCallAudio implements API (not proxied).
func (proxyDefaultAPI) VoiceCallAudio(_ string) (sent, recv []int16, err error) {
	return nil, nil, ErrProxyNotSupported
}

// VoiceCallDevices implements API (not proxied).
func (proxyDefaultAPI) VoiceCallDevices(_ string) (visorapi.VoiceDevices, error) {
	return visorapi.VoiceDevices{}, ErrProxyNotSupported
}

// VoiceMute implements API (not proxied).
func (proxyDefaultAPI) VoiceMute(_ string, _, _ bool) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupHistory(_ string, _ int) ([]visorapi.GroupMessage, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupHistoryPage(_ visorapi.GroupHistoryPageArgs) ([]visorapi.GroupMessage, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) GroupHistoryGroups() ([]string, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) TPSStatus() (*visorapi.TPSStatus, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) TPSAddTransport(_ cipher.PubKey, _ cipher.PubKey, _ string) (*visorapi.TPSTransportResponse, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) TPSRemoveTransport(_ cipher.PubKey, _ uuid.UUID) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) TPSGetTransports(_ cipher.PubKey) ([]visorapi.TPSTransportResponse, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) GetTransportSetupNodes() ([]cipher.PubKey, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) GetTransportSetupNodesSorted() ([]cipher.PubKey, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) GetRouteSetupNodesSorted() ([]cipher.PubKey, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) GetTPSHealth() ([]visorapi.NodeHealth, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) GetRSNHealth() ([]visorapi.NodeHealth, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) RouteSetupStats() (*setupmetrics.StatsSnapshot, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) EmbeddedProxies() (*visorapi.EmbeddedProxiesStatus, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) SetEmbeddedProxyEnabled(_ string, _ bool) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetEmbeddedProxyUpstream(_ string, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetEmbeddedProxyBind(_ string, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) ResetRouteSetupStats() error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) TPSExternalHealthCheck(_ cipher.PubKey) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) TPSExternalAddTransport(_ cipher.PubKey, _ cipher.PubKey, _ cipher.PubKey, _ string) (*visorapi.TPSTransportResponse, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) TPSExternalGetTransports(_ cipher.PubKey, _ cipher.PubKey) ([]visorapi.TPSTransportResponse, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgPorterStats() (*visorapi.DmsgPorterStatus, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgPorterReset() (*visorapi.DmsgPorterStatus, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgPorterDiag() (*netutil.EphemeralDiagResult, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgReconnect() (int, error) {
	return 0, ErrProxyNotSupported
}

func (proxyDefaultAPI) NetworkMoved(_ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) NetworkSet(_ visorapi.NetworkSettings) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) NetworkEvent(_ visorapi.NetworkEvent) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgSetMinSessions(_ int) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) AddHypervisor(_ cipher.PubKey) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) PendingHypervisors() ([]visorapi.PendingHypervisor, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) ApproveHypervisor(_ string) (cipher.PubKey, error) {
	return cipher.PubKey{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) NewPairCode(_ time.Duration) (visorapi.PairCode, error) {
	return visorapi.PairCode{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) RemoveHypervisor(_ cipher.PubKey) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) RemoveAllHypervisors() (int, error) {
	return 0, ErrProxyNotSupported
}

func (proxyDefaultAPI) HypervisorNotice() (string, error) {
	return "", ErrProxyNotSupported
}

func (proxyDefaultAPI) SetHypervisorPassword(_ string, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) SetHypervisorPasswordForce(_ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) CheckAREntry(_ string) ([]string, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) ARSelfInfo() (*visorapi.ARSelfRegistration, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) TransportRPCCall(_ cipher.PubKey, _ string, _ json.RawMessage) (json.RawMessage, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) HVListVisors() ([]visorapi.HVVisorEntry, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) HVListDirectVisors() ([]visorapi.HVVisorEntry, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) HVListVisorsTree() (*visorapi.HVVisorTree, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) HVVisorSummary(_ cipher.PubKey) (*visorapi.Summary, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) HVStartApp(_ cipher.PubKey, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) HVStopApp(_ cipher.PubKey, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) HVAppCatalog(_ cipher.PubKey) ([]visorapi.CatalogEntry, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) HVAddApp(_ cipher.PubKey, _, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) HVSetMinHops(_ cipher.PubKey, _ uint16) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) HVSetRewardAddress(_ cipher.PubKey, _ string) (string, error) {
	return "", ErrProxyNotSupported
}

func (proxyDefaultAPI) HVRemoveTransport(_ cipher.PubKey, _ uuid.UUID) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) HVRemoveRoutingRule(_ cipher.PubKey, _ routing.RouteID) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) HVAddTransport(_ cipher.PubKey, _ cipher.PubKey, _ string, _ string, _ time.Duration) (*visorapi.TransportSummary, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) HVSetPublicAutoconnect(_ cipher.PubKey, _ bool) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) HVSetCalculateRoutes(_ cipher.PubKey, _ bool) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) HVReload(_ cipher.PubKey) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) HVShutdown(_ cipher.PubKey) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) HVServiceHealth(_ cipher.PubKey) ([]visorapi.ServiceHealthEntry, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) HVHostStats(_ cipher.PubKey) (*visorapi.HostStatsInfo, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) HVDmsgSessions(_ cipher.PubKey) (*visorapi.DmsgClientSessions, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) HVDmsgConnectAll(_ cipher.PubKey) (*visorapi.DmsgConnectAllResult, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) HVSetDmsgSessionsCount(_ cipher.PubKey, _ int) (*visorapi.DmsgConnectAllResult, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) HVLogsSince(_ cipher.PubKey, _ time.Time, _ string) ([]string, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) HVSetAutoStart(_ cipher.PubKey, _ string, _ bool) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) HVEmbeddedProxies(_ cipher.PubKey) (*visorapi.EmbeddedProxiesStatus, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) HVSetEmbeddedProxyEnabled(_ cipher.PubKey, _ string, _ bool) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) HVSetEmbeddedProxyUpstream(_ cipher.PubKey, _ string, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) HVListTCPPorts(_ cipher.PubKey) ([]int, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) HVRegisterTCPPort(_ cipher.PubKey, _ int) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) HVDeregisterTCPPort(_ cipher.PubKey, _ int) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) HVListForwardedPorts(_ cipher.PubKey) ([]visorapi.ForwardedPort, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) HVRegisterForwardedPort(_ cipher.PubKey, _ visorapi.ForwardedPort) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) HVUpdateForwardedPort(_ cipher.PubKey, _ visorapi.ForwardedPort) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) Close() error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) MailStatus() (*visorapi.MailStatus, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) MailList(_ string) ([]skymail.Summary, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) MailRead(_ string, _ string) (*skymail.Rendered, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) MailRaw(_ string, _ string) ([]byte, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) MailSend(_ skymail.Outgoing) (*skymail.SendResult, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) MailDelete(_ string, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) MailMarkUnread(_ string, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) MailRetry(_ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) MailSetWhitelist(_ []cipher.PubKey) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) MailAttachment(_ string, _ string, _ int) (*skymail.AttachmentData, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) MailSetSettings(_ visorapi.MailSettingsUpdate) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) Skyenv() (autoconfigcmd.SkyenvState, error) {
	return autoconfigcmd.SkyenvState{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) SetSkyenv(_ autoconfigcmd.SkyenvEdits) (autoconfigcmd.SkyenvState, error) {
	return autoconfigcmd.SkyenvState{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) EmbeddedServiceControl(_, _ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) HostBridgeConnect(string) error { return ErrProxyNotSupported }

func (proxyDefaultAPI) HostBridgeDisconnect() error { return ErrProxyNotSupported }

func (proxyDefaultAPI) HostBridgeStatus() (visorapi.HostBridgeStatus, error) {
	return visorapi.HostBridgeStatus{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) HostBridgeForward(_, _ string) (visorapi.HostBridgeForward, error) {
	return visorapi.HostBridgeForward{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) HostBridgeUnforward(string) error { return ErrProxyNotSupported }

func (proxyDefaultAPI) RewardAddressExposure(_ string) (rewardconfig.AddressExposure, error) {
	return rewardconfig.AddressExposure{}, ErrProxyNotSupported
}

func (proxyDefaultAPI) ContactsList() ([]contacts.Contact, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) ContactsPut(_ contacts.Contact) (*contacts.Contact, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) ContactsDelete(_ string) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) ContactsImport(_ []byte) (int, error) {
	return 0, ErrProxyNotSupported
}

func (proxyDefaultAPI) ContactsExport() ([]byte, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgAsyncStatus() (*visorapi.DmsgAsyncStatus, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgAsyncSend(visorapi.DmsgAsyncSendRequest) (*visorapi.DmsgAsyncSendResult, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgAsyncTake([]uint16) ([]dmsgasync.Message, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) DmsgAsyncSync() error { return ErrProxyNotSupported }

// DmsgAsyncSettings implements visorapi.API.
func (proxyDefaultAPI) DmsgAsyncSettings() (*visorapi.DmsgAsyncSettings, error) {
	return nil, ErrProxyNotSupported
}

// DmsgAsyncSetSettings implements visorapi.API.
func (proxyDefaultAPI) DmsgAsyncSetSettings(map[string]string) error { return ErrProxyNotSupported }

func (proxyDefaultAPI) SetSingleRewardAddress(_ string) (string, error) {
	return "", ErrProxyNotSupported
}

func (proxyDefaultAPI) HVSetSingleRewardAddress(_ cipher.PubKey, _ string) (string, error) {
	return "", ErrProxyNotSupported
}

func (proxyDefaultAPI) HVForgetVisor(_ cipher.PubKey) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) AlertsStatus() (*alerts.Status, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) AlertsSet(_ alerts.Settings) error {
	return ErrProxyNotSupported
}

func (proxyDefaultAPI) AlertsTest() ([]alerts.Result, error) {
	return nil, ErrProxyNotSupported
}

func (proxyDefaultAPI) AlertsLANProbe(_ string) (bool, error) {
	return false, ErrProxyNotSupported
}

func (proxyDefaultAPI) AlertsPushAdd(sub alerts.PushSubscription) (alerts.PushSubscription, error) {
	return sub, ErrProxyNotSupported
}

func (proxyDefaultAPI) AlertsPushRemove(_ string) (int, error) {
	return 0, ErrProxyNotSupported
}

func (proxyDefaultAPI) HVVisorHostnames() ([]visorapi.VisorHostname, error) {
	return nil, ErrProxyNotSupported
}
