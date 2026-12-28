// Package visorapi pkg/visor/visorapi/mock.go c3-vis-core
package visorapi

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"net"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/contacts"
	"github.com/skycoin/skywire/pkg/cxo/feedlist"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgasync"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/router/setupmetrics"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/skymail"
	"github.com/skycoin/skywire/pkg/skywireconfig/autoconfigcmd"
	"github.com/skycoin/skywire/pkg/transport"
	types "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/util/cipherutil"
	"github.com/skycoin/skywire/pkg/visor/rewardconfig"
)

// MockRPCClient mocks API.
type mockRPCClient struct {
	startedAt time.Time
	o         *Overview
	tpTypes   []types.Type
	rt        routing.Table
	logS      appcommon.LogStore
	sync.RWMutex
}

// NewMockRPCClient creates a new mock API.
func NewMockRPCClient(r *rand.Rand, maxTps int, maxRules int) (cipher.PubKey, API, error) {
	log := logging.MustGetLogger("mock-rpc-client")

	types := []types.Type{"messaging", "native"}
	localPK, _ := cipher.GenerateKeyPair()

	log.Infof("generating mock client with: localPK(%s) maxTps(%d) maxRules(%d)", localPK, maxTps, maxRules)

	tps := make([]*TransportSummary, r.Intn(maxTps+1))
	for i := range tps {
		remotePK, _ := cipher.GenerateKeyPair()
		tps[i] = &TransportSummary{
			ID:     transport.MakeTransportID(localPK, remotePK, types[r.Int()%len(types)]),
			Local:  localPK,
			Remote: remotePK,
			Type:   types[r.Int()%len(types)],
			Log:    transport.NewLogEntry(),
		}
		log.Infof("tp[%2d]: %v", i, tps[i])
	}

	rt := routing.NewTable(log)
	ruleKeepAlive := router.DefaultRouteKeepAlive

	for i := 0; i < r.Intn(maxRules+1); i++ {
		remotePK, _ := cipher.GenerateKeyPair()
		var lpRaw, rpRaw [2]byte

		if _, err := r.Read(lpRaw[:]); err != nil {
			return cipher.PubKey{}, nil, err
		}

		if _, err := r.Read(rpRaw[:]); err != nil {
			return cipher.PubKey{}, nil, err
		}

		lp := routing.Port(binary.BigEndian.Uint16(lpRaw[:]))
		rp := routing.Port(binary.BigEndian.Uint16(rpRaw[:]))

		fwdRID, err := rt.ReserveKeys(1)
		if err != nil {
			panic(err)
		}

		keys := cipherutil.GenKeyPairs(2)

		fwdRule := routing.ForwardRule(ruleKeepAlive, fwdRID[0], routing.RouteID(r.Uint32()), uuid.New(), keys[0].PK, keys[1].PK, 0, 0)
		if err := rt.SaveRule(fwdRule); err != nil {
			panic(err)
		}

		appRID, err := rt.ReserveKeys(1)
		if err != nil {
			panic(err)
		}

		consumeRule := routing.ConsumeRule(ruleKeepAlive, appRID[0], localPK, remotePK, lp, rp)
		if err := rt.SaveRule(consumeRule); err != nil {
			panic(err)
		}

		log.Infof("rt[%2da]: %v %v", i, fwdRID, fwdRule.Summary().ForwardFields)
		log.Infof("rt[%2db]: %v %v", i, appRID[0], consumeRule.Summary().ConsumeFields)
	}

	log.Printf("rtCount: %d", rt.Count())

	client := &mockRPCClient{
		o: &Overview{
			PubKey:          localPK,
			BuildInfo:       buildinfo.Get(),
			AppProtoVersion: SupportedProtocolVersion,
			Apps: []*appserver.AppState{
				{Name: "foo.v1.0", Binary: "foo.v1.0", AutoStart: false, Port: 10},
				{Name: "bar.v2.0", Binary: "bar.v2.0", AutoStart: false, Port: 20},
			},
			Transports:  tps,
			RoutesCount: rt.Count(),
		},
		tpTypes:   types,
		rt:        rt,
		startedAt: time.Now(),
	}

	return localPK, client, nil
}

func (mc *mockRPCClient) do(write bool, f func() error) error {
	if write {
		mc.Lock()
		defer mc.Unlock()
	} else {
		mc.RLock()
		defer mc.RUnlock()
	}
	return f()
}

// Overview implements API.
func (mc *mockRPCClient) Overview() (*Overview, error) {
	var out Overview
	err := mc.do(false, func() error {
		out = *mc.o
		out.Apps = append(out.Apps, mc.o.Apps...)
		out.Transports = append(out.Transports, mc.o.Transports...)
		out.RoutesCount = mc.o.RoutesCount
		return nil
	})
	return &out, err
}

// StateSnapshot implements API.
func (mc *mockRPCClient) StateSnapshot() (*StateSnapshot, error) {
	summary, err := mc.Summary()
	if err != nil {
		return nil, err
	}
	return &StateSnapshot{At: time.Now(), Summary: summary}, nil
}

// StateSnapshotProjected implements API.
func (mc *mockRPCClient) StateSnapshotProjected(fields []string) (*StateSnapshot, error) {
	snap, err := mc.StateSnapshot()
	if err != nil {
		return nil, err
	}
	if set := NewStateFieldSet(fields); set != nil && !set.Has(SelectSummary) {
		snap.Summary = nil
	}
	return snap, nil
}

// Summary implements API.
func (mc *mockRPCClient) Summary() (*Summary, error) {
	overview, err := mc.Overview()
	if err != nil {
		return nil, err
	}

	health, err := mc.Health()
	if err != nil {
		return nil, err
	}

	uptime, err := mc.Uptime()
	if err != nil {
		return nil, err
	}

	routes, err := mc.RoutingRules()
	if err != nil {
		return nil, err
	}

	extraRoutes := make([]RoutingRuleResp, 0, len(routes))
	for _, route := range routes {
		extraRoutes = append(extraRoutes, RoutingRuleResp{
			Key:     route.KeyRouteID(),
			Rule:    hex.EncodeToString(route),
			Summary: route.Summary(),
		})
	}

	summary := &Summary{
		Overview: overview,
		Health:   health,
		Uptime:   uptime,
		Routes:   extraRoutes,
	}

	return summary, nil
}

// Health implements API
func (mc *mockRPCClient) Health() (*HealthInfo, error) {
	hi := &HealthInfo{
		ServicesHealth: "healthy",
	}

	return hi, nil
}

// StartupComplete implements API
func (mc *mockRPCClient) StartupComplete() bool {
	return true
}

// EnableHypervisor implements API
func (mc *mockRPCClient) EnableHypervisor() error { return nil }

// DisableHypervisor implements API
func (mc *mockRPCClient) DisableHypervisor() error { return nil }

// EnableHypervisorPersist implements API
func (mc *mockRPCClient) EnableHypervisorPersist(_ bool) error { return nil }

// DisableHypervisorPersist implements API
func (mc *mockRPCClient) DisableHypervisorPersist(_ bool) error { return nil }

// HypervisorEnabled implements API
func (mc *mockRPCClient) HypervisorEnabled() bool { return false }

// EnableHypervisorUIPersist implements API
func (mc *mockRPCClient) EnableHypervisorUIPersist(_ bool) error { return nil }

// DisableHypervisorUIPersist implements API
func (mc *mockRPCClient) DisableHypervisorUIPersist(_ bool) error { return nil }

// SetHypervisorAuthPersist implements API
func (mc *mockRPCClient) SetHypervisorAuthPersist(_, _ bool) error { return nil }

// HypervisorAuthEnabled implements API
func (mc *mockRPCClient) HypervisorAuthEnabled() bool { return false }

// HypervisorUIServing implements API
func (mc *mockRPCClient) HypervisorUIServing() bool { return false }

// DmsgPortHits implements API
func (mc *mockRPCClient) DmsgPortHits() []dmsg.PortHit { return nil }

// Uptime implements API
func (mc *mockRPCClient) Uptime() (float64, error) {
	return time.Since(mc.startedAt).Seconds(), nil
}

// UptimeHistory implements API.
func (mc *mockRPCClient) UptimeHistory(_ UptimeHistoryArgs) (*UptimeHistoryResponse, error) {
	return &UptimeHistoryResponse{}, nil
}

// SetRewardAddress implements API
func (mc *mockRPCClient) SetRewardAddress(_ string) (string, error) {
	return "", nil
}

// GetRewardAddress implements API.
func (mc *mockRPCClient) GetRewardAddress() (string, error) {
	return "", nil
}

// SetLANDmsgServer implements API.
func (mc *mockRPCClient) SetLANDmsgServer(_ LANDmsgServerInfo) error {
	return nil
}

// DeleteRewardAddress implements API.
func (mc *mockRPCClient) DeleteRewardAddress() error {
	return nil
}

// AppCatalog implements API.
func (*mockRPCClient) AppCatalog() ([]CatalogEntry, error) { return nil, nil }

