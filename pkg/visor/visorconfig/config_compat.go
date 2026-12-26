// Package visorconfig pkg/visor/visorconfig/config_compat.go c3-vis-core
// Compatible unmarshaling of renamed keys. "dmsgpty" is still read, "pty" wins and is the
// one written. With neither, V1.Pty is nil (pty disabled).
package visorconfig

import (
	"encoding/json"

	"github.com/skycoin/skywire/pkg/alerts"
	"github.com/skycoin/skywire/pkg/cipher"
	dmsgspec "github.com/skycoin/skywire/pkg/dmsg/dmsgc/spec"
	"github.com/skycoin/skywire/pkg/services"
	tnspec "github.com/skycoin/skywire/pkg/transport/network/spec"
	tspec "github.com/skycoin/skywire/pkg/transport/spec"
)

// v1JSON mirrors V1's JSON fields without the mutex, to avoid copying it. It must stay in
// sync with V1, which compat_test checks.
type v1JSON struct {
	*Common

	Dmsg          *dmsgspec.DmsgConfig `json:"dmsg"`
	Pty           *Pty                 `json:"pty,omitempty"`
	Dmsgscp       *Dmsgscp             `json:"dmsgscp,omitempty"`
	LogServer     *LogServer           `json:"log_server,omitempty"`
	DmsgWeb       *DmsgWebConfig       `json:"dmsg_web,omitempty"`
	SkynetWeb     *SkynetWebConfig     `json:"skynet_web,omitempty"`
	Wisp          *WispConfig          `json:"wisp,omitempty"`
	HostBridge    *HostBridgeConfig    `json:"host_bridge,omitempty"`
	Resolvers     []ResolverConfig     `json:"resolvers,omitempty"`
	BrowseOrigin  *BrowseOriginConfig  `json:"browse_origin,omitempty"`
	SkymailBridge *SkymailBridgeConfig `json:"skymail_bridge,omitempty"`
	Skymail       *SkymailConfig       `json:"skymail,omitempty"`
	Alerts        *alerts.Settings     `json:"alerts,omitempty"`
	DmsgAsync     *DmsgAsyncConfig     `json:"dmsg_async,omitempty"`
	Rewards       *RewardsConfig       `json:"rewards,omitempty"`
	STCP          *tnspec.STCPConfig   `json:"skywire-tcp,omitempty"`
	Transport     *Transport           `json:"transport"`
	Routing       *Routing             `json:"routing"`
	Launcher      *Launcher            `json:"launcher"`

	EmbeddedServices     []services.Block `json:"embedded_services,omitempty"`
	DeploymentStatusAddr string           `json:"deployment_status_addr,omitempty"`

	Stats   *Stats        `json:"stats,omitempty"`
	Skychat *Skychat      `json:"skychat,omitempty"`
	Wallet  *WalletConfig `json:"wallet,omitempty"`

	CoinNodes []CoinNodeConfig `json:"coin_nodes,omitempty"`

	SurveyWhitelist     []cipher.PubKey `json:"survey_whitelist"`
	UserSurveyWhitelist []cipher.PubKey `json:"user_survey_whitelist,omitempty"`
	Hypervisors         []cipher.PubKey `json:"hypervisors"`
	CLIAddr             string          `json:"cli_addr"`

	HypervisorRPCRestricted bool `json:"hypervisor_rpc_restricted,omitempty"`

	KeyRing *KeyRing `json:"keyring,omitempty"`

	LogLevel             string                       `json:"log_level"`
	LogHookLevel         string                       `json:"log_hook_level,omitempty"`
	GCTraceSamples       int                          `json:"gc_trace_samples,omitempty"`
	LocalPath            string                       `json:"local_path"`
	Skyenv               string                       `json:"skyenv,omitempty"`
	StunServers          []string                     `json:"stun_servers"`
	ShutdownTimeout      Duration                     `json:"shutdown_timeout,omitempty"`
	Public               bool                         `json:"is_public"`
	PublicVisorConfig    *PublicVisorConfig           `json:"public_visor,omitempty"`
	GeoIP                string                       `json:"geoip"`
	PersistentTransports []tspec.PersistentTransports `json:"persistent_transports"`
	PtyFsMounts          []PtyFsMount                 `json:"pty_fs_mounts,omitempty"`
	ConfService          string                       `json:"conf_service,omitempty"`
	ConfServiceDmsg      string                       `json:"conf_service_dmsg,omitempty"`
	SurveyClientSK       string                       `json:"survey_client_sk,omitempty"`

	RewardAddress    string `json:"reward_address,omitempty"`
	RewardSystem     string `json:"reward_system,omitempty"`
	RewardSystemDmsg string `json:"reward_system_dmsg,omitempty"`
	MemoryLimit      string `json:"memory_limit,omitempty"`
	FlightRecorder   bool   `json:"flight_recorder,omitempty"`

	AppSettings map[string]AppSettingsEntry `json:"app_settings,omitempty"`

	Hypervisor *HypervisorConfig `json:"hypervisor,omitempty"`
}

