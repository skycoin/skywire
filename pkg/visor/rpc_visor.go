// Package visor pkg/visor/rpc_visor.go c3-vis-core
package visor

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/pqbinding"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/util/rpcutil"
	"github.com/skycoin/skywire/pkg/visor/rewardconfig"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// Health returns health information about the visor
// StartupComplete returns whether the visor has finished initializing all modules.
func (r *RPC) StartupComplete(_ *struct{}, out *bool) (err error) {
	*out = r.visor.StartupComplete()
	return nil
}

// EnableHypervisor starts the hypervisor HTTP server and DMSG listener.
// If persist is true, the change is also written to the config file.
func (r *RPC) EnableHypervisor(persist *bool, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "EnableHypervisor", persist)(nil, &err)
	p := persist != nil && *persist
	return r.visor.EnableHypervisorPersist(p)
}

// DisableHypervisor stops the hypervisor HTTP server and disconnects remote visors.
// If persist is true, the change is also written to the config file.
func (r *RPC) DisableHypervisor(persist *bool, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "DisableHypervisor", persist)(nil, &err)
	p := persist != nil && *persist
	return r.visor.DisableHypervisorPersist(p)
}

// HypervisorEnabled returns whether the hypervisor is currently serving.
func (r *RPC) HypervisorEnabled(_ *struct{}, out *bool) (err error) {
	*out = r.visor.HypervisorEnabled()
	return nil
}

// EnableHypervisorUI starts only the hypervisor web UI; the DMSG-RPC listener
// and managed-visor tracking are unaffected. Persists when persist is true.
func (r *RPC) EnableHypervisorUI(persist *bool, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "EnableHypervisorUI", persist)(nil, &err)
	p := persist != nil && *persist
	return r.visor.EnableHypervisorUIPersist(p)
}

// DisableHypervisorUI stops only the hypervisor web UI; the DMSG-RPC listener,
// managed-visor tracking, and hv ls keep working. Persists when persist is true.
func (r *RPC) DisableHypervisorUI(persist *bool, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "DisableHypervisorUI", persist)(nil, &err)
	p := persist != nil && *persist
	return r.visor.DisableHypervisorUIPersist(p)
}

// SetHypervisorAuth turns the hypervisor web UI's login requirement on or off
// at runtime, cycling only the UI's HTTP listener. Persists when Persist is set.
func (r *RPC) SetHypervisorAuth(in *visorapi.SetHypervisorAuthIn, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "SetHypervisorAuth", in)(nil, &err)
	if in == nil {
		return errors.New("nil argument")
	}
	return r.visor.SetHypervisorAuthPersist(in.Enable, in.Persist)
}

// HypervisorAuthEnabled returns whether the hypervisor web UI requires a login.
func (r *RPC) HypervisorAuthEnabled(_ *struct{}, out *bool) (err error) {
	defer rpcutil.LogCall(r.log, "HypervisorAuthEnabled", nil)(out, &err)
	*out = r.visor.HypervisorAuthEnabled()
	return nil
}

// HypervisorUIServing returns whether the hypervisor web UI is serving.
func (r *RPC) HypervisorUIServing(_ *struct{}, out *bool) (err error) {
	*out = r.visor.HypervisorUIServing()
	return nil
}

// DmsgPortHits returns inbound dmsg stream requests that hit a local port with
// no listener (dmsg error 306), keyed by (src PK, dst port).
func (r *RPC) DmsgPortHits(_ *struct{}, out *[]dmsg.PortHit) (err error) {
	*out = r.visor.DmsgPortHits()
	return nil
}

func (r *RPC) Health(_ *struct{}, out *visorapi.HealthInfo) (err error) {
	defer rpcutil.LogCall(r.log, "Health", nil)(out, &err)

	healthInfo, err := r.visor.Health()
	if healthInfo != nil {
		*out = *healthInfo
	}

	return err
}

// GoroutineDump returns every goroutine's stack (pprof debug=2 text).
func (r *RPC) GoroutineDump(_ *struct{}, out *string) (err error) {
	defer rpcutil.LogCall(r.log, "GoroutineDump", nil)(nil, &err)
	*out, err = r.visor.GoroutineDump()
	return err
}

