// Package visor pkg/visor/api_visor.go c3-vis-core
// api_visor.go contains visor lifecycle and status API methods.
package visor

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/ccding/go-stun/stun"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/visor/dmsgtracker"
	"github.com/skycoin/skywire/pkg/visor/rewardconfig"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// Overview implements API.
func (v *Visor) Overview() (*visorapi.Overview, error) {
	var tSummaries []*visorapi.TransportSummary
	var publicIP string
	var symmetricNAT bool
	var natType string
	if v == nil {
		return &visorapi.Overview{}, ErrVisorNotAvailable
	}

	// Collect transport summaries if transport manager and router are ready
	if v.tpM != nil && v.router != nil {
		v.tpM.WalkTransports(func(tp *transport.ManagedTransport) bool {
			tSummaries = append(tSummaries,
				newTransportSummary(v.tpM, tp, true, v.router.SetupIsTrusted(tp.Remote())))
			return true
		})
	}

	if sc := v.stun.client.Load(); v.isStunReady() && sc != nil {
		natType = sc.NATType.String()
		switch sc.NATType {
		case stun.NATNone, stun.NATFull, stun.NATRestricted, stun.NATPortRestricted:
			publicIP = sc.PublicIP.IP()
			symmetricNAT = false
		case stun.NATSymmetric, stun.NATSymmetricUDPFirewall:
			symmetricNAT = true
		case stun.NATError, stun.NATUnknown, stun.NATBlocked:
			symmetricNAT = false
			publicIP = sc.NATType.String()
		}
	}

	apps := []*appserver.AppState{}
	if v.appL != nil {
		apps = v.appL.AppStates()
	}

	var routesCount int
	if v.router != nil {
		routesCount = v.router.RoutesCount()
	}

	overview := &visorapi.Overview{
		PubKey:              v.conf.PK,
		BuildInfo:           buildinfo.Get(),
		AppProtoVersion:     visorapi.SupportedProtocolVersion,
		Apps:                apps,
		Transports:          tSummaries,
		RoutesCount:         routesCount,
		PublicIP:            publicIP,
		SymmetricNAT:        symmetricNAT,
		NATType:             natType,
		Hypervisors:         v.conf.Hypervisors,
		ConnectedHypervisor: v.connectedHypervisorPKs(),
	}

	// Add geolocation data if available
	v.geo.mu.RLock()
	if v.geo.data != nil {
		overview.CountryCode = v.geo.data.CountryCode
		overview.RegionName = v.geo.data.RegionName
		overview.CityName = v.geo.data.CityName
		overview.Latitude = v.geo.data.Latitude
		overview.Longitude = v.geo.data.Longitude
	}
	// Prefer the dmsg-observed IP over STUN, since it needs no UDP.
	if v.geo.publicIP != "" {
		overview.PublicIP = v.geo.publicIP
	}
	v.geo.mu.RUnlock()

	localIPs, err := netutil.DefaultNetworkInterfaceIPs()
	if err != nil {
		return nil, err
	}

	if len(localIPs) > 0 {
		// should be okay to have the first one, in the case of
		// active network interface, there's usually just a single IP
		overview.LocalIP = localIPs[0].String()
	}

	// Hostname is best effort. Under js it returns "js", so skip it and the UI falls back to the
	// public IP.
	if h, err := os.Hostname(); err == nil && runtime.GOOS != "js" {
		overview.Hostname = h
	}

	return overview, nil
}

