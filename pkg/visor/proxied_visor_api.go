// Package visor pkg/visor/proxied_visor_api.go c3-vis-core
// proxiedVisorAPI reaches a visor through the sub-hypervisor that has it, using its HVxxx
// RPCs. Methods without one return ErrProxyNotSupported.
package visor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/visor/rewardconfig"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// ErrProxyNotSupported is returned for methods with no HVxxx counterpart. The HTTP layer
// sends it as a 5xx so the hvui can say so.
var ErrProxyNotSupported = errors.New("operation not supported on proxied visor")

// proxiedVisorAPI is the API of a visor reachable only through a sub-hypervisor. Methods it
// does not override fall to proxyDefaultAPI's stubs.
type proxiedVisorAPI struct {
	proxyDefaultAPI
	targetPK cipher.PubKey
	hvAPI    visorapi.API
}

func newProxiedVisorAPI(targetPK cipher.PubKey, hvAPI visorapi.API) *proxiedVisorAPI {
	return &proxiedVisorAPI{targetPK: targetPK, hvAPI: hvAPI}
}

// --- Methods with direct HVxxx counterparts ---

func (p *proxiedVisorAPI) Summary() (*visorapi.Summary, error) {
	return p.hvAPI.HVVisorSummary(p.targetPK)
}

func (p *proxiedVisorAPI) Overview() (*visorapi.Overview, error) {
	// The full Summary includes Overview, which saves a second round-trip.
	s, err := p.hvAPI.HVVisorSummary(p.targetPK)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, ErrProxyNotSupported
	}
	return s.Overview, nil
}

func (p *proxiedVisorAPI) Health() (*visorapi.HealthInfo, error) {
	s, err := p.hvAPI.HVVisorSummary(p.targetPK)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, ErrProxyNotSupported
	}
	return s.Health, nil
}

func (p *proxiedVisorAPI) Uptime() (float64, error) {
	s, err := p.hvAPI.HVVisorSummary(p.targetPK)
	if err != nil {
		return 0, err
	}
	if s == nil {
		return 0, ErrProxyNotSupported
	}
	return s.Uptime, nil
}

func (p *proxiedVisorAPI) Apps() ([]*appserver.AppState, error) {
	s, err := p.hvAPI.HVVisorSummary(p.targetPK)
	if err != nil {
		return nil, err
	}
	if s == nil || s.Overview == nil {
		return nil, ErrProxyNotSupported
	}
	return s.Overview.Apps, nil
}

// App reads one app from the summary, which the app routes need before acting.
func (p *proxiedVisorAPI) App(appName string) (*appserver.AppState, error) {
	apps, err := p.Apps()
	if err != nil {
		return nil, err
	}
	for _, a := range apps {
		if a.Name == appName {
			return a, nil
		}
	}
	return nil, fmt.Errorf("app %q not found on %s", appName, p.targetPK)
}

func (p *proxiedVisorAPI) AppCatalog() ([]visorapi.CatalogEntry, error) {
	return p.hvAPI.HVAppCatalog(p.targetPK)
}

func (p *proxiedVisorAPI) AddApp(appName, binaryName string) error {
	return p.hvAPI.HVAddApp(p.targetPK, appName, binaryName)
}

func (p *proxiedVisorAPI) Transports(_ []string, _ []cipher.PubKey, _ bool) ([]*visorapi.TransportSummary, error) {
	s, err := p.hvAPI.HVVisorSummary(p.targetPK)
	if err != nil {
		return nil, err
	}
	if s == nil || s.Overview == nil {
		return nil, ErrProxyNotSupported
	}
	return s.Overview.Transports, nil
}

func (p *proxiedVisorAPI) RoutingRules() ([]routing.Rule, error) {
	s, err := p.hvAPI.HVVisorSummary(p.targetPK)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, ErrProxyNotSupported
	}
	out := make([]routing.Rule, 0, len(s.Routes))
	for _, r := range s.Routes {
		decoded, decodeErr := decodeRouteHex(r.Rule)
		if decodeErr != nil {
			continue
		}
		out = append(out, decoded)
	}
	return out, nil
}

func (p *proxiedVisorAPI) RouteGroups() ([]visorapi.RouteGroupInfo, error) {
	s, err := p.hvAPI.HVVisorSummary(p.targetPK)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, ErrProxyNotSupported
	}
	return s.RouteGroups, nil
}