// RuntimeStats returns Go runtime statistics for the visor process.
func (r *RPC) RuntimeStats(_ *struct{}, out *visorapi.RuntimeStatsInfo) (err error) {
	defer rpcutil.LogCall(r.log, "RuntimeStats", nil)(out, &err)

	stats, err := r.visor.RuntimeStats()
	if stats != nil {
		*out = *stats
	}

	return err
}

// UptimeHistory returns the visor's session-level uptime history
// (one row per process incarnation, version-tagged) plus optionally
// today's 5-minute slot bitmap. Surfaces ErrUptimeRecorderUnavailable
// when the recorder isn't wired so the CLI can render a clear
// "(recorder unavailable)" instead of an empty list.
func (r *RPC) UptimeHistory(in *visorapi.UptimeHistoryArgs, out *visorapi.UptimeHistoryResponse) (err error) {
	defer rpcutil.LogCall(r.log, "UptimeHistory", in)(out, &err)
	if in == nil {
		in = &visorapi.UptimeHistoryArgs{}
	}
	hist, err := r.visor.UptimeHistory(*in)
	if hist != nil {
		*out = *hist
	}
	return err
}

// Uptime returns for how long the visor has been running in seconds
func (r *RPC) Uptime(_ *struct{}, out *float64) (err error) {
	defer rpcutil.LogCall(r.log, "Uptime", nil)(out, &err)

	uptime, err := r.visor.Uptime()
	*out = uptime

	return err
}

// SetRewardAddress sets the reward address and privacy setting in reward.txt
func (r *RPC) SetRewardAddress(p string, out *string) (err error) {
	defer rpcutil.LogCall(r.log, "SetRewardAddress", p)(out, &err)
	p, err = r.visor.SetRewardAddress(p)
	*out = p
	return err
}

// SetLANDmsgServer is called by the hypervisor to push LAN DMSG server info to this visor.
func (r *RPC) SetLANDmsgServer(info visorapi.LANDmsgServerInfo, out *bool) (err error) {
	defer rpcutil.LogCall(r.log, "SetLANDmsgServer", info)(out, &err)
	err = r.visor.SetLANDmsgServer(info)
	*out = err == nil
	return err
}

// GetRewardAddress reads the reward address from reward.txt
func (r *RPC) GetRewardAddress(_ *struct{}, out *string) (err error) {
	defer rpcutil.LogCall(r.log, "GetRewardAddress", nil)(out, &err)
	p, err := r.visor.GetRewardAddress()
	*out = p
	return err
}

// DeleteRewardAddress deletes the reward.txt
func (r *RPC) DeleteRewardAddress(_ *struct{}, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "DeleteRewardAddress", nil)(nil, &err)
	return r.visor.DeleteRewardAddress()
}

// Summary provides an extra summary of the AppNode.
func (r *RPC) Summary(_ *struct{}, out *visorapi.Summary) (err error) {
	defer rpcutil.LogCall(r.log, "Summary", nil)(out, &err)
	sum, err := r.visor.Summary()
	if err != nil {
		return err
	}
	*out = *sum
	return nil
}

// StateSnapshot provides a curated, secrets-free snapshot of the visor's live
// runtime state (see StateSnapshot in api_state.go).
func (r *RPC) StateSnapshot(_ *struct{}, out *visorapi.StateSnapshot) (err error) {
	defer rpcutil.LogCall(r.log, "StateSnapshot", nil)(out, &err)
	snap, err := r.visor.StateSnapshot()
	if err != nil {
		return err
	}
	*out = *snap
	return nil
}

// StateSnapshotProjected builds only the requested subtree(s) of the snapshot
// server-side, so a `--select mux` call skips the expensive transports build.
// See StateSnapshotProjected in api_state.go.
func (r *RPC) StateSnapshotProjected(in *visorapi.StateSnapshotReq, out *visorapi.StateSnapshot) (err error) {
	defer rpcutil.LogCall(r.log, "StateSnapshotProjected", in)(out, &err)
	var fields []string
	if in != nil {
		fields = in.Fields
	}
	snap, err := r.visor.StateSnapshotProjected(fields)
	if err != nil {
		return err
	}
	*out = *snap
	return nil
}

