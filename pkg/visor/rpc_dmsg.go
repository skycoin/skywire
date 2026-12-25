// Package visor pkg/visor/rpc_dmsg.go c3-vis-core
package visor

import (
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/util/rpcutil"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// BandwidthTest performs a bandwidth test over skywire route.
func (r *RPC) BandwidthTest(conf visorapi.BandwidthTestConfig, out *visorapi.BandwidthResult) (err error) {
	defer rpcutil.LogCall(r.log, "BandwidthTest", conf)(out, &err)

	*out, err = r.visor.BandwidthTest(conf)
	return err
}

// DmsgBandwidthTest performs a bandwidth test over dmsg.
func (r *RPC) DmsgBandwidthTest(conf visorapi.BandwidthTestConfig, out *visorapi.BandwidthResult) (err error) {
	defer rpcutil.LogCall(r.log, "DmsgBandwidthTest", conf)(out, &err)

	*out, err = r.visor.DmsgBandwidthTest(conf)
	return err
}

// DmsgProbe checks dmsg reachability of a remote PK on a given port.
func (r *RPC) DmsgProbe(req *visorapi.DmsgProbeRequest, out *bool) (err error) {
	defer rpcutil.LogCall(r.log, "DmsgProbe", req)(out, &err)

	reachable, err := r.visor.DmsgProbe(req.PK, req.Port)
	if err != nil {
		return err
	}
	*out = reachable
	return nil
}

// DmsgProbeReason checks dmsg reachability and reports the failure reason.
func (r *RPC) DmsgProbeReason(req *visorapi.DmsgProbeRequest, out *visorapi.DmsgProbeReasonResponse) (err error) {
	defer rpcutil.LogCall(r.log, "DmsgProbeReason", req)(out, &err)

	reachable, reason, err := r.visor.DmsgProbeReason(req.PK, req.Port)
	if err != nil {
		return err
	}
	*out = visorapi.DmsgProbeReasonResponse{Reachable: reachable, Reason: reason}
	return nil
}

// DmsgProbeViaServer probes dmsg reachability forced through a specific server.
func (r *RPC) DmsgProbeViaServer(req *visorapi.DmsgProbeViaServerRequest, out *bool) (err error) {
	defer rpcutil.LogCall(r.log, "DmsgProbeViaServer", req)(out, &err)

	reachable, err := r.visor.DmsgProbeViaServer(req.PK, req.Port, req.ServerPK)
	if err != nil {
		return err
	}
	*out = reachable
	return nil
}

// SkynetProbe probes reachability of a remote PK:port over skynet.
func (r *RPC) SkynetProbe(req *visorapi.DmsgProbeRequest, out *bool) (err error) {
	defer rpcutil.LogCall(r.log, "SkynetProbe", req)(out, &err)

	reachable, err := r.visor.SkynetProbe(req.PK, req.Port)
	if err != nil {
		return err
	}
	*out = reachable
	return nil
}

func (r *RPC) DmsgHTTP(req *visorapi.DmsgHTTPRequest, out *visorapi.DmsgHTTPResponse) (err error) {
	defer rpcutil.LogCall(r.log, "DmsgHTTP", req)(out, &err)

	resp, err := r.visor.DmsgHTTP(*req)
	if err != nil {
		return err
	}
	*out = *resp
	return nil
}

// SkynetHTTP performs an HTTP request over skynet using the visor's router.
func (r *RPC) SkynetHTTP(req *visorapi.SkynetHTTPRequest, out *visorapi.SkynetHTTPResponse) (err error) {
	defer rpcutil.LogCall(r.log, "SkynetHTTP", req)(out, &err)

	resp, err := r.visor.SkynetHTTP(*req)
	if err != nil {
		return err
	}
	*out = *resp
	return nil
}

// VisorSCP runs a dmsgscp transfer to the peer using the visor's
// own dmsg.Client / appnet so the caller can pick either transport
// without an appnet shim on its side. See api_visor_scp.go.
func (r *RPC) VisorSCP(req *visorapi.VisorSCPRequest, out *bool) (err error) {
	defer rpcutil.LogCall(r.log, "VisorSCP", req)(out, &err)
	if err := r.visor.VisorSCP(*req); err != nil {
		return err
	}
	*out = true
	return nil
}

// VisorSCPCancel stops the VisorSCP transfer that was started with id.
func (r *RPC) VisorSCPCancel(id *string, out *bool) (err error) {
	defer rpcutil.LogCall(r.log, "VisorSCPCancel", id)(out, &err)
	if err := r.visor.VisorSCPCancel(*id); err != nil {
		return err
	}
	*out = true
	return nil
}

// VisorSCPProgress returns how far the VisorSCP transfer started with id is.
func (r *RPC) VisorSCPProgress(id *string, out *visorapi.VisorSCPTransferred) (err error) {
	defer rpcutil.LogCall(r.log, "VisorSCPProgress", id)(out, &err)
	p, err := r.visor.VisorSCPProgress(*id)
	if err != nil {
		return err
	}
	*out = *p
	return nil
}

// VisorSCPTree copies several files, folders or what a wildcard names.
func (r *RPC) VisorSCPTree(req *visorapi.VisorSCPTreeRequest, out *visorapi.VisorSCPTreeResult) (err error) {
	defer rpcutil.LogCall(r.log, "VisorSCPTree", req)(out, &err)
	res, err := r.visor.VisorSCPTree(*req)
	if err != nil {
		return err
	}
	*out = *res
	return nil
}

// VisorCat opens or accepts a peer stream over the chosen transport
// and bridges it to a 127.0.0.1 loopback the CLI dials to splice
// stdio. See api_visor_cat.go.
func (r *RPC) VisorCat(req *visorapi.VisorCatRequest, out *visorapi.VisorCatResponse) (err error) {
	defer rpcutil.LogCall(r.log, "VisorCat", req)(out, &err)
	resp, err := r.visor.VisorCat(*req)
	if err != nil {
		return err
	}
	*out = *resp
	return nil
}

// DmsgConnectAll reaches every dmsg server in discovery and ensures a session to each.
func (r *RPC) DmsgConnectAll(_ *struct{}, out *visorapi.DmsgConnectAllResult) (err error) {
	defer rpcutil.LogCall(r.log, "DmsgConnectAll", nil)(out, &err)
	resp, err := r.visor.DmsgConnectAll()
	if err != nil {
		return err
	}
	*out = *resp
	return nil
}

// SetDmsgSessionsCount updates the persisted sessions_count in the visor
// config and triggers a one-shot connect-all so the running dmsg client
// reaches the new target immediately.
func (r *RPC) SetDmsgSessionsCount(count *int, out *visorapi.DmsgConnectAllResult) (err error) {
	defer rpcutil.LogCall(r.log, "SetDmsgSessionsCount", count)(out, &err)
	resp, err := r.visor.SetDmsgSessionsCount(*count)
	if err != nil {
		return err
	}
	*out = *resp
	return nil
}

// DmsgSessions returns the current dmsg session state of every dmsg client
// running inside the visor.
func (r *RPC) DmsgSessions(_ *struct{}, out *visorapi.DmsgClientSessions) (err error) {
	defer rpcutil.LogCall(r.log, "DmsgSessions", nil)(out, &err)
	resp, err := r.visor.DmsgSessions()
	if err != nil {
		return err
	}
	*out = *resp
	return nil
}

// DmsgConverge optionally sets the dmsg carrier preference (empty = leave
// as-is) and runs one carrier-convergence pass on the main dmsg client.
func (r *RPC) DmsgConverge(carriers *[]string, out *visorapi.DmsgConvergeResult) (err error) {
	defer rpcutil.LogCall(r.log, "DmsgConverge", carriers)(out, &err)
	var cs []string
	if carriers != nil {
		cs = *carriers
	}
	resp, err := r.visor.DmsgConverge(cs)
	if err != nil {
		return err
	}
	*out = *resp
	return nil
}

// DmsgPorterStats returns ephemeral port reservation counts.
func (r *RPC) DmsgPorterStats(_ *struct{}, out *visorapi.DmsgPorterStatus) (err error) {
	defer rpcutil.LogCall(r.log, "DmsgPorterStats", nil)(out, &err)
	s, err := r.visor.DmsgPorterStats()
	if err != nil {
		return err
	}
	*out = *s
	return nil
}

// DmsgPorterReset frees all ephemeral port reservations.
func (r *RPC) DmsgPorterReset(_ *struct{}, out *visorapi.DmsgPorterStatus) (err error) {
	defer rpcutil.LogCall(r.log, "DmsgPorterReset", nil)(out, &err)
	s, err := r.visor.DmsgPorterReset()
	if err != nil {
		return err
	}
	*out = *s
	return nil
}

// DmsgSetMinSessions updates the minimum DMSG session count.
func (r *RPC) DmsgSetMinSessions(in *int, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "DmsgSetMinSessions", in)(nil, &err)
	return r.visor.DmsgSetMinSessions(*in)
}