// Apps implements API.
func (mc *mockRPCClient) Apps() ([]*appserver.AppState, error) {
	var apps []*appserver.AppState
	err := mc.do(false, func() error {
		apps = append(apps, mc.o.Apps...)
		return nil
	})
	return apps, err
}

// App implements API.
func (mc *mockRPCClient) App(appName string) (*appserver.AppState, error) {
	var app *appserver.AppState
	err := mc.do(false, func() error {
		for _, a := range mc.o.Apps {
			if a.Name == appName {
				app = a
				break
			}
		}
		return nil
	})
	return app, err
}

// StartApp implements API.
func (*mockRPCClient) StartApp(string) error {
	return nil
}

// StartAppWithMode implements API.
func (*mockRPCClient) StartAppWithMode(string, string) error {
	return nil
}

// SetAppRoutingPolicy implements API.
func (*mockRPCClient) SetAppRoutingPolicy(string, string) error {
	return nil
}

// AddApp implement API.
func (*mockRPCClient) AddApp(string, string) error {
	return nil
}

// RegisterApp implements API.
func (*mockRPCClient) RegisterApp(appcommon.ProcConfig) (appcommon.ProcKey, error) {
	return appcommon.ProcKey{}, nil
}

// DeregisterApp implements API.
func (*mockRPCClient) DeregisterApp(appcommon.ProcKey) error {
	return nil
}

// StopApp implements API.
func (*mockRPCClient) StopApp(string) error {
	return nil
}

// KillApp implements API.
func (*mockRPCClient) KillApp(string) error {
	return nil
}

// StartVPNClient implements API.
func (*mockRPCClient) StartVPNClient(cipher.PubKey) error {
	return nil
}

// StartVPNClientWithMode implements API.
func (*mockRPCClient) StartVPNClientWithMode(cipher.PubKey, string) error {
	return nil
}

// StopVPNClient implements API.
func (*mockRPCClient) StopVPNClient(string) error {
	return nil
}

// StartSkysocksClient implements API.
func (*mockRPCClient) StartSkysocksClient(string) error {
	return nil
}

// StopSkysocksClients implements API.
func (*mockRPCClient) StopSkysocksClients() error {
	return nil
}

// SetAppDetailedStatus sets app's detailed state.
func (mc *mockRPCClient) SetAppDetailedStatus(appName, status string) error {
	return mc.do(true, func() error {
		for _, a := range mc.o.Apps {
			if a.Name == appName {
				a.DetailedStatus = status
				return nil
			}
		}

		return fmt.Errorf("app of name '%s' does not exist", appName)
	})
}

// SetAppError sets app's error.
func (mc *mockRPCClient) SetAppError(appName, appErr string) error {
	return mc.do(true, func() error {
		for _, a := range mc.o.Apps {
			if a.Name == appName {
				a.DetailedStatus = appErr
				return nil
			}
		}

		return fmt.Errorf("app of name '%s' does not exist", appName)
	})
}

// RestartApp implements API.
func (*mockRPCClient) RestartApp(string) error {
	return nil
}

// SetAutoStart implements API.
func (mc *mockRPCClient) SetAutoStart(appName string, autostart bool) error {
	return mc.do(true, func() error {
		for _, a := range mc.o.Apps {
			if a.Name == appName {
				a.AutoStart = autostart
				return nil
			}
		}
		return fmt.Errorf("app of name '%s' does not exist", appName)
	})
}

// SetAppWhitelist implements API.
func (mc *mockRPCClient) SetAppWhitelist(string, string) error {
	return mc.do(true, func() error {
		const socksName = "skysocks"

		for i := range mc.o.Apps {
			if mc.o.Apps[i].Name == socksName {
				return nil
			}
		}

		return fmt.Errorf("app of name '%s' does not exist", socksName)
	})
}

// AddPtyWhitelist implements API.
func (mc *mockRPCClient) AddPtyWhitelist([]cipher.PubKey) error {
	return nil
}

// PtyWhitelist implements API.
func (mc *mockRPCClient) PtyWhitelist() (*PtyWhitelist, error) {
	return &PtyWhitelist{}, nil
}

// PtyWhitelistEdit implements API.
func (mc *mockRPCClient) PtyWhitelistEdit(string, []cipher.PubKey) (*PtyWhitelist, error) {
	return &PtyWhitelist{}, nil
}

// SetAppNetworkInterface implements API.
func (mc *mockRPCClient) SetAppNetworkInterface(string, string) error {
	return mc.do(true, func() error {
		const vpnServerName = "vpn-server"

		for i := range mc.o.Apps {
			if mc.o.Apps[i].Name == vpnServerName {
				return nil
			}
		}

		return fmt.Errorf("app of name '%s' does not exist", vpnServerName)
	})
}

// SetAppPK implements API.
func (mc *mockRPCClient) SetAppPK(string, cipher.PubKey) error {
	return mc.do(true, func() error {
		const socksName = "skysocks-client"

		for i := range mc.o.Apps {
			if mc.o.Apps[i].Name == socksName {
				return nil
			}
		}

		return fmt.Errorf("app of name '%s' does not exist", socksName)
	})
}

// SetAppKillswitch implements API.
func (mc *mockRPCClient) SetAppKillswitch(_ string, _ bool) error {
	return mc.do(true, func() error {
		const socksName = "skysocks"

		for i := range mc.o.Apps {
			if mc.o.Apps[i].Name == socksName {
				return nil
			}
		}

		return fmt.Errorf("app of name '%s' does not exist", socksName)
	})
}

// SetAppSecure implements API.
func (mc *mockRPCClient) SetAppSecure(_ string, _ bool) error {
	return mc.do(true, func() error {
		const socksName = "skysocks"

		for i := range mc.o.Apps {
			if mc.o.Apps[i].Name == socksName {
				return nil
			}
		}

		return fmt.Errorf("app of name '%s' does not exist", socksName)
	})
}

// SetAppAddress implements API.
func (mc *mockRPCClient) SetAppAddress(_ string, _ string) error {
	return mc.do(true, func() error {
		const chatName = "skychat"

		for i := range mc.o.Apps {
			if mc.o.Apps[i].Name == chatName {
				return nil
			}
		}

		return fmt.Errorf("app of name '%s' does not exist", chatName)
	})
}

// SetAppDNS implements API.
func (mc *mockRPCClient) SetAppDNS(string, string) error {
	return mc.do(true, func() error {
		const socksName = "vpn-client"

		for i := range mc.o.Apps {
			if mc.o.Apps[i].Name == socksName {
				return nil
			}
		}

		return fmt.Errorf("app of name '%s' does not exist", socksName)
	})
}

// DoCustomSetting implents API.
func (mc *mockRPCClient) DoCustomSetting(appName string, _ map[string]any) error {
	return mc.do(true, func() error {
		for i := range mc.o.Apps {
			if mc.o.Apps[i].Name == appName {
				return nil
			}
		}

		return fmt.Errorf("app of name '%s' does not exist", appName)
	})
}

// DeleteApp implements API.
func (*mockRPCClient) DeleteApp(string) error { return nil }

// SetAppEnv implements API.
func (*mockRPCClient) SetAppEnv(string, string, string) error { return nil }

// SetAppArgs implements API.
func (*mockRPCClient) SetAppArgs(string, []string) error { return nil }

// GetAppSettings implements API.
func (*mockRPCClient) GetAppSettings(string) (AppSettings, error) { return AppSettings{}, nil }

// SetAppSettings implements API.
func (*mockRPCClient) SetAppSettings(string, map[string]int64, map[string]string) (AppSettings, error) {
	return AppSettings{}, nil
}

// CutAppTunnel implements API.
func (*mockRPCClient) CutAppTunnel(string, uint16) (uint64, error) { return 0, nil }

// SetAppEnvFull implements API.
func (*mockRPCClient) SetAppEnvFull(string, []string) error { return nil }

// SetAppLauncherMode implements API.
func (*mockRPCClient) SetAppLauncherMode(string, string) error { return nil }

// AppFlags implements API.
func (*mockRPCClient) AppFlags(string) (AppFlags, error) { return AppFlags{}, nil }

// AppHelp implements API.
func (*mockRPCClient) AppHelp(string) (string, error) { return "", nil }

// SetAppEnvBatch implements API.
func (*mockRPCClient) SetAppEnvBatch(string, map[string]string) error { return nil }

// LogsSince implements API. Manually set (*mockRPPClient).logS before calling this function
func (mc *mockRPCClient) LogsSince(timestamp time.Time, _ string) ([]string, error) {
	return mc.logS.LogsSince(timestamp)
}

// RecentAppLog implements API.
func (mc *mockRPCClient) RecentAppLog(_, _ string) ([]string, error) {
	return nil, nil
}

func (mc *mockRPCClient) GetAppStats(_ string) (appserver.AppStats, error) {
	return appserver.AppStats{}, nil
}

func (mc *mockRPCClient) GetAppError(_ string) (string, error) {
	return "", nil
}