// Summary implements API.
func (v *Visor) Summary() (*visorapi.Summary, error) {
	overview, err := v.Overview()
	if err != nil {
		return nil, fmt.Errorf("failed to get visor overview: %w", err)
	}

	health, err := v.Health()
	if err != nil {
		return nil, fmt.Errorf("failed to get health info: %w", err)
	}

	uptime, err := v.Uptime()
	if err != nil {
		return nil, fmt.Errorf("failed to get uptime: %w", err)
	}

	routes, err := v.RoutingRules()
	if err != nil {
		return nil, fmt.Errorf("failed to get routing rules: %w", err)
	}

	extraRoutes := make([]visorapi.RoutingRuleResp, 0, len(routes))
	for _, route := range routes {
		extraRoutes = append(extraRoutes, visorapi.RoutingRuleResp{
			Key:     route.KeyRouteID(),
			Rule:    hex.EncodeToString(route),
			Summary: route.Summary(),
		})
	}

	routeGroups, err := v.RouteGroups()
	if err != nil {
		v.log.WithError(err).Warn("Failed to get route groups for summary")
		routeGroups = nil
	}

	pts, err := v.conf.GetPersistentTransports()
	if err != nil {
		return nil, fmt.Errorf("failed to get persistent transports: %w", err)
	}

	dmsgStatValue := &dmsgtracker.DmsgClientSummary{}
	if v.isDTMReady() {
		if dmsgTracker, ok := v.dmsgTracker.manager.Get(v.conf.PK); ok {
			dmsgStatValue = &dmsgTracker
		}
	}

	// Get all connected DMSG servers (deprecated, for backward compatibility)
	var dmsgRelays []string
	var connectedDmsgServers []string
	if v.dmsgC != nil {
		connectedDmsgServers = v.dmsgC.ConnectedServersPK()
		dmsgRelays = v.dmsgC.ConnectedRelaysPK()
	}

	// Get DMSG servers with latency info
	dmsgServers, err := v.DMSGServers()
	if err != nil {
		v.log.WithError(err).Warn("Failed to get DMSG servers info")
		dmsgServers = nil
	}

	rewardAddress, err := v.GetRewardAddress()
	if err != nil {
		v.log.Warn(err)
	}

	// Reward-push verdict for the HV UI reward column (see reward_push.go).
	var rewardEligible *bool
	var rewardIneligibleReason string
	v.survey.mu.RLock()
	if v.survey.pushAttempted {
		e := v.survey.pushEligible
		rewardEligible = &e
		if !e {
			rewardIneligibleReason = v.survey.pushReason
		}
	}
	v.survey.mu.RUnlock()

	summary := &visorapi.Summary{
		Overview:               overview,
		Health:                 health,
		Uptime:                 uptime,
		Routes:                 extraRoutes,
		RouteGroups:            routeGroups,
		MinHops:                v.conf.Routing.MinHops,
		PersistentTransports:   pts,
		BuildTag:               runtime.GOOS + "_" + runtime.GOARCH,
		ConfigVersion:          v.conf.Common.Version,
		RewardAddress:          rewardAddress,
		RewardEligible:         rewardEligible,
		RewardIneligibleReason: rewardIneligibleReason,
		PublicAutoconnect:      v.conf.Transport.PublicAutoconnect,
		Public:                 v.conf.Public,
		DmsgStats:              dmsgStatValue,
		ConnectedDmsgServers:   connectedDmsgServers,
		DMSGServers:            dmsgServers,
		DmsgRelays:             dmsgRelays,
		Hypervisor:             v.HypervisorEnabled(),
		Load:                   collectLoadStats(),
	}
	conn := v.Connectivity()
	summary.Connectivity = &conn
	if v.conf.Hypervisor != nil {
		summary.HypervisorAddr = v.conf.Hypervisor.HTTPAddr
	}

	return summary, nil
}

// Health implements API.
func (v *Visor) Health() (*visorapi.HealthInfo, error) {
	if v.isServicesHealthy == nil {
		return &visorapi.HealthInfo{}, nil
	}
	hi := &visorapi.HealthInfo{
		ServicesHealth: v.isServicesHealthy.value(),
	}
	if v.isUptimeTrackerHealthy != nil {
		hi.UptimeTrackerHealth = v.isUptimeTrackerHealthy.value()
	}
	if v.isAutoconnectHealthy != nil {
		hi.AutoconnectHealth = v.isAutoconnectHealthy.value()
	}
	if v.isTransportabilityHealthy != nil {
		hi.TransportabilityHealth = v.isTransportabilityHealthy.value()
	}
	return hi, nil
}

// hvNotReadyErr tells "no hypervisor section" from "not yet initialized", so operators are
// not told to add a section they have.
func (v *Visor) hvNotReadyErr() error {
	if v.conf == nil || v.conf.Hypervisor == nil {
		return fmt.Errorf("hypervisor not configured — add \"hypervisor\" section to visor config")
	}
	return fmt.Errorf("hypervisor configured but not initialized yet — the visor may still be starting up (or its init stalled); check the visor log and retry")
}