// Overview provides a overview of the AppNode.
func (r *RPC) Overview(_ *struct{}, out *visorapi.Overview) (err error) {
	defer rpcutil.LogCall(r.log, "Overview", nil)(out, &err)

	overview, err := r.visor.Overview()
	if overview != nil {
		*out = *overview
	}

	return err
}

// Reload reloads the config - without restarting the visor
func (r *RPC) Reload(_ *struct{}, _ *struct{}) (err error) {
	// @evanlinjin: do not defer this log statement, as the underlying visor.Logger will get closed.
	rpcutil.LogCall(r.log, "Reload", nil)(nil, nil)

	return r.visor.Reload()
}

// Suspend tears down all network subsystems, keeping the local RPC alive.
func (r *RPC) Suspend(_ *struct{}, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "Suspend", nil)(nil, &err)
	return r.visor.Suspend()
}

// Resume re-runs the module graph to bring a suspended visor back online.
func (r *RPC) Resume(_ *struct{}, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "Resume", nil)(nil, &err)
	return r.visor.Resume()
}

// Suspended reports whether the visor is currently suspended.
func (r *RPC) Suspended(_ *struct{}, out *bool) (err error) {
	defer rpcutil.LogCall(r.log, "Suspended", nil)(out, &err)
	*out, err = r.visor.Suspended()
	return err
}

// Shutdown shuts down visor.
func (r *RPC) Shutdown(_ *struct{}, _ *struct{}) (err error) {
	// @evanlinjin: do not defer this log statement, as the underlying visor.Logger will get closed.
	rpcutil.LogCall(r.log, "Shutdown", nil)(nil, nil)

	return r.visor.Shutdown()
}

// GetRuntimeConfig returns the visor's running config as JSON.
func (r *RPC) GetRuntimeConfig(_ *struct{}, out *[]byte) (err error) {
	defer rpcutil.LogCall(r.log, "GetRuntimeConfig", nil)(nil, &err)
	*out, err = r.visor.GetRuntimeConfig()
	return err
}

// SetRuntimeConfig validates rawJSON and writes it to the visor's
// on-disk config file. Visor restart is required for the change to
// take effect; this RPC does NOT trigger one.
func (r *RPC) SetRuntimeConfig(rawJSON *[]byte, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "SetRuntimeConfig", nil)(nil, &err)
	if rawJSON == nil {
		return errors.New("nil runtime config payload")
	}
	return r.visor.SetRuntimeConfig(*rawJSON)
}

// Skyenv returns the visor's /etc/skywire.conf settings. See api_skyenv.go.
func (r *RPC) Skyenv(_ *struct{}, out *visorapi.SkyenvState) (err error) {
	defer rpcutil.LogCall(r.log, "Skyenv", nil)(out, &err)
	st, err := r.visor.Skyenv()
	*out = st
	return err
}

// SetSkyenv edits /etc/skywire.conf the way `skywire autoconfig --<flag>` does.
func (r *RPC) SetSkyenv(edits *visorapi.SkyenvEdits, out *visorapi.SkyenvState) (err error) {
	// nil args: the values may be secrets.
	defer rpcutil.LogCall(r.log, "SetSkyenv", nil)(out, &err)
	if edits == nil {
		return errors.New("nil skyenv edits")
	}
	st, err := r.visor.SetSkyenv(*edits)
	*out = st
	return err
}

// SetConfigFields applies a field-by-field edit to the running visor's
// config. Live where a live setter is registered for the path, on-disk
// (restart-required) otherwise. See api_config_fields.go.
func (r *RPC) SetConfigFields(fields *map[string]json.RawMessage, out *[]visorapi.ConfigFieldChange) (err error) {
	defer rpcutil.LogCall(r.log, "SetConfigFields", fields)(out, &err)
	if fields == nil {
		return errors.New("nil config fields payload")
	}
	changes, err := r.visor.SetConfigFields(*fields)
	if err != nil {
		return err
	}
	*out = changes
	return nil
}