// GetAppConnectionsSummary get connections stats for the app.
func (mc *mockRPCClient) GetAppConnectionsSummary(_ string) ([]appserver.ConnectionSummary, error) {
	return nil, nil
}

// TransportTypes implements API.
func (mc *mockRPCClient) TransportTypes() ([]string, error) {
	var res []string
	for _, tptype := range mc.tpTypes {
		res = append(res, string(tptype))
	}
	return res, nil
}

// Transports implements API.
func (mc *mockRPCClient) Transports(types []string, pks []cipher.PubKey, logs bool) ([]*TransportSummary, error) {
	var summaries []*TransportSummary
	err := mc.do(false, func() error {
		for _, tp := range mc.o.Transports {
			if types != nil {
				for _, reqT := range types {
					if string(tp.Type) == reqT {
						goto TypeOK
					}
				}
				continue
			}
		TypeOK:
			if pks != nil {
				for _, reqPK := range pks {
					if tp.Remote == reqPK || tp.Local == reqPK {
						goto PubKeyOK
					}
				}
				continue
			}
		PubKeyOK:
			if !logs {
				temp := *tp
				temp.Log = nil
				summaries = append(summaries, &temp)
			} else {
				summaries = append(summaries, tp)
			}
		}
		return nil
	})
	return summaries, err
}

// Transport implements API.
func (mc *mockRPCClient) Transport(tid uuid.UUID) (*TransportSummary, error) {
	var summary TransportSummary
	err := mc.do(false, func() error {
		for _, tp := range mc.o.Transports {
			if tp.ID == tid {
				summary = *tp
				return nil
			}
		}
		return fmt.Errorf("transport of id '%s' is not found", tid)
	})
	return &summary, err
}

// AddTransport implements API.
func (mc *mockRPCClient) AddTransport(remote cipher.PubKey, tpType string, _ time.Duration, _ string, _ bool, _ bool) (*TransportSummary, error) {
	summary := &TransportSummary{
		ID:     transport.MakeTransportID(mc.o.PubKey, remote, types.Type(tpType)),
		Local:  mc.o.PubKey,
		Remote: remote,
		Type:   types.Type(tpType),
		Log:    transport.NewLogEntry(),
	}
	return summary, mc.do(true, func() error {
		mc.o.Transports = append(mc.o.Transports, summary)
		return nil
	})
}

// SetSTCPAddr implements API.
func (mc *mockRPCClient) SetSTCPAddr(_ cipher.PubKey, _ string) error {
	return nil
}

// RemoveTransport implements API.
func (mc *mockRPCClient) RemoveTransport(tid uuid.UUID) error {
	return mc.do(true, func() error {
		for i, tp := range mc.o.Transports {
			if tp.ID == tid {
				mc.o.Transports = append(mc.o.Transports[:i], mc.o.Transports[i+1:]...)
				return nil
			}
		}
		return fmt.Errorf("transport of id '%s' is not found", tid)
	})
}

// RemoveAllTransports implements API.
func (mc *mockRPCClient) RemoveAllTransports() error {
	return mc.do(true, func() error {
		mc.o.Transports = []*TransportSummary{}
		return nil
	})
}

func (mc *mockRPCClient) DiscoverTransportsByPK(cipher.PubKey) ([]*transport.Entry, error) {
	return nil, ErrNotImplemented
}

func (mc *mockRPCClient) DiscoverTransportByID(uuid.UUID) (*transport.Entry, error) {
	return nil, ErrNotImplemented
}

// SetIsPublic implements API.
func (mc *mockRPCClient) SetIsPublic(_ bool) error { return nil }

// GetIsPublic implements API.
func (mc *mockRPCClient) GetIsPublic() bool { return false }

// GetRuntimeConfig implements API.
func (mc *mockRPCClient) GetRuntimeConfig() ([]byte, error) { return []byte("{}"), nil }

// SetRuntimeConfig implements API.
func (mc *mockRPCClient) SetRuntimeConfig(_ []byte) error { return nil }

// SetConfigFields implements API.
func (mc *mockRPCClient) SetConfigFields(_ map[string]json.RawMessage) ([]ConfigFieldChange, error) {
	return nil, nil
}

// LocalTransportStats implements API.
func (mc *mockRPCClient) LocalTransportStats() (*LocalTransportStatsResponse, error) {
	return &LocalTransportStatsResponse{}, nil
}

// VisorCharts implements API.
func (mc *mockRPCClient) VisorCharts(_ VisorChartsArgs) (*VisorCharts, error) {
	return &VisorCharts{}, nil
}

// LocalUptimeStats implements API.
func (mc *mockRPCClient) LocalUptimeStats(_ LocalUptimeArgs) (*LocalUptimeResponse, error) {
	return &LocalUptimeResponse{}, nil
}

// FetchCXO implements API.
func (mc *mockRPCClient) FetchCXO(_ FetchCXOArgs) (*FetchCXOResult, error) {
	return &FetchCXOResult{Reason: "mock"}, nil
}

// CXOStatus implements API.
func (mc *mockRPCClient) CXOStatus() ([]FeedStatus, error) {
	return nil, nil
}

// CXORefreshFeed implements API.
func (mc *mockRPCClient) CXORefreshFeed(_ CXORefreshArgs) (*FeedStatus, error) {
	return &FeedStatus{}, nil
}

// GetConfigPath implements API.
func (mc *mockRPCClient) GetConfigPath() (string, error) { return "", nil }

// SetPublicAutoconnect implements API.
func (mc *mockRPCClient) SetPublicAutoconnect(_ bool) error {
	return nil
}

// StartPublicAutoconnect implements API.
func (mc *mockRPCClient) StartPublicAutoconnect() error {
	return nil
}

// StopPublicAutoconnect implements API.
func (mc *mockRPCClient) StopPublicAutoconnect() error {
	return nil
}

// PublicAutoconnectStatus implements API.
func (mc *mockRPCClient) PublicAutoconnectStatus() (bool, error) {
	return false, nil
}

func (mc *mockRPCClient) SetExistingTPOnly(_ bool) error {
	return nil
}

func (mc *mockRPCClient) SetForceLocalRoutes(_ bool) error {
	return nil
}

func (mc *mockRPCClient) SetMuxMode(_ string) error {
	return nil
}

func (mc *mockRPCClient) SetMuxCap(_ int) error {
	return nil
}

func (mc *mockRPCClient) SetMuxWidth(_ int) error {
	return nil
}

func (mc *mockRPCClient) SetMuxStandby(_ int) error {
	return nil
}

func (*mockRPCClient) GetRouterSettings() (RouterSettings, error) { return RouterSettings{}, nil }

func (*mockRPCClient) SetRouterSettings(RouterSettings) error { return nil }

func (mc *mockRPCClient) ActiveRoutes() ([]AppRouteStatus, error) {
	return nil, nil
}

func (mc *mockRPCClient) AddMuxRoute(_ string, _, _ []routing.Hop, _ uint16) error {
	return nil
}

func (mc *mockRPCClient) GrowMuxRoute(_ string, _, _ int, _ uint16) (int, error) {
	return 0, nil
}

func (mc *mockRPCClient) GrowMuxFromPool(_ string, _, _ int, _ uint16) (int, error) {
	return 0, nil
}

func (mc *mockRPCClient) RemoveMuxRoute(_ string, _ uuid.UUID, _ uint16) error {
	return nil
}

func (mc *mockRPCClient) SetMuxDirection(_, _ string) error {
	return nil
}

// RoutingRules implements API.
func (mc *mockRPCClient) RoutingRules() ([]routing.Rule, error) {
	return mc.rt.AllRules(), nil
}

// RoutingRule implements API.
func (mc *mockRPCClient) RoutingRule(key routing.RouteID) (routing.Rule, error) {
	return mc.rt.Rule(key)
}

// SaveRoutingRule implements API.
func (mc *mockRPCClient) SaveRoutingRule(rule routing.Rule) error {
	return mc.rt.SaveRule(rule)
}

// RemoveRoutingRule implements API.
func (mc *mockRPCClient) RemoveRoutingRule(key routing.RouteID) error {
	mc.rt.DelRules([]routing.RouteID{key})
	return nil
}

// RoutingStats implements API.
func (mc *mockRPCClient) RoutingStats() (routing.RoutingTableStats, error) {
	return mc.rt.Stats(), nil
}