// EnableHypervisor implements API.
func (v *Visor) EnableHypervisor() error {
	if v.hvInstance == nil {
		return v.hvNotReadyErr()
	}
	return v.hvInstance.Enable(context.Background())
}

// DisableHypervisor implements API.
func (v *Visor) DisableHypervisor() error {
	if v.hvInstance == nil {
		return nil
	}
	return v.hvInstance.Disable()
}

// HypervisorEnabled implements API.
func (v *Visor) HypervisorEnabled() bool {
	if v.hvInstance == nil {
		return false
	}
	return v.hvInstance.Enabled()
}

// HypervisorUIServing implements API. Reports whether the web UI is serving.
func (v *Visor) HypervisorUIServing() bool {
	if v.hvInstance == nil {
		return false
	}
	return v.hvInstance.UIServing()
}

// DmsgPortHits implements API. Returns inbound dmsg stream requests that hit a
// local port with no listener (dmsg error 306), keyed by (src PK, dst port).
func (v *Visor) DmsgPortHits() []dmsg.PortHit {
	if v.dmsgC == nil {
		return nil
	}
	return v.dmsgC.NoListenerHits()
}

// EnableHypervisorUIPersist starts the hypervisor web UI (RPC/tracking
// unaffected) and optionally persists the change.
func (v *Visor) EnableHypervisorUIPersist(persist bool) error {
	if v.hvInstance == nil {
		return v.hvNotReadyErr()
	}
	if err := v.hvInstance.EnableUI(); err != nil {
		return err
	}
	if persist {
		return v.persistHypervisorUIDisabled(false)
	}
	return nil
}

// DisableHypervisorUIPersist stops the hypervisor web UI but keeps the DMSG-RPC
// listener, managed-visor tracking, and `hv ls` running. Optionally persists.
func (v *Visor) DisableHypervisorUIPersist(persist bool) error {
	if v.hvInstance == nil {
		return v.hvNotReadyErr()
	}
	if err := v.hvInstance.DisableUI(); err != nil {
		return err
	}
	if persist {
		return v.persistHypervisorUIDisabled(true)
	}
	return nil
}

// SetHypervisorAuthPersist toggles the HV UI login without a visor restart, optionally
// saving it (see Hypervisor.SetAuth).
func (v *Visor) SetHypervisorAuthPersist(enable, persist bool) error {
	if v.hvInstance == nil {
		return v.hvNotReadyErr()
	}
	if err := v.hvInstance.SetAuth(enable); err != nil {
		return err
	}
	if persist {
		if v.conf.Hypervisor == nil {
			config := visorconfig.DefaultHypervisorConfig()
			v.conf.Hypervisor = &config
		}
		v.conf.Hypervisor.EnableAuth = enable
		return v.conf.Flush()
	}
	return nil
}

// HypervisorAuthEnabled reports whether the hypervisor web UI requires a
// login right now. False when this visor runs no hypervisor.
func (v *Visor) HypervisorAuthEnabled() bool {
	if v.hvInstance == nil {
		return false
	}
	return v.hvInstance.AuthEnabled()
}

// persistHypervisorUIDisabled writes the web-UI disable state to the config.
func (v *Visor) persistHypervisorUIDisabled(disable bool) error {
	if v.conf.Hypervisor == nil {
		config := visorconfig.DefaultHypervisorConfig()
		v.conf.Hypervisor = &config
	}
	v.conf.Hypervisor.UIDisable = disable
	return v.conf.Flush()
}

// EnableHypervisorPersist enables the hypervisor and optionally persists to config.
func (v *Visor) EnableHypervisorPersist(persist bool) error {
	if err := v.EnableHypervisor(); err != nil {
		return err
	}
	if persist {
		return v.persistHypervisorEnabled(true)
	}
	return nil
}

// DisableHypervisorPersist disables the hypervisor and optionally persists to config.
func (v *Visor) DisableHypervisorPersist(persist bool) error {
	if err := v.DisableHypervisor(); err != nil {
		return err
	}
	if persist {
		return v.persistHypervisorEnabled(false)
	}
	return nil
}