// LocalTransportStats returns the visor's local per-transport
// bandwidth + latency rollup from the bbolt stats store.
func (r *RPC) LocalTransportStats(_ *struct{}, out *visorapi.LocalTransportStatsResponse) (err error) {
	defer rpcutil.LogCall(r.log, "LocalTransportStats", nil)(nil, &err)
	resp, err := r.visor.LocalTransportStats()
	if err != nil {
		return err
	}
	*out = *resp
	return nil
}

// VisorCharts returns the samples behind the visor's /status/visor page.
func (r *RPC) VisorCharts(args *visorapi.VisorChartsArgs, out *visorapi.VisorCharts) (err error) {
	defer rpcutil.LogCall(r.log, "VisorCharts", args)(nil, &err)
	resp, err := r.visor.VisorCharts(*args)
	if err != nil {
		return err
	}
	*out = *resp
	return nil
}

// LocalUptimeStats returns the visor's tier-uptime bitmaps from the
// bbolt stats store — process / dmsg / skynet, 5-minute resolution
// for the requested window. Mirror of /stats/uptime on the
// logserver, reachable through the hypervisor RPC chain so the hvui
// can fetch it without per-visor HTTP calls.
func (r *RPC) LocalUptimeStats(args *visorapi.LocalUptimeArgs, out *visorapi.LocalUptimeResponse) (err error) {
	defer rpcutil.LogCall(r.log, "LocalUptimeStats", nil)(nil, &err)
	if args == nil {
		args = &visorapi.LocalUptimeArgs{}
	}
	resp, err := r.visor.LocalUptimeStats(*args)
	if err != nil {
		return err
	}
	*out = *resp
	return nil
}

// FetchCXO probes the visor's lazy-on-demand CXO subscriber for the
// requested (feed, path) and returns the cached payload or a miss
// reason. Used by the CLI's FetchServiceURL to add a CXO step at
// the front of the RPC→DMSG→HTTP chain — when the visor already has
// a fresh subscription the CLI can skip the network round-trip
// entirely.
func (r *RPC) FetchCXO(args *visorapi.FetchCXOArgs, out *visorapi.FetchCXOResult) (err error) {
	defer rpcutil.LogCall(r.log, "FetchCXO", args)(nil, &err)
	if args == nil {
		args = &visorapi.FetchCXOArgs{}
	}
	resp, err := r.visor.FetchCXO(*args)
	if err != nil {
		return err
	}
	*out = *resp
	return nil
}

// CXOStatus exposes the CXO subscription manager's per-feed state for
// `skywire cli visor cxo status`. See Visor.CXOStatus for semantics.
func (r *RPC) CXOStatus(_ *struct{}, out *[]visorapi.FeedStatus) (err error) {
	defer rpcutil.LogCall(r.log, "CXOStatus", nil)(out, &err)
	res, err := r.visor.CXOStatus()
	if err != nil {
		return err
	}
	*out = res
	return nil
}

// CXORefreshFeed forces a synchronous re-subscribe + first-Root + walk
// for the named feed. See Visor.CXORefreshFeed for semantics.
func (r *RPC) CXORefreshFeed(args *visorapi.CXORefreshArgs, out *visorapi.FeedStatus) (err error) {
	defer rpcutil.LogCall(r.log, "CXORefreshFeed", args)(out, &err)
	if args == nil {
		args = &visorapi.CXORefreshArgs{}
	}
	res, err := r.visor.CXORefreshFeed(*args)
	if res != nil {
		*out = *res
	}
	return err
}

// RuntimeLogs returns the visor's accumulated runtime log buffer.
// Used by the hypervisor UI's "view logs" action and the
// `skywire cli visor logs` command.
func (r *RPC) RuntimeLogs(_ *struct{}, out *string) (err error) {
	defer rpcutil.LogCall(r.log, "RuntimeLogs", nil)(out, &err)
	logs, err := r.visor.RuntimeLogs()
	*out = logs
	return err
}