// RouteGroups implements API.
func (mc *mockRPCClient) RouteGroups() ([]RouteGroupInfo, error) {
	var routeGroups []RouteGroupInfo

	rules := mc.rt.AllRules()
	for _, consumeRule := range rules {
		if consumeRule == nil || consumeRule.Type() != routing.RuleReverse {
			continue
		}

		fwdRID := consumeRule.NextRouteID()
		fwdRule, err := mc.rt.Rule(fwdRID)
		if err != nil || fwdRule == nil {
			continue
		}

		desc := consumeRule.RouteDescriptor()
		info := RouteGroupInfo{
			ConsumeRuleID: consumeRule.KeyRouteID(),
			FwdRuleID:     fwdRule.KeyRouteID(),
			Desc: routing.RouteDescriptorFields{
				DstPK:   desc.DstPK(),
				SrcPK:   desc.SrcPK(),
				DstPort: desc.DstPort(),
				SrcPort: desc.SrcPort(),
			},
		}
		if fwdRule.Summary() != nil && fwdRule.Summary().ForwardFields != nil {
			info.FwdNextTpID = fwdRule.Summary().ForwardFields.NextTID.String()
		}

		routeGroups = append(routeGroups, info)
	}

	return routeGroups, nil
}

// RoutingPolicies implements API.
func (*mockRPCClient) RoutingPolicies() (*RoutingPoliciesSummary, error) {
	return &RoutingPoliciesSummary{PerApp: map[string]*RoutingPolicyInfo{}}, nil
}

// RouteGroupMuxInfo implements API.
func (mc *mockRPCClient) AppDirectStreams(_ string) ([]transport.VStreamInfo, error) {
	return nil, nil
}

func (mc *mockRPCClient) RouteGroupMuxInfo(_ string) ([]MuxRouteGroupInfo, error) {
	return nil, nil
}

// FetchServiceData implements API.
func (mc *mockRPCClient) FetchServiceData(_, _ string) ([]byte, error) {
	return nil, nil
}

// ServiceHealth implements API.
func (mc *mockRPCClient) ServiceHealth() ([]ServiceHealthEntry, error) {
	return nil, nil
}

// Reload implements API.
func (mc *mockRPCClient) Reload() error {
	return nil
}

// Suspend implements API.
func (mc *mockRPCClient) Suspend() error {
	return nil
}

// Resume implements API.
func (mc *mockRPCClient) Resume() error {
	return nil
}

// Suspended implements API.
func (mc *mockRPCClient) Suspended() (bool, error) {
	return false, nil
}

// Shutdown implements API.
func (mc *mockRPCClient) Shutdown() error {
	return nil
}

// Exec implements API.
func (mc *mockRPCClient) Exec(string) ([]byte, error) {
	return []byte("mock"), nil
}

// RuntimeLogsSince implements API.
func (mc *mockRPCClient) RuntimeLogsSince(int64) (RuntimeLogsDelta, error) {
	return RuntimeLogsDelta{}, nil
}

// HostStats implements API.
func (mc *mockRPCClient) HostStats() (*HostStatsInfo, error) {
	return &HostStatsInfo{}, nil
}

// NetworkView implements API.
func (mc *mockRPCClient) NetworkView() (*NetworkViewResponse, error) {
	return &NetworkViewResponse{}, nil
}

// SkychatPasswordIsSet implements API.
func (mc *mockRPCClient) SkychatPasswordIsSet() (bool, error) { return false, nil }

// SkychatHTTP implements API.
func (mc *mockRPCClient) SkychatHTTP(SkychatHTTPIn) (SkychatHTTPOut, error) {
	return SkychatHTTPOut{}, nil
}

// SetSkychatPassword implements API.
func (mc *mockRPCClient) SetSkychatPassword(string, string) error { return nil }

// ClearSkychatPassword implements API.
func (mc *mockRPCClient) ClearSkychatPassword(string) error { return nil }

// SkychatLocalAddr implements API.
func (mc *mockRPCClient) SkychatLocalAddr() (string, error) { return "127.0.0.1:8001", nil }

// RuntimeLogs implements API.
func (mc *mockRPCClient) RuntimeLogs() (string, error) {
	return "", nil
}

// GoroutineDump implements API.
func (mc *mockRPCClient) GoroutineDump() (string, error) {
	return "", nil
}

// RuntimeStats implements API.
func (mc *mockRPCClient) RuntimeStats() (*RuntimeStatsInfo, error) {
	return &RuntimeStatsInfo{
		NumGoroutine: 10,
		NumCPU:       4,
		GOMAXPROCS:   4,
		GoVersion:    "go1.21.0",
	}, nil
}

// SetMinHops implements API
func (mc *mockRPCClient) SetMinHops(_ uint16) error {
	return nil
}

// GetMinHops implements API
func (mc *mockRPCClient) GetMinHops() (uint16, error) {
	return 0, nil
}

// SetCalculateRoutes implements API
func (mc *mockRPCClient) SetCalculateRoutes(_ bool) error {
	return nil
}

// GetCalculateRoutes implements API
func (mc *mockRPCClient) GetCalculateRoutes() (bool, error) {
	return false, nil
}

// SetPersistentTransports implements API
func (mc *mockRPCClient) SetPersistentTransports(_ []transport.PersistentTransports) error {
	return nil
}

// GetPersistentTransports implements API
func (mc *mockRPCClient) GetPersistentTransports() ([]transport.PersistentTransports, error) {
	return []transport.PersistentTransports{}, nil
}

// GetTransportLogs implements API
func (mc *mockRPCClient) GetTransportLogs(_ int) ([]TransportLogEntry, error) {
	return []TransportLogEntry{}, nil
}

// VPNServers implements API
func (mc *mockRPCClient) VPNServers(_, _ string) ([]servicedisc.Service, error) {
	return []servicedisc.Service{}, nil
}

// ProxyServers implements API
func (mc *mockRPCClient) ProxyServers(_, _ string) ([]servicedisc.Service, error) {
	return []servicedisc.Service{}, nil
}

// DeregisterService implements API
func (mc *mockRPCClient) DeregisterService(_ []cipher.PubKey, _ string) error {
	return nil
}

// RemoteVisors implements API
func (mc *mockRPCClient) RemoteVisors() ([]string, error) {
	return []string{}, nil
}

// DmsgPtyExec implements API
func (mc *mockRPCClient) DmsgPtyExec(_ DmsgPtyExecArgs) (*pty.CommandExecResult, error) {
	return &pty.CommandExecResult{}, nil
}

// Ports implements API
func (mc *mockRPCClient) Ports() (map[string]PortDetail, error) {
	return map[string]PortDetail{}, nil
}

// DMSGClientReady implements API.
func (mc *mockRPCClient) DMSGClientReady() (bool, error) {
	return false, nil
}

// DMSGServers implements API.
func (mc *mockRPCClient) DMSGServers() ([]DMSGServerInfo, error) {
	return []DMSGServerInfo{}, nil
}

// ConnectRawTCP implements API.
func (mc *mockRPCClient) ConnectRawTCP(_ string, _ cipher.PubKey, _, _ int, _ bool) (uuid.UUID, error) {
	return uuid.UUID{}, nil
}

// DisconnectRawTCP implements API.
func (mc *mockRPCClient) DisconnectRawTCP(_ uuid.UUID) error {
	return nil
}

// ListRawTCP implements API.
func (mc *mockRPCClient) ListRawTCP() (map[uuid.UUID]*appnet.RawTCPForwardConn, error) {
	return nil, nil
}

// RegisterTCPPort implements API.
func (mc *mockRPCClient) RegisterTCPPort(_ int) error {
	return nil
}

// DeregisterTCPPort implements API.
func (mc *mockRPCClient) DeregisterTCPPort(_ int) error {
	return nil
}

// DialUDPForward implements API.
func (mc *mockRPCClient) DialUDPForward(_ cipher.PubKey, _, _ int) error {
	return nil
}

// StopUDPForward implements API.
func (mc *mockRPCClient) StopUDPForward(_ int) error {
	return nil
}

// ListUDPForwards implements API.
func (mc *mockRPCClient) ListUDPForwards() ([]int, error) {
	return nil, nil
}

// ListTCPPorts implements API.
func (mc *mockRPCClient) ListTCPPorts() ([]int, error) {
	return nil, nil
}

// RegisterForwardedPort implements API.
func (mc *mockRPCClient) RegisterForwardedPort(_ ForwardedPort) error {
	return nil
}

// UpdateForwardedPort implements API.
func (mc *mockRPCClient) UpdateForwardedPort(_ ForwardedPort) error {
	return nil
}

// ListForwardedPorts implements API.
func (mc *mockRPCClient) ListForwardedPorts() ([]ForwardedPort, error) {
	return nil, nil
}

// DialPing implements API.
func (mc *mockRPCClient) DialPing(_ PingConfig) error {
	return nil
}

// Ping implements API.
func (mc *mockRPCClient) Ping(_ PingConfig) ([]time.Duration, error) {
	return []time.Duration{}, nil
}

// PingOnce implements API.
func (mc *mockRPCClient) PingOnce(_ PingConfig) (time.Duration, error) {
	return 0, nil
}

// StopPing implements API.
func (mc *mockRPCClient) StopPing(_ cipher.PubKey) error {
	return nil
}

// StopAllPings implements API.
func (mc *mockRPCClient) StopAllPings() (int, []string, error) {
	return 0, nil, nil
}

// DialDmsgPing implements API.
func (mc *mockRPCClient) DialDmsgPing(_ cipher.PubKey) error {
	return nil
}