// persistHypervisorEnabled writes the hypervisor enable state to the config file.
func (v *Visor) persistHypervisorEnabled(enable bool) error {
	if v.conf.Hypervisor == nil {
		config := visorconfig.DefaultHypervisorConfig()
		v.conf.Hypervisor = &config
	}
	v.conf.Hypervisor.Enable = enable
	return v.conf.Flush()
}

// StartupComplete implements API.
func (v *Visor) StartupComplete() bool {
	select {
	case <-v.startupComplete:
		return true
	default:
		return false
	}
}

// Uptime implements API.
func (v *Visor) Uptime() (float64, error) {
	return time.Since(v.startedAt).Seconds(), nil
}

// UptimeHistory implements API from the uptime recorder, returning
// ErrUptimeRecorderUnavailable if it is not wired.
func (v *Visor) UptimeHistory(args visorapi.UptimeHistoryArgs) (*visorapi.UptimeHistoryResponse, error) {
	rec := v.UptimeRecorder()
	if rec == nil {
		return nil, ErrUptimeRecorderUnavailable
	}
	store := rec.Store()
	sessions, err := store.Sessions(args.Since)
	if err != nil {
		return nil, fmt.Errorf("read sessions: %w", err)
	}
	if args.Limit > 0 && args.Limit < len(sessions) {
		sessions = sessions[len(sessions)-args.Limit:]
	}
	resp := &visorapi.UptimeHistoryResponse{
		Current:  rec.CurrentSession(),
		Sessions: sessions,
	}
	if args.IncludeTimeline {
		date := args.TimelineDate
		if date.IsZero() {
			date = time.Now().UTC()
		}
		bm, err := store.Bitmap(date)
		if err != nil {
			return nil, fmt.Errorf("read timeline: %w", err)
		}
		resp.Timeline = bm
		resp.TimelineDate = date.UTC().Format("2006-01-02")
	}
	return resp, nil
}

// ErrUptimeRecorderUnavailable means the recorder failed to open or is not wired, unlike an
// empty history.
var ErrUptimeRecorderUnavailable = errors.New("service-self uptime recorder not configured")

// RuntimeStats implements API.
func (v *Visor) RuntimeStats() (*visorapi.RuntimeStatsInfo, error) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)

	return &visorapi.RuntimeStatsInfo{
		NumGoroutine:  runtime.NumGoroutine(),
		NumCPU:        runtime.NumCPU(),
		GOMAXPROCS:    runtime.GOMAXPROCS(0),
		GoVersion:     runtime.Version(),
		MemAlloc:      m.Alloc,
		MemTotalAlloc: m.TotalAlloc,
		MemSys:        m.Sys,
		MemHeapAlloc:  m.HeapAlloc,
		MemHeapSys:    m.HeapSys,
		NumGC:         m.NumGC,
	}, nil
}

// GoroutineDump implements API with pprof debug=2 stacks, for builds with no pprof listener
// such as browser tabs.
func (v *Visor) GoroutineDump() (string, error) {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return string(buf[:n]), nil
		}
		buf = make([]byte, 2*len(buf))
	}
}

// SetRewardAddress implements API, writing reward.txt and REWARDSKYADDR under autoconfig.
// The config value wins over reward.txt.
func (v *Visor) SetRewardAddress(p string) (string, error) {
	p, err := rewardconfig.ValidateRewardXpub(p)
	if err != nil {
		return "", err
	}
	if err := v.storeRewardAddress(p); err != nil {
		return p, err
	}
	// Refresh the survey in the background, since it can hang on the IP lookup.
	v.refreshRewardSurvey()
	return p, nil
}

// SetSingleRewardAddress implements API for a single address, refused if it has sent coins
// or the node cannot say.
func (v *Visor) SetSingleRewardAddress(p string) (string, error) {
	p, xpub, err := rewardconfig.ValidateRewardSetting(p, true)
	if err != nil {
		return "", err
	}
	if !xpub {
		e, err := v.RewardAddressExposure(p)
		if err != nil {
			return "", fmt.Errorf("could not check whether %s has sent coins, so it was not set: %w", p, err)
		}
		if e.Spent {
			return "", fmt.Errorf("%s: %w", p, rewardconfig.ErrAddressSpent)
		}
	}
	if err := v.storeRewardAddress(p); err != nil {
		return p, err
	}
	v.refreshRewardSurvey()
	return p, nil
}