// RuntimeLogsSince returns only entries whose log_line is strictly
// greater than since. Used by the hypervisor UI for diff-based live
// tailing. Caller passes the previous response's Latest as `since`.
func (r *RPC) RuntimeLogsSince(since *int64, out *visorapi.RuntimeLogsDelta) (err error) {
	defer rpcutil.LogCall(r.log, "RuntimeLogsSince", since)(out, &err)
	d, err := r.visor.RuntimeLogsSince(*since)
	*out = d
	return err
}

// HostStats returns a host-level resource snapshot (CPU%, memory,
// disk, network, plus the visor process slice). Backs the
// hypervisor UI's Resource Monitor panel.
func (r *RPC) HostStats(_ *struct{}, out *visorapi.HostStatsInfo) (err error) {
	defer rpcutil.LogCall(r.log, "HostStats", nil)(out, &err)
	stats, err := r.visor.HostStats()
	if stats != nil {
		*out = *stats
	}
	return err
}

// NetworkView returns the SD/TPD/UT-aggregated network table that
// `cli sd` prints. Backs the hypervisor UI's Network tab.
func (r *RPC) NetworkView(_ *struct{}, out *visorapi.NetworkViewResponse) (err error) {
	defer rpcutil.LogCall(r.log, "NetworkView", nil)(out, &err)
	resp, err := r.visor.NetworkView()
	if resp != nil {
		*out = *resp
	}
	return err
}

// SkychatPasswordIsSet reports whether a password is currently set.
func (r *RPC) SkychatPasswordIsSet(_ *struct{}, out *bool) (err error) {
	defer rpcutil.LogCall(r.log, "SkychatPasswordIsSet", nil)(out, &err)
	v, err := r.visor.SkychatPasswordIsSet()
	*out = v
	return err
}

// SkychatHTTP serves one request to the local skychat app.
func (r *RPC) SkychatHTTP(in *visorapi.SkychatHTTPIn, out *visorapi.SkychatHTTPOut) (err error) {
	defer rpcutil.LogCall(r.log, "SkychatHTTP", nil)(nil, &err)
	*out, err = r.visor.SkychatHTTP(*in)
	return err
}

// SetSkychatPassword sets / changes the skychat password.
func (r *RPC) SetSkychatPassword(in *visorapi.SkychatPasswordChangeIn, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "SetSkychatPassword", nil)(nil, &err)
	return r.visor.SetSkychatPassword(in.OldPassword, in.NewPassword)
}

// ClearSkychatPassword removes the skychat password (gate goes off).
func (r *RPC) ClearSkychatPassword(oldPassword *string, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "ClearSkychatPassword", nil)(nil, &err)
	return r.visor.ClearSkychatPassword(*oldPassword)
}

// SkychatLocalAddr returns the host:port skychat is bound to.
func (r *RPC) SkychatLocalAddr(_ *struct{}, out *string) (err error) {
	defer rpcutil.LogCall(r.log, "SkychatLocalAddr", nil)(out, &err)
	addr, err := r.visor.SkychatLocalAddr()
	*out = addr
	return err
}

// GetConfigPath returns the filesystem path the visor loaded its config from.
func (r *RPC) GetConfigPath(_ *struct{}, out *string) (err error) {
	defer rpcutil.LogCall(r.log, "GetConfigPath", nil)(out, &err)
	*out, err = r.visor.GetConfigPath()
	return err
}

// RemoteVisors return connected remote visors
func (r *RPC) RemoteVisors(_ *struct{}, out *[]string) (err error) {
	defer rpcutil.LogCall(r.log, "RemoteVisor", nil)(out, &err)
	remoteVisors, err := r.visor.RemoteVisors()
	if remoteVisors != nil {
		*out = remoteVisors
	}
	return err
}

// DmsgPtyExec runs a one-shot command on a remote visor via the
// embedded dmsgpty host (see Visor.DmsgPtyExec).
func (r *RPC) DmsgPtyExec(args *visorapi.DmsgPtyExecArgs, out *pty.CommandExecResult) (err error) {
	defer rpcutil.LogCall(r.log, "DmsgPtyExec", args)(out, &err)
	if args == nil {
		return fmt.Errorf("dmsgpty: nil args")
	}
	res, err := r.visor.DmsgPtyExec(*args)
	if err != nil {
		return err
	}
	if res != nil {
		*out = *res
	}
	return nil
}