// DmsgPing implements API.
func (mc *mockRPCClient) DmsgPing(_ PingConfig) ([]time.Duration, error) {
	return []time.Duration{}, nil
}

// DmsgPingOnce implements API.
func (mc *mockRPCClient) DmsgPingOnce(_ PingConfig) (time.Duration, error) {
	return 0, nil
}

// StopDmsgPing implements API.
func (mc *mockRPCClient) StopDmsgPing(_ cipher.PubKey) error {
	return nil
}

// DialDmsgPingViaServer implements API.
func (mc *mockRPCClient) DialDmsgPingViaServer(_ cipher.PubKey, _ cipher.PubKey) error {
	return nil
}

// GetDmsgPingServerPK implements API.
func (mc *mockRPCClient) GetDmsgPingServerPK(_ cipher.PubKey) (cipher.PubKey, error) {
	return cipher.PubKey{}, nil
}

// GetRemoteDmsgServers implements API.
func (mc *mockRPCClient) GetRemoteDmsgServers(_ cipher.PubKey) ([]cipher.PubKey, error) {
	return []cipher.PubKey{}, nil
}

// DialDmsgRPC implements API.
func (mc *mockRPCClient) DialDmsgRPC(_ cipher.PubKey) (net.Conn, error) {
	return nil, fmt.Errorf("mock: DialDmsgRPC not implemented")
}

// GetPreferredDmsgServer implements API.
func (mc *mockRPCClient) GetPreferredDmsgServer(_ cipher.PubKey) (cipher.PubKey, error) {
	return cipher.PubKey{}, nil
}

// BandwidthTest implements API.
func (mc *mockRPCClient) BandwidthTest(_ BandwidthTestConfig) (BandwidthResult, error) {
	return BandwidthResult{}, nil
}

// DmsgBandwidthTest implements API.
func (mc *mockRPCClient) DmsgBandwidthTest(_ BandwidthTestConfig) (BandwidthResult, error) {
	return BandwidthResult{}, nil
}

// TestVisor implements API.
func (mc *mockRPCClient) TestVisor(_ PingConfig) ([]TestResult, error) {
	return []TestResult{}, nil
}

// TestProxy implements API.
func (mc *mockRPCClient) TestProxy(_ ProxyTestConfig) ([]ProxyTestResult, error) {
	return []ProxyTestResult{}, nil
}

// ReinitiateModule implements API.
func (mc *mockRPCClient) ReinitiateModule(_ string) error {
	return nil
}

// StartUIServer implements API.
func (mc *mockRPCClient) StartUIServer(_ string) error {
	return nil
}

// StopUIServer implements API.
func (mc *mockRPCClient) StopUIServer() error {
	return nil
}

// UIServerStatus implements API.
func (mc *mockRPCClient) UIServerStatus() (*UIServerStatus, error) {
	return &UIServerStatus{}, nil
}

// EmbeddedProxies implements API.
func (mc *mockRPCClient) EmbeddedProxies() (*EmbeddedProxiesStatus, error) {
	return &EmbeddedProxiesStatus{}, nil
}

// SetEmbeddedProxyEnabled implements API.
func (mc *mockRPCClient) SetEmbeddedProxyEnabled(_ string, _ bool) error {
	return nil
}

// SetEmbeddedProxyUpstream implements API.
func (mc *mockRPCClient) SetEmbeddedProxyUpstream(_, _ string) error {
	return nil
}

// SetEmbeddedProxyBind implements API.
func (mc *mockRPCClient) SetEmbeddedProxyBind(_, _ string) error {
	return nil
}

// SkynetHTTP implements API.
func (mc *mockRPCClient) SkynetHTTP(_ SkynetHTTPRequest) (*SkynetHTTPResponse, error) {
	return &SkynetHTTPResponse{StatusCode: 200, Status: "OK"}, nil
}

// DmsgHTTP implements API.
func (mc *mockRPCClient) DmsgHTTP(_ DmsgHTTPRequest) (*DmsgHTTPResponse, error) {
	return &DmsgHTTPResponse{StatusCode: 200, Status: "OK"}, nil
}

// VisorSCP implements API.
func (mc *mockRPCClient) VisorSCP(_ VisorSCPRequest) error {
	return nil
}

// VisorSCPProgress implements API.
func (mc *mockRPCClient) VisorSCPProgress(_ string) (*VisorSCPTransferred, error) {
	return &VisorSCPTransferred{}, nil
}

// VisorSCPTree implements API.
func (mc *mockRPCClient) VisorSCPTree(_ VisorSCPTreeRequest) (*VisorSCPTreeResult, error) {
	return &VisorSCPTreeResult{}, nil
}

// VisorSCPCancel implements API.
func (mc *mockRPCClient) VisorSCPCancel(_ string) error {
	return nil
}

// VisorCat implements API.
func (mc *mockRPCClient) VisorCat(_ VisorCatRequest) (*VisorCatResponse, error) {
	return &VisorCatResponse{LocalAddr: "127.0.0.1:0"}, nil
}

// DmsgProbe implements API.
func (mc *mockRPCClient) DmsgProbe(_ cipher.PubKey, _ uint16) (bool, error) {
	return true, nil
}

// DmsgProbeReason implements API.
func (mc *mockRPCClient) DmsgProbeReason(_ cipher.PubKey, _ uint16) (bool, string, error) {
	return true, "", nil
}

// DmsgProbeViaServer implements API.
func (mc *mockRPCClient) DmsgProbeViaServer(_ cipher.PubKey, _ uint16, _ cipher.PubKey) (bool, error) {
	return true, nil
}

// SkynetProbe implements API.
func (mc *mockRPCClient) SkynetProbe(_ cipher.PubKey, _ uint16) (bool, error) {
	return true, nil
}

// DmsgConnectAll implements API.
func (mc *mockRPCClient) DmsgConnectAll() (*DmsgConnectAllResult, error) {
	return &DmsgConnectAllResult{}, nil
}

// SetDmsgSessionsCount implements API.
func (mc *mockRPCClient) SetDmsgSessionsCount(_ int) (*DmsgConnectAllResult, error) {
	return &DmsgConnectAllResult{}, nil
}

// DmsgSessions implements API.
func (mc *mockRPCClient) DmsgSessions() (*DmsgClientSessions, error) {
	return &DmsgClientSessions{}, nil
}

func (mc *mockRPCClient) DmsgConverge(_ []string) (*DmsgConvergeResult, error) {
	return &DmsgConvergeResult{}, nil
}

// RegisterCXOFeed implements API.
func (mc *mockRPCClient) RegisterCXOFeed(_ string, _ uint16, _ string) error { return nil }

// UnregisterCXOFeed implements API.
func (mc *mockRPCClient) UnregisterCXOFeed(_ string) error { return nil }

// ListCXOFeeds implements API.
func (mc *mockRPCClient) ListCXOFeeds() []feedlist.Entry { return nil }

// PairAdd implements API.
func (mc *mockRPCClient) PairAdd(_ cipher.PubKey) error { return nil }

// PairList implements API.
func (mc *mockRPCClient) PairList() ([]PairInfo, error) { return nil, nil }

// PairRemove implements API.
func (mc *mockRPCClient) PairRemove(_ cipher.PubKey) error { return nil }

// PairMarkActive implements API.
func (mc *mockRPCClient) PairMarkActive(_ cipher.PubKey) error { return nil }

// PairSend implements API.
func (mc *mockRPCClient) PairSend(_ cipher.PubKey, _ string) (string, error) { return "", nil }

// PairDelete implements API.
func (mc *mockRPCClient) PairDelete(_ cipher.PubKey, _ string) error { return nil }

// PairPoll implements API.
func (mc *mockRPCClient) PairPoll(_ time.Time) ([]PairMessage, error) { return nil, nil }

// GroupCreate implements API.
func (mc *mockRPCClient) GroupCreate(_ GroupCreateArgs) (GroupInfo, string, error) {
	return GroupInfo{}, "", nil
}

// GroupJoin implements API.
func (mc *mockRPCClient) GroupJoin(_ GroupJoinArgs) (GroupInfo, error) { return GroupInfo{}, nil }

// ProfileGet implements API.
func (mc *mockRPCClient) ProfileGet() (Profile, error) { return Profile{}, nil }

// ProfileSet implements API.
func (mc *mockRPCClient) ProfileSet(_ ProfileSetArgs) (Profile, error) { return Profile{}, nil }

// ProfileFetch implements API.
func (mc *mockRPCClient) ProfileFetch(_ cipher.PubKey) (Profile, error) { return Profile{}, nil }

// GroupResolve implements API.
func (mc *mockRPCClient) GroupResolve(_ GroupResolveArgs) (GroupResolveResult, error) {
	return GroupResolveResult{}, nil
}

// GroupSetListed implements API.
func (mc *mockRPCClient) GroupSetListed(_ string, _ bool) (GroupInfo, error) { return GroupInfo{}, nil }