// GetRewardAddress implements API.
func (v *Visor) GetRewardAddress() (string, error) {
	// Prefer config value
	if v.conf.RewardAddress != "" {
		return v.conf.RewardAddress, nil
	}
	// Fall back to reward file
	path := v.conf.LocalPath + "/" + skyenv.RewardFile
	rConfig, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("failed to read reward file: %v", err)
	}
	return strings.TrimSpace(string(rConfig)), nil
}

// DeleteRewardAddress implements API. It clears the address and survey in
// memory too, since GetRewardAddress and the survey read those before reward.txt.
func (v *Visor) DeleteRewardAddress() error {
	path := v.conf.LocalPath + "/" + skyenv.RewardFile
	err := os.Remove(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("error deleting file. err=%v", err)
	}
	v.conf.RewardAddress = ""
	v.mirrorChanges()
	v.survey.mu.Lock()
	if old := v.survey.data; !old.PubKey.Null() {
		old.SkycoinAddress = ""
		v.survey.optOut = old
	}
	v.survey.data = visorconfig.Survey{}
	v.survey.mu.Unlock()
	v.pushSurveyNow()
	return nil
}

// storeRewardAddress sets the address in memory, writes reward.txt and saves
// it to skywire.conf so the next autoconfig keeps it.
func (v *Visor) storeRewardAddress(p string) error {
	v.conf.RewardAddress = p
	path := v.conf.LocalPath + "/" + skyenv.RewardFile
	if err := os.WriteFile(path, []byte(p), 0600); err != nil {
		return fmt.Errorf("failed to write config to file. err=%v", err)
	}
	v.mirrorChanges()
	return nil
}

// Reload implements API.
func (v *Visor) Reload() error {
	return reload(v)
}

// Shutdown implements API.
func (v *Visor) Shutdown() error {
	defer os.Exit(0)
	// A part that never closes must not keep a halted visor running.
	time.AfterFunc(shutdownLimit, func() {
		v.log.Errorf("Shutdown did not finish within %s, exiting", shutdownLimit)
		os.Exit(0)
	})
	return v.Close()
}

// RuntimeLogs returns visor runtime logs
func (v *Visor) RuntimeLogs() (string, error) {
	// A query can race logstore wiring, so return empty rather than crash the visor.
	if v.logstore == nil {
		return "[]", nil
	}
	var builder strings.Builder
	builder.WriteString("[")
	logs, _ := v.logstore.GetLogs()
	builder.WriteString(strings.Join(logs, ","))
	builder.WriteString("]")
	return builder.String(), nil
}

// RuntimeLogsSince returns entries with log_line above since. Pass the last Latest to tail.
func (v *Visor) RuntimeLogsSince(since int64) (visorapi.RuntimeLogsDelta, error) {
	// Nil guard as in RuntimeLogs, since `cli visor log --follow` can race the wiring at
	// startup.
	if v.logstore == nil {
		return visorapi.RuntimeLogsDelta{}, nil
	}
	logs, dropped, latest := v.logstore.GetLogsSince(since)
	return visorapi.RuntimeLogsDelta{
		Entries: logs,
		Latest:  latest,
		Dropped: dropped,
	}, nil
}

// connectedHypervisorPKs returns the connected hypervisors, sorted for stable summaries.
func (v *Visor) connectedHypervisorPKs() []cipher.PubKey {
	v.initLock.RLock()
	out := make([]cipher.PubKey, 0, len(v.connectedHypervisors))
	for pk := range v.connectedHypervisors {
		out = append(out, pk)
	}
	v.initLock.RUnlock()
	// connectedHypervisors only says a dial loop runs for pk. List pk only
	// while a conn to it is up.
	out = slices.DeleteFunc(out, func(pk cipher.PubKey) bool { return !v.hvLinkConnected(pk) })
	slices.SortFunc(out, func(a, b cipher.PubKey) int {
		return cmp.Compare(a.String(), b.String())
	})
	return out
}