// Ports return list of all ports used by visor services and apps
func (r *RPC) Ports(_ *struct{}, out *map[string]visorapi.PortDetail) (err error) {
	defer rpcutil.LogCall(r.log, "Ports", nil)(out, &err)
	ports, err := r.visor.Ports()
	if ports != nil {
		*out = ports
	}
	return err
}

// DMSGClientReady return status of dmsg client
func (r *RPC) DMSGClientReady(_ *struct{}, out *bool) (err error) {
	defer rpcutil.LogCall(r.log, "DMSGClientReady", nil)(out, &err)

	status, err := r.visor.DMSGClientReady()
	*out = status
	return err
}

// DMSGServers returns list of connected DMSG servers with latencies
func (r *RPC) DMSGServers(_ *struct{}, out *[]visorapi.DMSGServerInfo) (err error) {
	defer rpcutil.LogCall(r.log, "DMSGServers", nil)(out, &err)

	servers, err := r.visor.DMSGServers()
	*out = servers
	return err
}

// TestVisor trying to test viosr by pinging to public visor.
func (r *RPC) TestVisor(conf visorapi.PingConfig, out *[]visorapi.TestResult) (err error) {
	defer rpcutil.LogCall(r.log, "TestVisor", conf)(out, &err)

	*out, err = r.visor.TestVisor(conf)
	return err
}

// ReinitiateModule reinitiate/restart modules
func (r *RPC) ReinitiateModule(module string, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "ReinitiateModule", module)(nil, &err)

	return r.visor.ReinitiateModule(module)
}

// StartUIServer starts the embedded UI server.
func (r *RPC) StartUIServer(addr *string, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "StartUIServer", addr)(nil, &err)

	addrStr := ""
	if addr != nil {
		addrStr = *addr
	}
	return r.visor.StartUIServer(addrStr)
}

// StopUIServer stops the embedded UI server.
func (r *RPC) StopUIServer(_ *struct{}, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "StopUIServer", nil)(nil, &err)

	return r.visor.StopUIServer()
}

// UIServerStatus returns the status of the UI server.
func (r *RPC) UIServerStatus(_ *struct{}, out *visorapi.UIServerStatus) (err error) {
	defer rpcutil.LogCall(r.log, "UIServerStatus", nil)(out, &err)

	status, err := r.visor.UIServerStatus()
	if err != nil {
		return err
	}
	*out = *status
	return nil
}

// RewardAddressExposure reports whether a skycoin address has ever spent.
func (r *RPC) RewardAddressExposure(addr *string, out *rewardconfig.AddressExposure) (err error) {
	defer rpcutil.LogCall(r.log, "RewardAddressExposure", addr)(out, &err)
	e, err := r.visor.RewardAddressExposure(*addr)
	*out = e
	return err
}

// SetSingleRewardAddress sets a single reward address with the opt-in.
func (r *RPC) SetSingleRewardAddress(p string, out *string) (err error) {
	defer rpcutil.LogCall(r.log, "SetSingleRewardAddress", p)(out, &err)
	*out, err = r.visor.SetSingleRewardAddress(p)
	return err
}

// PQBinding returns the post-quantum binding the visor publishes in dmsg discovery.
func (r *RPC) PQBinding(_ *struct{}, out *pqbinding.Binding) (err error) {
	defer rpcutil.LogCall(r.log, "PQBinding", nil)(out, &err)
	b, err := r.visor.PQBinding()
	if b != nil {
		*out = *b
	}
	return err
}

// PQRebind replaces the visor's PQ binding through its recovery key. The seeds
// in the argument are secret, so they are not logged.
func (r *RPC) PQRebind(in *visorapi.PQRebindIn, out *pqbinding.Binding) (err error) {
	defer rpcutil.LogCall(r.log, "PQRebind", nil)(out, &err)
	b, err := r.visor.PQRebind(in)
	if b != nil {
		*out = *b
	}
	return err
}