// GroupSetMeta implements API.
func (mc *mockRPCClient) GroupSetMeta(_ GroupSetMetaArgs) (GroupInfo, error) {
	return GroupInfo{}, nil
}

// GroupRefreshMeta implements API.
func (mc *mockRPCClient) GroupRefreshMeta(_ string) (GroupInfo, error) { return GroupInfo{}, nil }

// GroupCatalog implements API.
func (mc *mockRPCClient) GroupCatalog(_ cipher.PubKey) ([]GroupCatalogEntry, bool, error) {
	return nil, false, nil
}

// GroupAskAgain implements API.
func (mc *mockRPCClient) GroupAskAgain(_ string) (GroupInfo, error) { return GroupInfo{}, nil }

// GroupList implements API.
func (mc *mockRPCClient) GroupList() ([]GroupInfo, error) { return nil, nil }

// GroupGet implements API.
func (mc *mockRPCClient) GroupGet(_ string) (GroupInfo, error) { return GroupInfo{}, nil }

// GroupInvite implements API.
func (mc *mockRPCClient) GroupInvite(_ string) (string, error) { return "", nil }

// GroupAddMember implements API.
func (mc *mockRPCClient) GroupAddMember(_ string, _ cipher.PubKey) (GroupInfo, error) {
	return GroupInfo{}, nil
}

// GroupJoinRequests implements API.
func (mc *mockRPCClient) GroupJoinRequests(_ string) ([]GroupJoinRequest, error) { return nil, nil }

// GroupApproveJoin implements API.
func (mc *mockRPCClient) GroupApproveJoin(_ string, _ cipher.PubKey) (GroupInfo, error) {
	return GroupInfo{}, nil
}

// GroupDenyJoin implements API.
func (mc *mockRPCClient) GroupDenyJoin(_ string, _ cipher.PubKey) error { return nil }

// GroupRemoveMember implements API.
func (mc *mockRPCClient) GroupRemoveMember(_ string, _ cipher.PubKey) (GroupInfo, error) {
	return GroupInfo{}, nil
}

// GroupBanMember implements API.
func (mc *mockRPCClient) GroupBanMember(_ string, _ cipher.PubKey) (GroupInfo, error) {
	return GroupInfo{}, nil
}

// GroupUnbanMember implements API.
func (mc *mockRPCClient) GroupUnbanMember(_ string, _ cipher.PubKey) (GroupInfo, error) {
	return GroupInfo{}, nil
}

// GroupMuteMember implements API.
func (mc *mockRPCClient) GroupMuteMember(_ string, _ cipher.PubKey) (GroupInfo, error) {
	return GroupInfo{}, nil
}

// GroupUnmuteMember implements API.
func (mc *mockRPCClient) GroupUnmuteMember(_ string, _ cipher.PubKey) (GroupInfo, error) {
	return GroupInfo{}, nil
}

// GroupSetReadOnly implements API.
func (mc *mockRPCClient) GroupSetReadOnly(_ string, _ bool) (GroupInfo, error) {
	return GroupInfo{}, nil
}

// GroupPromoteAdmin implements API.
func (mc *mockRPCClient) GroupPromoteAdmin(_ string, _ cipher.PubKey) (GroupInfo, error) {
	return GroupInfo{}, nil
}

// GroupSetJoinPoW implements API.
func (mc *mockRPCClient) GroupSetJoinPoW(_ string, _ uint8) (GroupInfo, error) {
	return GroupInfo{}, ErrNotImplemented
}

// GroupSetPeerBackfill implements API.
func (mc *mockRPCClient) GroupSetPeerBackfill(_ string, _ bool) (GroupInfo, error) {
	return GroupInfo{}, ErrNotImplemented
}

// GroupRotateKey implements API.
func (mc *mockRPCClient) GroupRotateKey(_ string) (GroupInfo, error) {
	return GroupInfo{}, ErrNotImplemented
}

// GroupDemoteAdmin implements API.
func (mc *mockRPCClient) GroupDemoteAdmin(_ string, _ cipher.PubKey) (GroupInfo, error) {
	return GroupInfo{}, nil
}

// GroupSend implements API.
func (mc *mockRPCClient) GroupSend(_ GroupSendArgs) error { return nil }

// GroupFileKey implements API.
func (mc *mockRPCClient) GroupFileKey(_ GroupFileKeyArgs) (GroupFileKeyResult, error) {
	return GroupFileKeyResult{}, nil
}

// GroupUnsend implements API.
func (mc *mockRPCClient) GroupUnsend(_ GroupUnsendArgs) error { return nil }

// GroupRemoveMessage implements API.
func (mc *mockRPCClient) GroupRemoveMessage(_ GroupRemoveMessageArgs) error { return nil }

// GroupPin implements API.
func (mc *mockRPCClient) GroupPin(_ GroupPinArgs) (GroupInfo, error) { return GroupInfo{}, nil }

// GroupSetPermissions implements API.
func (mc *mockRPCClient) GroupSetPermissions(_ GroupPermissionsArgs) (GroupInfo, error) {
	return GroupInfo{}, nil
}

// GroupPoll implements API.
func (mc *mockRPCClient) GroupPoll(_ time.Time) ([]GroupMessage, error) { return nil, nil }

// GroupWait implements API.
func (mc *mockRPCClient) GroupWait(_ time.Time, _ time.Duration) ([]GroupMessage, error) {
	return nil, nil
}

// GroupDelete implements API.
func (mc *mockRPCClient) GroupDelete(_ string) error { return nil }

// GroupForget implements API.
func (mc *mockRPCClient) GroupForget(_ string) error { return nil }

// GroupLeave implements API.
func (mc *mockRPCClient) GroupLeave(_ string) error { return nil }

// VoiceCall implements API.
func (mc *mockRPCClient) VoiceCall(_ cipher.PubKey) (string, error) { return "", nil }

// VoiceHangup implements API.
func (mc *mockRPCClient) VoiceHangup(_ string) error { return nil }

// VoiceActive implements API.
func (mc *mockRPCClient) VoiceActive() ([]string, error) { return nil, nil }

// VoiceAnswer implements API.
func (mc *mockRPCClient) VoiceAnswer(_ string) error { return nil }

// VoiceDecline implements API.
func (mc *mockRPCClient) VoiceDecline(_ string) error { return nil }

// VoiceDial implements API.
func (mc *mockRPCClient) VoiceDial(_ cipher.PubKey) (string, error) { return "", nil }

// VoiceDialing implements API.
func (mc *mockRPCClient) VoiceDialing() ([]VoiceDialingInfo, error) { return nil, nil }

// VoiceIncoming implements API.
func (mc *mockRPCClient) VoiceIncoming() ([]string, error) { return nil, nil }

// VoiceSetRingback implements API.
func (mc *mockRPCClient) VoiceSetRingback(_ VoiceRingback) error { return nil }

// VoiceSetBlocked implements API.
func (mc *mockRPCClient) VoiceSetBlocked(_ []cipher.PubKey) error { return nil }

// VoiceSetApproval implements API.
func (mc *mockRPCClient) VoiceSetApproval(_ VoiceApproval) error { return nil }

// VoiceRefused implements API.
func (mc *mockRPCClient) VoiceRefused() ([]VoiceRefusedInfo, error) { return nil, nil }

// VoiceRingback implements API.
func (mc *mockRPCClient) VoiceRingback() (VoiceRingback, error) { return VoiceRingback{}, nil }

// VoiceDialRingback implements API.
func (mc *mockRPCClient) VoiceDialRingback(_ string) (VoiceRingback, error) {
	return VoiceRingback{}, nil
}

// VoiceCallAudio implements API.
func (mc *mockRPCClient) VoiceCallAudio(_ string) (sent, recv []int16, err error) {
	return nil, nil, nil
}

// VoiceCallDevices implements API.
func (mc *mockRPCClient) VoiceCallDevices(_ string) (VoiceDevices, error) {
	return VoiceDevices{}, nil
}

// VoiceMute implements API.
func (mc *mockRPCClient) VoiceMute(_ string, _, _ bool) error {
	return nil
}

// GroupHistory implements API.
func (mc *mockRPCClient) GroupHistory(_ string, _ int) ([]GroupMessage, error) { return nil, nil }

// GroupHistoryPage implements API.
func (mc *mockRPCClient) GroupHistoryPage(_ GroupHistoryPageArgs) ([]GroupMessage, error) {
	return nil, nil
}

// GroupHistoryGroups implements API.
func (mc *mockRPCClient) GroupHistoryGroups() ([]string, error) { return nil, nil }

// TPSStatus implements API.
func (mc *mockRPCClient) TPSStatus() (*TPSStatus, error) {
	return &TPSStatus{Enabled: false}, nil
}

// TPSAddTransport implements API.
func (mc *mockRPCClient) TPSAddTransport(_, _ cipher.PubKey, _ string) (*TPSTransportResponse, error) {
	return nil, fmt.Errorf("TPS not available in mock")
}