func (p *proxiedVisorAPI) RoutingStats() (routing.RoutingTableStats, error) {
	return routing.RoutingTableStats{}, ErrProxyNotSupported
}

func (p *proxiedVisorAPI) GetMinHops() (uint16, error) {
	s, err := p.hvAPI.HVVisorSummary(p.targetPK)
	if err != nil {
		return 0, err
	}
	if s == nil {
		return 0, ErrProxyNotSupported
	}
	return s.MinHops, nil
}

func (p *proxiedVisorAPI) GetRewardAddress() (string, error) {
	s, err := p.hvAPI.HVVisorSummary(p.targetPK)
	if err != nil {
		return "", err
	}
	if s == nil {
		return "", ErrProxyNotSupported
	}
	return s.RewardAddress, nil
}

func (p *proxiedVisorAPI) HypervisorEnabled() bool {
	s, err := p.hvAPI.HVVisorSummary(p.targetPK)
	if err != nil || s == nil {
		return false
	}
	return s.Hypervisor
}

// --- Write-side methods with HVxxx counterparts ---

func (p *proxiedVisorAPI) StartApp(appName string) error {
	return p.hvAPI.HVStartApp(p.targetPK, appName)
}

func (p *proxiedVisorAPI) StopApp(appName string) error {
	return p.hvAPI.HVStopApp(p.targetPK, appName)
}

func (p *proxiedVisorAPI) SetAutoStart(appName string, autostart bool) error {
	return p.hvAPI.HVSetAutoStart(p.targetPK, appName, autostart)
}

func (p *proxiedVisorAPI) SetMinHops(n uint16) error {
	return p.hvAPI.HVSetMinHops(p.targetPK, n)
}

func (p *proxiedVisorAPI) SetCalculateRoutes(enabled bool) error {
	return p.hvAPI.HVSetCalculateRoutes(p.targetPK, enabled)
}

func (p *proxiedVisorAPI) SetRewardAddress(addr string) (string, error) {
	return p.hvAPI.HVSetRewardAddress(p.targetPK, addr)
}

func (p *proxiedVisorAPI) AddTransport(remote cipher.PubKey, tpType string, timeout time.Duration, label string, _ bool, _ bool) (*visorapi.TransportSummary, error) {
	return p.hvAPI.HVAddTransport(p.targetPK, remote, tpType, label, timeout)
}

func (p *proxiedVisorAPI) RemoveTransport(tid uuid.UUID) error {
	return p.hvAPI.HVRemoveTransport(p.targetPK, tid)
}

func (p *proxiedVisorAPI) RemoveRoutingRule(key routing.RouteID) error {
	return p.hvAPI.HVRemoveRoutingRule(p.targetPK, key)
}

func (p *proxiedVisorAPI) SetPublicAutoconnect(pAc bool) error {
	return p.hvAPI.HVSetPublicAutoconnect(p.targetPK, pAc)
}

func (p *proxiedVisorAPI) Reload() error {
	return p.hvAPI.HVReload(p.targetPK)
}

// Suspend, Resume and Suspended are local only, since a suspended visor drops off dmsg. Call
// them on the target's own RPC (CLIAddr).
func (p *proxiedVisorAPI) Suspend() error {
	return errors.New("suspend is local-only: a suspended visor drops off dmsg and cannot be reached or resumed via the hypervisor")
}

func (p *proxiedVisorAPI) Resume() error {
	return errors.New("resume is local-only: a suspended visor is unreachable over dmsg; resume it from its own host RPC")
}

func (p *proxiedVisorAPI) Suspended() (bool, error) {
	return false, errors.New("suspend state is not queryable over the hypervisor: a suspended visor is unreachable over dmsg")
}

func (p *proxiedVisorAPI) Shutdown() error {
	return p.hvAPI.HVShutdown(p.targetPK)
}

func (p *proxiedVisorAPI) ServiceHealth() ([]visorapi.ServiceHealthEntry, error) {
	return p.hvAPI.HVServiceHealth(p.targetPK)
}

func (p *proxiedVisorAPI) HostStats() (*visorapi.HostStatsInfo, error) {
	return p.hvAPI.HVHostStats(p.targetPK)
}

func (p *proxiedVisorAPI) LogsSince(timestamp time.Time, appName string) ([]string, error) {
	return p.hvAPI.HVLogsSince(p.targetPK, timestamp, appName)
}

