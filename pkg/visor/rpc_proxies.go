// Package visor pkg/visor/rpc_proxies.go c3-vis-core
package visor

import (
	"fmt"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/util/rpcutil"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// ConnectRawTCP creates a raw TCP connection with the remote visor
func (r *RPC) ConnectRawTCP(in *visorapi.ConnectIn, out *uuid.UUID) (err error) {
	defer rpcutil.LogCall(r.log, "ConnectRawTCP", in)(out, &err)

	id, err := r.visor.ConnectRawTCP(in.Network, in.RemotePK, in.RemotePort, in.LocalPort, in.Shared)
	*out = id
	return err
}

// DisconnectRawTCP breaks the raw TCP connection with the given id
func (r *RPC) DisconnectRawTCP(id *uuid.UUID, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "DisconnectRawTCP", id)(nil, &err)
	err = r.visor.DisconnectRawTCP(*id)
	return err
}

// ListRawTCP returns all the ongoing raw TCP skyforwarding connections
func (r *RPC) ListRawTCP(_ *struct{}, out *map[uuid.UUID]*appnet.RawTCPForwardConn) (err error) {
	defer rpcutil.LogCall(r.log, "ListRawTCP", nil)(out, &err)
	proxies, err := r.visor.ListRawTCP()
	*out = proxies
	return err
}

// EmbeddedProxies returns the runtime state of the in-process
// resolving proxies. See Visor.EmbeddedProxies for semantics.
func (r *RPC) EmbeddedProxies(_ *struct{}, out *visorapi.EmbeddedProxiesStatus) (err error) {
	defer rpcutil.LogCall(r.log, "EmbeddedProxies", nil)(out, &err)

	status, err := r.visor.EmbeddedProxies()
	if err != nil {
		return err
	}
	*out = *status
	return nil
}

// SetEmbeddedProxyEnabled toggles a resolver (dmsg/skynet) on or off
// at runtime without editing the config file.
func (r *RPC) SetEmbeddedProxyEnabled(req *visorapi.SetEmbeddedProxyEnabledRequest, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "SetEmbeddedProxyEnabled", req)(nil, &err)
	if req == nil {
		return fmt.Errorf("nil request")
	}
	return r.visor.SetEmbeddedProxyEnabled(req.Kind, req.Enable)
}

// SetEmbeddedProxyUpstream changes the upstream SOCKS5 address for a resolver.
func (r *RPC) SetEmbeddedProxyUpstream(req *visorapi.SetEmbeddedProxyUpstreamRequest, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "SetEmbeddedProxyUpstream", req)(nil, &err)
	if req == nil {
		return fmt.Errorf("nil request")
	}
	return r.visor.SetEmbeddedProxyUpstream(req.Kind, req.Addr)
}

// SetEmbeddedProxyBind sets a resolver's SOCKS5 bind host (and persists it).
func (r *RPC) SetEmbeddedProxyBind(req *visorapi.SetEmbeddedProxyBindRequest, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "SetEmbeddedProxyBind", req)(nil, &err)
	if req == nil {
		return fmt.Errorf("nil request")
	}
	return r.visor.SetEmbeddedProxyBind(req.Kind, req.Addr)
}