// UnmarshalJSON decodes via v1JSON, seeded with v.Common so preset fields survive, and
// reads the legacy "dmsgpty" key when "pty" is absent.
func (v *V1) UnmarshalJSON(data []byte) error {
	mirror := v1JSON{Common: v.Common}
	if err := json.Unmarshal(data, &mirror); err != nil {
		return err
	}

	v.Common = mirror.Common
	v.Dmsg = mirror.Dmsg
	v.Pty = mirror.Pty
	v.Dmsgscp = mirror.Dmsgscp
	v.LogServer = mirror.LogServer
	v.DmsgWeb = mirror.DmsgWeb
	v.SkynetWeb = mirror.SkynetWeb
	v.Wisp = mirror.Wisp
	v.HostBridge = mirror.HostBridge
	v.Resolvers = mirror.Resolvers
	v.BrowseOrigin = mirror.BrowseOrigin
	v.SkymailBridge = mirror.SkymailBridge
	v.Skymail = mirror.Skymail
	v.Alerts = mirror.Alerts
	v.DmsgAsync = mirror.DmsgAsync
	v.Rewards = mirror.Rewards
	v.STCP = mirror.STCP
	v.Transport = mirror.Transport
	v.Routing = mirror.Routing
	v.Launcher = mirror.Launcher
	v.EmbeddedServices = mirror.EmbeddedServices
	v.DeploymentStatusAddr = mirror.DeploymentStatusAddr
	v.Stats = mirror.Stats
	v.Skychat = mirror.Skychat
	v.Wallet = mirror.Wallet
	v.CoinNodes = mirror.CoinNodes
	v.SurveyWhitelist = mirror.SurveyWhitelist
	v.UserSurveyWhitelist = mirror.UserSurveyWhitelist
	v.Hypervisors = mirror.Hypervisors
	v.CLIAddr = mirror.CLIAddr
	v.HypervisorRPCRestricted = mirror.HypervisorRPCRestricted
	v.KeyRing = mirror.KeyRing
	v.LogLevel = mirror.LogLevel
	v.LogHookLevel = mirror.LogHookLevel
	v.GCTraceSamples = mirror.GCTraceSamples
	v.LocalPath = mirror.LocalPath
	v.Skyenv = mirror.Skyenv
	v.StunServers = mirror.StunServers
	v.ShutdownTimeout = mirror.ShutdownTimeout
	v.Public = mirror.Public
	v.PublicVisorConfig = mirror.PublicVisorConfig
	v.GeoIP = mirror.GeoIP
	v.PersistentTransports = mirror.PersistentTransports
	v.PtyFsMounts = mirror.PtyFsMounts
	v.ConfService = mirror.ConfService
	v.ConfServiceDmsg = mirror.ConfServiceDmsg
	v.SurveyClientSK = mirror.SurveyClientSK
	v.RewardAddress = mirror.RewardAddress
	v.RewardSystem = mirror.RewardSystem
	v.RewardSystemDmsg = mirror.RewardSystemDmsg
	v.MemoryLimit = mirror.MemoryLimit
	v.FlightRecorder = mirror.FlightRecorder
	v.AppSettings = mirror.AppSettings
	v.Hypervisor = mirror.Hypervisor

	if v.Pty == nil {
		var legacy struct {
			Dmsgpty *Pty `json:"dmsgpty"`
		}
		if err := json.Unmarshal(data, &legacy); err == nil && legacy.Dmsgpty != nil {
			v.Pty = legacy.Dmsgpty
		}
	}
	return nil
}