func (p *proxiedVisorAPI) DMSGServers() ([]visorapi.DMSGServerInfo, error) {
	s, err := p.hvAPI.HVVisorSummary(p.targetPK)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, ErrProxyNotSupported
	}
	return s.DMSGServers, nil
}

// EmbeddedProxies / RegisterTCPPort / RegisterForwardedPort etc.
// reach the sub-hypervisor's HV methods directly.

func (p *proxiedVisorAPI) EmbeddedProxies() (*visorapi.EmbeddedProxiesStatus, error) {
	return p.hvAPI.HVEmbeddedProxies(p.targetPK)
}

func (p *proxiedVisorAPI) SetEmbeddedProxyEnabled(kind string, enable bool) error {
	return p.hvAPI.HVSetEmbeddedProxyEnabled(p.targetPK, kind, enable)
}

func (p *proxiedVisorAPI) SetEmbeddedProxyUpstream(kind, addr string) error {
	return p.hvAPI.HVSetEmbeddedProxyUpstream(p.targetPK, kind, addr)
}

func (p *proxiedVisorAPI) SetEmbeddedProxyBind(_, _ string) error {
	return ErrProxyNotSupported
}

func (p *proxiedVisorAPI) ListTCPPorts() ([]int, error) {
	return p.hvAPI.HVListTCPPorts(p.targetPK)
}

func (p *proxiedVisorAPI) RegisterTCPPort(localPort int) error {
	return p.hvAPI.HVRegisterTCPPort(p.targetPK, localPort)
}

func (p *proxiedVisorAPI) DeregisterTCPPort(localPort int) error {
	return p.hvAPI.HVDeregisterTCPPort(p.targetPK, localPort)
}

func (p *proxiedVisorAPI) ListForwardedPorts() ([]visorapi.ForwardedPort, error) {
	return p.hvAPI.HVListForwardedPorts(p.targetPK)
}

func (p *proxiedVisorAPI) RegisterForwardedPort(fp visorapi.ForwardedPort) error {
	return p.hvAPI.HVRegisterForwardedPort(p.targetPK, fp)
}

func (p *proxiedVisorAPI) UpdateForwardedPort(fp visorapi.ForwardedPort) error {
	return p.hvAPI.HVUpdateForwardedPort(p.targetPK, fp)
}

// decodeRouteHex decodes a hex rule from Summary back into a routing.Rule.
func decodeRouteHex(hexStr string) (routing.Rule, error) {
	// Matches visor.RoutingRules(). The view is informational, so use hex.DecodeString if a bit
	// exact round-trip is ever needed.
	if hexStr == "" {
		return nil, errors.New("empty rule")
	}
	rule, err := hexDecodeRule(hexStr)
	if err != nil {
		return nil, err
	}
	return rule, nil
}

// hexDecodeRule turns a hex string into a routing.Rule, which is a []byte.
func hexDecodeRule(s string) (routing.Rule, error) {
	b, err := hexToBytes(s)
	if err != nil {
		return nil, err
	}
	rule := routing.Rule(b)
	if err := rule.Validate(); err != nil {
		return nil, err
	}
	return rule, nil
}

func hexToBytes(s string) ([]byte, error) {
	// Avoid pulling encoding/hex import shuffle: decode pairwise.
	if len(s)%2 != 0 {
		return nil, errors.New("odd-length hex")
	}
	out := make([]byte, len(s)/2)
	for i := range out {
		hi, err := hexNibble(s[2*i])
		if err != nil {
			return nil, err
		}
		lo, err := hexNibble(s[2*i+1])
		if err != nil {
			return nil, err
		}
		out[i] = (hi << 4) | lo
	}
	return out, nil
}

func hexNibble(c byte) (byte, error) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', nil
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, nil
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, nil
	}
	return 0, errors.New("not hex")
}

// Compile-time guard.
var _ visorapi.API = (*proxiedVisorAPI)(nil)

// Suppress unused-import warnings on the doc-only imports.
var _ context.Context
var _ json.RawMessage

// RewardAddressExposure is chain data, so the hypervisor's own visor answers it.
func (p *proxiedVisorAPI) RewardAddressExposure(addr string) (rewardconfig.AddressExposure, error) {
	return p.hvAPI.RewardAddressExposure(addr)
}

func (p *proxiedVisorAPI) SetSingleRewardAddress(addr string) (string, error) {
	return p.hvAPI.HVSetSingleRewardAddress(p.targetPK, addr)
}