// TPSRemoveTransport implements API.
func (mc *mockRPCClient) TPSRemoveTransport(_ cipher.PubKey, _ uuid.UUID) error {
	return fmt.Errorf("TPS not available in mock")
}

// TPSGetTransports implements API.
func (mc *mockRPCClient) TPSGetTransports(_ cipher.PubKey) ([]TPSTransportResponse, error) {
	return nil, fmt.Errorf("TPS not available in mock")
}

// GetTransportSetupNodes implements API.
func (mc *mockRPCClient) GetTransportSetupNodes() ([]cipher.PubKey, error) {
	return nil, nil
}

// GetTransportSetupNodesSorted implements API.
func (mc *mockRPCClient) GetTransportSetupNodesSorted() ([]cipher.PubKey, error) {
	return nil, nil
}

// GetRouteSetupNodesSorted implements API.
func (mc *mockRPCClient) GetRouteSetupNodesSorted() ([]cipher.PubKey, error) {
	return nil, nil
}

// GetTPSHealth implements API.
func (mc *mockRPCClient) GetTPSHealth() ([]NodeHealth, error) {
	return nil, nil
}

// GetRSNHealth implements API.
func (mc *mockRPCClient) GetRSNHealth() ([]NodeHealth, error) {
	return nil, nil
}

// RouteSetupStats implements API.
func (mc *mockRPCClient) RouteSetupStats() (*setupmetrics.StatsSnapshot, error) {
	return &setupmetrics.StatsSnapshot{}, nil
}

// ResetRouteSetupStats implements API.
func (mc *mockRPCClient) ResetRouteSetupStats() error {
	return nil
}

// TPSExternalHealthCheck implements API.
func (mc *mockRPCClient) TPSExternalHealthCheck(_ cipher.PubKey) error {
	return fmt.Errorf("external TPS not available in mock")
}

// TPSExternalAddTransport implements API.
func (mc *mockRPCClient) TPSExternalAddTransport(_, _, _ cipher.PubKey, _ string) (*TPSTransportResponse, error) {
	return nil, fmt.Errorf("external TPS not available in mock")
}

// TPSExternalGetTransports implements API.
func (mc *mockRPCClient) TPSExternalGetTransports(_, _ cipher.PubKey) ([]TPSTransportResponse, error) {
	return nil, fmt.Errorf("external TPS not available in mock")
}

// DmsgPorterStats implements API.
func (mc *mockRPCClient) DmsgPorterStats() (*DmsgPorterStatus, error) {
	return &DmsgPorterStatus{}, nil
}

// DmsgPorterReset implements API.
func (mc *mockRPCClient) DmsgPorterReset() (*DmsgPorterStatus, error) {
	return &DmsgPorterStatus{}, nil
}

// TransportRPCCall implements API.
func (mc *mockRPCClient) TransportRPCCall(_ cipher.PubKey, _ string, _ json.RawMessage) (json.RawMessage, error) {
	return nil, fmt.Errorf("not supported in mock")
}

// HVListVisors implements API.
func (mc *mockRPCClient) HVListVisors() ([]HVVisorEntry, error) {
	return nil, fmt.Errorf("not supported in mock")
}

// HVListDirectVisors implements API.
func (mc *mockRPCClient) HVListDirectVisors() ([]HVVisorEntry, error) {
	return nil, fmt.Errorf("not supported in mock")
}

// HVListVisorsTree implements API.
func (mc *mockRPCClient) HVListVisorsTree() (*HVVisorTree, error) {
	return nil, fmt.Errorf("not supported in mock")
}

// HVVisorSummary implements API.
func (mc *mockRPCClient) HVVisorSummary(_ cipher.PubKey) (*Summary, error) {
	return nil, fmt.Errorf("not supported in mock")
}

// HVForgetVisor implements API.
func (mc *mockRPCClient) HVForgetVisor(_ cipher.PubKey) error {
	return fmt.Errorf("not supported in mock")
}

// HVStartApp implements API.
func (mc *mockRPCClient) HVStartApp(_ cipher.PubKey, _ string) error {
	return fmt.Errorf("not supported in mock")
}

// HVStopApp implements API.
func (mc *mockRPCClient) HVStopApp(_ cipher.PubKey, _ string) error {
	return fmt.Errorf("not supported in mock")
}

// HVAppCatalog implements API.
func (mc *mockRPCClient) HVAppCatalog(_ cipher.PubKey) ([]CatalogEntry, error) {
	return nil, fmt.Errorf("not supported in mock")
}

// HVAddApp implements API.
func (mc *mockRPCClient) HVAddApp(_ cipher.PubKey, _, _ string) error {
	return fmt.Errorf("not supported in mock")
}

// HVSetMinHops implements API.
func (mc *mockRPCClient) HVSetMinHops(_ cipher.PubKey, _ uint16) error {
	return fmt.Errorf("not supported in mock")
}

// HVSetRewardAddress implements API.
func (mc *mockRPCClient) HVSetRewardAddress(_ cipher.PubKey, _ string) (string, error) {
	return "", fmt.Errorf("not supported in mock")
}

// HVRemoveTransport implements API.
func (mc *mockRPCClient) HVRemoveTransport(_ cipher.PubKey, _ uuid.UUID) error {
	return fmt.Errorf("not supported in mock")
}

// HVRemoveRoutingRule implements API.
func (mc *mockRPCClient) HVRemoveRoutingRule(_ cipher.PubKey, _ routing.RouteID) error {
	return fmt.Errorf("not supported in mock")
}

// HVAddTransport implements API.
func (mc *mockRPCClient) HVAddTransport(_, _ cipher.PubKey, _, _ string, _ time.Duration) (*TransportSummary, error) {
	return nil, fmt.Errorf("not supported in mock")
}

// HVSetPublicAutoconnect implements API.
func (mc *mockRPCClient) HVSetPublicAutoconnect(_ cipher.PubKey, _ bool) error {
	return fmt.Errorf("not supported in mock")
}

// HVSetCalculateRoutes implements API.
func (mc *mockRPCClient) HVSetCalculateRoutes(_ cipher.PubKey, _ bool) error {
	return fmt.Errorf("not supported in mock")
}

// HVReload implements API.
func (mc *mockRPCClient) HVReload(_ cipher.PubKey) error {
	return fmt.Errorf("not supported in mock")
}

// HVShutdown implements API.
func (mc *mockRPCClient) HVShutdown(_ cipher.PubKey) error {
	return fmt.Errorf("not supported in mock")
}

// HVServiceHealth implements API.
func (mc *mockRPCClient) HVServiceHealth(_ cipher.PubKey) ([]ServiceHealthEntry, error) {
	return nil, fmt.Errorf("not supported in mock")
}

// HVHostStats implements API.
func (mc *mockRPCClient) HVHostStats(_ cipher.PubKey) (*HostStatsInfo, error) {
	return nil, fmt.Errorf("not supported in mock")
}

// HVDmsgSessions implements API.
func (mc *mockRPCClient) HVDmsgSessions(_ cipher.PubKey) (*DmsgClientSessions, error) {
	return nil, fmt.Errorf("not supported in mock")
}

// HVDmsgConnectAll implements API.
func (mc *mockRPCClient) HVDmsgConnectAll(_ cipher.PubKey) (*DmsgConnectAllResult, error) {
	return nil, fmt.Errorf("not supported in mock")
}

// HVSetDmsgSessionsCount implements API.
func (mc *mockRPCClient) HVSetDmsgSessionsCount(_ cipher.PubKey, _ int) (*DmsgConnectAllResult, error) {
	return nil, fmt.Errorf("not supported in mock")
}

// HVLogsSince implements API.
func (mc *mockRPCClient) HVLogsSince(_ cipher.PubKey, _ time.Time, _ string) ([]string, error) {
	return nil, fmt.Errorf("not supported in mock")
}

// HVSetAutoStart implements API.
func (mc *mockRPCClient) HVSetAutoStart(_ cipher.PubKey, _ string, _ bool) error {
	return fmt.Errorf("not supported in mock")
}

// HVEmbeddedProxies implements API.
func (mc *mockRPCClient) HVEmbeddedProxies(_ cipher.PubKey) (*EmbeddedProxiesStatus, error) {
	return nil, fmt.Errorf("not supported in mock")
}

// HVSetEmbeddedProxyEnabled implements API.
func (mc *mockRPCClient) HVSetEmbeddedProxyEnabled(_ cipher.PubKey, _ string, _ bool) error {
	return fmt.Errorf("not supported in mock")
}

// HVSetEmbeddedProxyUpstream implements API.
func (mc *mockRPCClient) HVSetEmbeddedProxyUpstream(_ cipher.PubKey, _, _ string) error {
	return fmt.Errorf("not supported in mock")
}

// HVListTCPPorts implements API.
func (mc *mockRPCClient) HVListTCPPorts(_ cipher.PubKey) ([]int, error) {
	return nil, fmt.Errorf("not supported in mock")
}

// HVRegisterTCPPort implements API.
func (mc *mockRPCClient) HVRegisterTCPPort(_ cipher.PubKey, _ int) error {
	return fmt.Errorf("not supported in mock")
}