// DmsgReconnect forces DMSG session reconnection.
func (r *RPC) DmsgReconnect(_ *struct{}, out *int) (err error) {
	defer rpcutil.LogCall(r.log, "DmsgReconnect", nil)(out, &err)
	n, err := r.visor.DmsgReconnect()
	if err != nil {
		return err
	}
	*out = n
	return nil
}

// DmsgPorterDiag returns detailed diagnostics of the RSN's ephemeral port entries.
func (r *RPC) DmsgPorterDiag(_ *struct{}, out *netutil.EphemeralDiagResult) (err error) {
	defer rpcutil.LogCall(r.log, "DmsgPorterDiag", nil)(out, &err)
	diag, err := r.visor.DmsgPorterDiag()
	if err != nil {
		return err
	}
	*out = *diag
	return nil
}

// NetworkMoved makes the visor refresh what it advertises about its network.
func (r *RPC) NetworkMoved(in *string, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "NetworkMoved", in)(nil, &err)
	return r.visor.NetworkMoved(*in)
}

// NetworkSet changes the network policy live.
func (r *RPC) NetworkSet(in *visorapi.NetworkSettings, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "NetworkSet", in)(nil, &err)
	return r.visor.NetworkSet(*in)
}

// NetworkEvent takes an app's report of the network.
func (r *RPC) NetworkEvent(in *visorapi.NetworkEvent, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "NetworkEvent", in)(nil, &err)
	if in.Metered == nil && in.MeteredText != "" {
		m := in.MeteredText == "true"
		in.Metered = &m
	}
	return r.visor.NetworkEvent(*in)
}