// HVDeregisterTCPPort implements API.
func (mc *mockRPCClient) HVDeregisterTCPPort(_ cipher.PubKey, _ int) error {
	return fmt.Errorf("not supported in mock")
}

// HVListForwardedPorts implements API.
func (mc *mockRPCClient) HVListForwardedPorts(_ cipher.PubKey) ([]ForwardedPort, error) {
	return nil, fmt.Errorf("not supported in mock")
}

// HVRegisterForwardedPort implements API.
func (mc *mockRPCClient) HVRegisterForwardedPort(_ cipher.PubKey, _ ForwardedPort) error {
	return fmt.Errorf("not supported in mock")
}

// HVUpdateForwardedPort implements API.
func (mc *mockRPCClient) HVUpdateForwardedPort(_ cipher.PubKey, _ ForwardedPort) error {
	return fmt.Errorf("not supported in mock")
}

// DmsgPorterDiag implements API.
func (mc *mockRPCClient) DmsgPorterDiag() (*netutil.EphemeralDiagResult, error) {
	return &netutil.EphemeralDiagResult{TypeCount: map[string]int{}}, nil
}

// AddHypervisor implements API.
func (mc *mockRPCClient) AddHypervisor(_ cipher.PubKey) error {
	return nil
}

// PendingHypervisors implements API.
func (mc *mockRPCClient) PendingHypervisors() ([]PendingHypervisor, error) {
	return nil, nil
}

// ApproveHypervisor implements API.
func (mc *mockRPCClient) ApproveHypervisor(_ string) (cipher.PubKey, error) {
	return cipher.PubKey{}, nil
}

// NewPairCode implements API.
func (mc *mockRPCClient) NewPairCode(_ time.Duration) (PairCode, error) {
	return PairCode{}, nil
}

// RemoveHypervisor implements API.
func (mc *mockRPCClient) RemoveHypervisor(_ cipher.PubKey) error {
	return nil
}

// RemoveAllHypervisors implements API.
func (mc *mockRPCClient) RemoveAllHypervisors() (int, error) {
	return 0, nil
}

// HypervisorNotice implements API. A mock visor never says goodbye.
func (mc *mockRPCClient) HypervisorNotice() (string, error) {
	return "", nil
}

// SetHypervisorPassword implements API.
func (mc *mockRPCClient) SetHypervisorPassword(string, string) error {
	return nil
}

// SetHypervisorPasswordForce implements API.
func (mc *mockRPCClient) SetHypervisorPasswordForce(string) error {
	return nil
}

// DmsgSetMinSessions implements API.
func (mc *mockRPCClient) DmsgSetMinSessions(_ int) error {
	return nil
}

// DmsgReconnect implements API.
func (mc *mockRPCClient) DmsgReconnect() (int, error) {
	return 0, nil
}

// CheckAREntry implements API.
func (mc *mockRPCClient) CheckAREntry(_ string) ([]string, error) {
	return nil, nil
}

// ARSelfInfo implements API.
func (mc *mockRPCClient) ARSelfInfo() (*ARSelfRegistration, error) {
	return &ARSelfRegistration{}, nil
}

// Close implements API.
func (mc *mockRPCClient) Close() error {
	return nil
}

// MailStatus implements API.
func (mc *mockRPCClient) MailStatus() (*MailStatus, error) { return &MailStatus{}, nil }

// MailList implements API.
func (mc *mockRPCClient) MailList(string) ([]skymail.Summary, error) { return nil, nil }

// MailRead implements API.
func (mc *mockRPCClient) MailRead(string, string) (*skymail.Rendered, error) {
	return &skymail.Rendered{}, nil
}

// MailRaw implements API.
func (mc *mockRPCClient) MailRaw(string, string) ([]byte, error) { return nil, nil }

// MailSend implements API.
func (mc *mockRPCClient) MailSend(skymail.Outgoing) (*skymail.SendResult, error) {
	return &skymail.SendResult{}, nil
}

// MailDelete implements API.
func (mc *mockRPCClient) MailDelete(string, string) error { return nil }

// MailMarkUnread implements API.
func (mc *mockRPCClient) MailMarkUnread(string, string) error { return nil }

// MailRetry implements API.
func (mc *mockRPCClient) MailRetry(string) error { return nil }

// MailSetWhitelist implements API.
func (mc *mockRPCClient) MailSetWhitelist([]cipher.PubKey) error { return nil }

// MailAttachment implements API.
func (mc *mockRPCClient) MailAttachment(string, string, int) (*skymail.AttachmentData, error) {
	return &skymail.AttachmentData{}, nil
}

// MailSetSettings implements API.
func (mc *mockRPCClient) MailSetSettings(MailSettingsUpdate) error { return nil }

// Skyenv implements API.
func (mc *mockRPCClient) Skyenv() (autoconfigcmd.SkyenvState, error) {
	return autoconfigcmd.SkyenvState{}, nil
}

// SetSkyenv implements API.
func (mc *mockRPCClient) SetSkyenv(_ autoconfigcmd.SkyenvEdits) (autoconfigcmd.SkyenvState, error) {
	return autoconfigcmd.SkyenvState{}, nil
}

// EmbeddedServiceControl implements API.
func (mc *mockRPCClient) EmbeddedServiceControl(_, _ string) error {
	return nil
}

// HostBridgeConnect implements API.
func (mc *mockRPCClient) HostBridgeConnect(string) error { return nil }

// HostBridgeDisconnect implements API.
func (mc *mockRPCClient) HostBridgeDisconnect() error { return nil }

// HostBridgeStatus implements API.
func (mc *mockRPCClient) HostBridgeStatus() (HostBridgeStatus, error) {
	return HostBridgeStatus{}, nil
}

// HostBridgeForward implements API.
func (mc *mockRPCClient) HostBridgeForward(host, local string) (HostBridgeForward, error) {
	return HostBridgeForward{Host: host, Local: local}, nil
}

// HostBridgeUnforward implements API.
func (mc *mockRPCClient) HostBridgeUnforward(string) error { return nil }

// RewardAddressExposure implements API.
func (mc *mockRPCClient) RewardAddressExposure(addr string) (rewardconfig.AddressExposure, error) {
	return rewardconfig.AddressExposure{Address: addr, Balance: "0"}, nil
}

// ContactsList implements API.
func (mc *mockRPCClient) ContactsList() ([]contacts.Contact, error) { return nil, nil }

// ContactsPut implements API.
func (mc *mockRPCClient) ContactsPut(c contacts.Contact) (*contacts.Contact, error) { return &c, nil }

// ContactsDelete implements API.
func (mc *mockRPCClient) ContactsDelete(string) error { return nil }

// ContactsImport implements API.
func (mc *mockRPCClient) ContactsImport([]byte) (int, error) { return 0, nil }

// ContactsExport implements API.
func (mc *mockRPCClient) ContactsExport() ([]byte, error) { return nil, nil }

// NetworkMoved implements API.
func (mc *mockRPCClient) NetworkMoved(_ string) error {
	return nil
}

// NetworkSet implements API.
func (mc *mockRPCClient) NetworkSet(_ NetworkSettings) error {
	return nil
}

// NetworkEvent implements API.
func (mc *mockRPCClient) NetworkEvent(_ NetworkEvent) error {
	return nil
}

// DmsgAsyncStatus implements API.
func (mc *mockRPCClient) DmsgAsyncStatus() (*DmsgAsyncStatus, error) { return &DmsgAsyncStatus{}, nil }

// DmsgAsyncSend implements API.
func (mc *mockRPCClient) DmsgAsyncSend(DmsgAsyncSendRequest) (*DmsgAsyncSendResult, error) {
	return &DmsgAsyncSendResult{}, nil
}

// DmsgAsyncTake implements API.
func (mc *mockRPCClient) DmsgAsyncTake([]uint16) ([]dmsgasync.Message, error) { return nil, nil }

// DmsgAsyncSync implements API.
func (mc *mockRPCClient) DmsgAsyncSync() error { return nil }

// DmsgAsyncSettings implements API.
func (mc *mockRPCClient) DmsgAsyncSettings() (*DmsgAsyncSettings, error) {
	return &DmsgAsyncSettings{}, nil
}

// DmsgAsyncSetSettings implements API.
func (mc *mockRPCClient) DmsgAsyncSetSettings(map[string]string) error { return nil }

// SetSingleRewardAddress implements API.
func (mc *mockRPCClient) SetSingleRewardAddress(_ string) (string, error) {
	return "", nil
}

// HVSetSingleRewardAddress implements API.
func (mc *mockRPCClient) HVSetSingleRewardAddress(_ cipher.PubKey, _ string) (string, error) {
	return "", fmt.Errorf("not supported in mock")
}

// HVVisorHostnames implements API.
func (mc *mockRPCClient) HVVisorHostnames() ([]VisorHostname, error) {
	return nil, fmt.Errorf("not supported in mock")
}
