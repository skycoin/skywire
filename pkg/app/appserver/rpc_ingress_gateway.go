// Package appserver pkg/app/appserver/rpc_ingress_gateway.go c2-vis-appsvc
package appserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/idmanager"
	"github.com/skycoin/skywire/pkg/contacts"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/proxystatus"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/util/rpcutil"
)

// dialSetupCeiling bounds one app Dial's route setup, so a hung setup cannot leave the
// app in "starting" forever despite --reconnect.
const dialSetupCeiling = 90 * time.Second

// RPCIOErr carries a network error over RPC. net.Error is an interface, so the server
// takes it apart and the client rebuilds it.
type RPCIOErr struct {
	Text      string
	NetErr    bool
	Timeout   bool
	Temporary bool
}

// ToError converts `*RPCIOErr` to `error`.
func (e *RPCIOErr) ToError() error {
	if e == nil {
		return nil
	}

	if !e.NetErr {
		switch e.Text {
		case io.EOF.Error():
			return io.EOF
		case io.ErrClosedPipe.Error():
			return io.ErrClosedPipe
		case io.ErrUnexpectedEOF.Error():
			return io.ErrUnexpectedEOF
		default:
			return errors.New(e.Text)
		}
	}

	return &netErr{
		err:       errors.New(e.Text),
		timeout:   e.Timeout,
		temporary: e.Temporary,
	}
}

//go:generate go run ../../../internal/rpcgen -type RPCIngressGateway=registerIngressRPC -o rpc_register.go

// RPCIngressGateway is a RPC interface for the app server.
type RPCIngressGateway struct {
	proc *Proc
	lm   *idmanager.Manager // contains listeners associated with their IDs
	cm   *idmanager.Manager // contains connections associated with their IDs
	log  *logging.Logger
	// dialedPorts holds the local ports this app's own dials got, to prove ownership in
	// NoteMuxEvent. Entries are kept after the conn closes.
	dialedPorts   map[routing.Port]struct{}
	dialedPortsMx sync.Mutex
}

// NewRPCGateway constructs new server RPC interface.
func NewRPCGateway(log *logging.Logger, proc *Proc) *RPCIngressGateway {
	if log == nil {
		log = logging.MustGetLogger("app_rpc_ingress_gateway")
	}
	return &RPCIngressGateway{
		proc:        proc,
		lm:          idmanager.New(),
		cm:          idmanager.New(),
		log:         log,
		dialedPorts: make(map[routing.Port]struct{}),
	}
}

// SetDetailedStatus sets detailed status of an app.
func (r *RPCIngressGateway) SetDetailedStatus(status *string, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "SetDetailedStatus", status)(nil, &err)

	r.proc.SetDetailedStatus(*status)

	return nil
}

// SetOTP sets the app's one-time code. It is kept out of rpcutil.LogCall because it is a
// live credential and app logs can be fetched over the API.
func (r *RPCIngressGateway) SetOTP(otp *string, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "SetOTP", nil)(nil, &err)

	r.proc.SetOTP(*otp)

	return nil
}

// Notify publishes to the visor's hub, keeping the untrusted body out of the logs and
// overwriting App with the proc's identity.
func (r *RPCIngressGateway) Notify(req *NotifyReq, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "Notify", nil)(nil, &err)

	if req == nil {
		return errors.New("nil notification request")
	}
	// r.proc is nil in unit tests that construct a bare gateway; dropping is
	// the correct best-effort behavior there.
	if r.proc == nil {
		return nil
	}
	r.proc.Notify(*req)

	return nil
}

// SetConnectionDuration sets the connection duration of an app (vpn-client in this instance)
func (r *RPCIngressGateway) SetConnectionDuration(dur int64, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "SetConnectionDuration", dur)(nil, &err)
	r.proc.SetConnectionDuration(dur)
	return nil
}

// ProxyStatus returns the visor's status snapshot for the calling app. An empty one is
// returned without error so the app can use its own view.
func (r *RPCIngressGateway) ProxyStatus(_ *struct{}, resp *proxystatus.Snapshot) (err error) {
	defer rpcutil.LogCall(r.log, "ProxyStatus", nil)(nil, &err)
	// r.proc is nil in unit tests that construct a bare gateway.
	if r.proc == nil || r.proc.m == nil {
		return nil
	}
	if snap, ok := r.proc.m.ProxyStatus(r.proc.appName); ok {
		*resp = snap
	}
	return nil
}

// LocalServices lists the in-process services the app can reach on its visor, with their
// hostname suffixes. An empty list is not an error.
func (r *RPCIngressGateway) LocalServices(_ *struct{}, resp *[]appnet.LocalService) (err error) {
	defer rpcutil.LogCall(r.log, "LocalServices", nil)(resp, &err)
	// r.proc is nil in unit tests that construct a bare gateway.
	if r.proc == nil {
		return nil
	}
	*resp = appnet.LocalServices(r.proc.conf.VisorPK)
	return nil
}

// ContactNames returns the contact book (key hex to name), or an empty map if the visor
// does not allow the calling app or has no book.
func (r *RPCIngressGateway) ContactNames(_ *struct{}, resp *map[string]string) (err error) {
	defer rpcutil.LogCall(r.log, "ContactNames", nil)(nil, &err)
	if r.proc == nil || r.proc.m == nil {
		return nil
	}
	*resp = r.proc.m.ContactNames(r.proc.appName)
	return nil
}

// ContactResolverNames returns contacts as resolver names, or an empty map if the calling
// app may not read them.
func (r *RPCIngressGateway) ContactResolverNames(_ *struct{}, resp *map[string]contacts.NamedVisor) (err error) {
	defer rpcutil.LogCall(r.log, "ContactResolverNames", nil)(nil, &err)
	if r.proc == nil || r.proc.m == nil {
		return nil
	}
	*resp = r.proc.m.ContactResolverNames(r.proc.appName)
	return nil
}

// AppSettings answers the app's poll for its own knobs. With no store it answers "nothing
// changed" without error, so the app uses its defaults.
func (r *RPCIngressGateway) AppSettings(req *AppSettingsReq, resp *AppSettingsResp) (err error) {
	defer rpcutil.LogCall(r.log, "AppSettings", req)(nil, &err)
	if r.proc == nil || r.proc.m == nil {
		return nil
	}
	applied, opsApplied := uint64(0), uint64(0)
	if req != nil {
		applied, opsApplied = req.Applied, req.OpsApplied
	}
	vals, text, ops, version := r.proc.m.AppSettings(r.proc.appName, applied, opsApplied)
	resp.Version = version
	resp.Values = vals
	resp.Text = text
	resp.Ops = ops
	resp.Changed = version != applied
	return nil
}

// SetError sets error of an app.
func (r *RPCIngressGateway) SetError(appErr *string, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "SetError", appErr)(nil, &err)
	r.proc.SetError(*appErr)
	return nil
}

// SetAppPort sets the connection port of an app (vpn-client in this instance)
func (r *RPCIngressGateway) SetAppPort(port routing.Port, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "SetAppPort", port)(nil, &err)
	r.proc.SetAppPort(port)
	return nil
}

// NoteMuxEventReq reports a tunnel event and optional new role. LocalPort is the port
// from DialResp, the route group's source port.
type NoteMuxEventReq struct {
	LocalPort routing.Port
	Event     string
	Reason    string
	Role      string
}

// GrowMuxReq asks to widen the tunnel at LocalPort by Legs legs from the app's standby
// tunnels. MinHops floors planned legs, 0 means the visor's floor.
type GrowMuxReq struct {
	LocalPort routing.Port
	Legs      int
	MinHops   int
}

// maxGrowMuxLegs bounds one call, because each leg is a setup-node dial and a looping app
// could hammer the setup node.
const maxGrowMuxLegs = 16

// Tunnel events and roles accepted from apps, mirroring router and skysocks constants.
// Others are rejected, or an app could flood the shared mux-event ring.
const (
	maxMuxEventReasonLen = 256
	tunnelRoleActive     = "active"
	tunnelRoleStandby    = "standby"
	// tunnelRoleSnubbed is skysocks.TunnelRoleSnubbed. It must be listed or every snub event
	// is rejected.
	tunnelRoleSnubbed = "snubbed"
)

// truncateMuxEventReason bounds the app-supplied reason, because the ring never shrinks
// and an app could fill router memory.
func truncateMuxEventReason(reason string) string {
	if len(reason) > maxMuxEventReasonLen {
		return reason[:maxMuxEventReasonLen]
	}
	return reason
}

// validTunnelEvent reports whether an app may record this tunnel event.
func validTunnelEvent(event string) bool {
	switch event {
	case router.MuxEventTunnelPromoted, router.MuxEventTunnelParked, router.MuxEventTunnelRetired,
		router.MuxEventTunnelSnubbed, router.MuxEventTunnelUnsnubbed, router.MuxEventTunnelConsumed:
		return true
	default:
		return false
	}
}

// validTunnelRole reports whether role is one of the roles an app may stamp on
// its own tunnel. The empty string means "leave the role alone".
func validTunnelRole(role string) bool {
	switch role {
	case "", tunnelRoleActive, tunnelRoleStandby, tunnelRoleSnubbed:
		return true
	default:
		return false
	}
}

// ownsLocalPort reports whether localPort is this app's, from a held conn or a past dial,
// as the conn is gone before a retire event arrives.
func (r *RPCIngressGateway) ownsLocalPort(localPort routing.Port) bool {
	if localPort == 0 {
		return false
	}
	r.dialedPortsMx.Lock()
	_, ok := r.dialedPorts[localPort]
	r.dialedPortsMx.Unlock()
	if ok {
		return true
	}
	r.cm.DoRange(func(_ uint16, v any) bool {
		conn, connOK := v.(net.Conn)
		if !connOK || conn == nil {
			return true
		}
		addr, addrOK := conn.LocalAddr().(appnet.Addr)
		if addrOK && addr.Port == localPort {
			ok = true
			return false
		}
		return true
	})
	return ok
}

// noteDialedPort remembers a port this app dialed, to prove ownership of later tunnel
// events.
func (r *RPCIngressGateway) noteDialedPort(localPort routing.Port) {
	if localPort == 0 {
		return
	}
	r.dialedPortsMx.Lock()
	if r.dialedPorts == nil {
		r.dialedPorts = make(map[routing.Port]struct{})
	}
	r.dialedPorts[localPort] = struct{}{}
	r.dialedPortsMx.Unlock()
}

// NoteMuxEvent records a tunnel event. The router looks up by port alone, so ownership is
// checked first. An unknown port is not an error.
func (r *RPCIngressGateway) NoteMuxEvent(req *NoteMuxEventReq, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "NoteMuxEvent", req)(nil, &err)
	if req == nil {
		return errors.New("NoteMuxEvent: nil request")
	}
	if !validTunnelEvent(req.Event) {
		return fmt.Errorf("NoteMuxEvent: unknown event %q", req.Event)
	}
	if !validTunnelRole(req.Role) {
		return fmt.Errorf("NoteMuxEvent: unknown role %q", req.Role)
	}
	if !r.ownsLocalPort(req.LocalPort) {
		return fmt.Errorf("NoteMuxEvent: local port %d is not this app's", req.LocalPort)
	}
	reason := truncateMuxEventReason(req.Reason)
	nw, nerr := appnet.ResolveNetworker(appnet.TypeSkynet)
	if nerr != nil {
		return nerr
	}
	sw, ok := nw.(*appnet.SkywireNetworker)
	if !ok {
		// A test-mock or alternative networker has no route groups to note
		// anything on; mirrors dialWithMuxRoutes's degrade-quietly contract.
		return nil
	}
	rt := sw.Router()
	if rt == nil {
		return nil
	}
	rt.NoteTunnelEvent(req.LocalPort, req.Event, reason, req.Role)
	return nil
}

// GrowMux widens one of this app's tunnels and returns the legs added. Ownership is
// checked as in NoteMuxEvent, and Legs is clamped, not rejected.
func (r *RPCIngressGateway) GrowMux(req *GrowMuxReq, out *int) (err error) {
	defer rpcutil.LogCall(r.log, "GrowMux", req)(out, &err)
	if req == nil {
		return errors.New("GrowMux: nil request")
	}
	if !r.ownsLocalPort(req.LocalPort) {
		return fmt.Errorf("GrowMux: local port %d is not this app's", req.LocalPort)
	}
	legs := req.Legs
	if legs <= 0 {
		legs = 1
	}
	if legs > maxGrowMuxLegs {
		legs = maxGrowMuxLegs
	}
	nw, nerr := appnet.ResolveNetworker(appnet.TypeSkynet)
	if nerr != nil {
		return nerr
	}
	sw, ok := nw.(*appnet.SkywireNetworker)
	if !ok {
		return nil
	}
	rt := sw.Router()
	if rt == nil {
		return nil
	}
	added, err := rt.GrowMuxFromPool(req.LocalPort, legs, req.MinHops)
	if err != nil {
		return err
	}
	*out = added
	return nil
}

// DialResp contains response parameters for `Dial`.
type DialResp struct {
	ConnID    uint16
	LocalPort routing.Port
}

// DialOptionsReq is a dial with per-call options, zero meaning the default. Per-direction
// MinHops and MuxRoutes above 0 override the symmetric values.
type DialOptionsReq struct {
	Addr             appnet.Addr
	MuxRoutes        int
	MinHops          int
	ForwardMinHops   int
	ReverseMinHops   int
	ForwardMuxRoutes int
	ReverseMuxRoutes int
	// Direct forces a 1-hop direct dial, creating the transport if needed, without the
	// route-finder (`--direct`). It excludes MinHops >= 2.
	Direct bool
	// Local, when true, dials only over a direct link to a peer on this
	// visor's local network, made on demand, and fails otherwise. Skynet only.
	Local bool
	// DiversifyTransports avoids first hops used by sibling route groups to the same dst, so
	// tunnel throughputs add up (docs/mux_aggregation_rfc.md step 3).
	DiversifyTransports bool
	// ExcludeFirstHopPKs and RequireFirstHopTypes are the standby pool's candidate filter.
	// Types are checked after the dial (see checkFirstHopType).
	ExcludeFirstHopPKs   []string
	RequireFirstHopTypes []string
	// RequireDisjointFirstHop fails the dial with router.ErrNoDisjointFirstHop instead of
	// sharing a first hop, so the standby pool knows when to stop.
	RequireDisjointFirstHop bool
	// TunnelRole labels the new route group "active" or "standby" for `visor state` and the
	// proxy status page. Empty otherwise.
	TunnelRole string
	// AdoptReservePort builds the tunnel from the leg reserve with this far-end port (see
	// router.DialOptions.AdoptReservePort). 0 is an ordinary dial.
	AdoptReservePort uint16
}

// Explicit reports whether any per-call option is set. A value of 1 counts, as it lets an
// app override a global min_hops or mux_routes.
func (r DialOptionsReq) Explicit() bool {
	return r.Direct || r.Local || r.DiversifyTransports || r.RequireDisjointFirstHop ||
		len(r.ExcludeFirstHopPKs) > 0 ||
		r.MuxRoutes != 0 || r.MinHops != 0 ||
		r.ForwardMinHops != 0 || r.ReverseMinHops != 0 ||
		r.ForwardMuxRoutes != 0 || r.ReverseMuxRoutes != 0 ||
		r.AdoptReservePort != 0
}

// Dial dials to the remote.
func (r *RPCIngressGateway) Dial(remote *appnet.Addr, resp *DialResp) (err error) {
	defer rpcutil.LogCall(r.log, "Dial", remote)(resp, &err)
	return r.dialInternal(*remote, &DialOptionsReq{Addr: *remote}, resp)
}

// DialWithOptions dials honoring per-call options. It falls back to Dial semantics with
// no options or a networker that is not *SkywireNetworker.
func (r *RPCIngressGateway) DialWithOptions(req *DialOptionsReq, resp *DialResp) (err error) {
	defer rpcutil.LogCall(r.log, "DialWithOptions", req)(resp, &err)
	if req == nil {
		return errors.New("DialWithOptions: nil request")
	}
	return r.dialInternal(req.Addr, req, resp)
}

// dialInternal is the body shared by Dial and DialWithOptions. Without options it uses
// DialContext, otherwise DialContextWithOptions.
func (r *RPCIngressGateway) dialInternal(remote appnet.Addr, req *DialOptionsReq, resp *DialResp) error {
	reservedConnID, free, err := r.cm.ReserveNextID()
	if err != nil {
		return err
	}

	// A dial to a local service on this visor's own PK is served over net.Pipe, unreachable
	// by peers. See pkg/app/appnet/local_service.go.
	if appnet.LocalServiceRegistered(remote) {
		conn, lErr := appnet.DialLocalService(remote)
		if lErr != nil {
			free()
			return lErr
		}
		return r.finishLocalDial(conn, *reservedConnID, free, resp)
	}

	// Put the app name on the dial context for router logs. r.proc may be nil in unit tests.
	var appName string
	if r.proc != nil {
		appName = r.proc.conf.AppName
	}
	// Bound setup so it cannot wedge the app in "starting". The ctx scopes only the dial, not
	// the conn's lifetime.
	dialCtx, cancelDial := context.WithTimeout(appnet.WithAppName(context.Background(), appName), dialSetupCeiling)
	defer cancelDial()
	// The owning app's live mux width/ceiling, for a dial that asked for none
	// of its own (see dial_app_knobs.go).
	if r.proc != nil {
		applyAppMuxKnobs(r.proc.m, appName, req)
	}
	conn, err := dialWithMuxRoutes(dialCtx, remote, req)
	if err != nil {
		free()
		return err
	}

	wrappedConn, err := appnet.WrapConn(conn)
	if err != nil {
		_ = conn.Close() //nolint:errcheck
		free()
		return err
	}

	localAddr := wrappedConn.LocalAddr().(appnet.Addr)

	// Close a tunnel whose first hop type the pool does not allow, instead of giving it to
	// the app.
	if err := checkFirstHopType(routerFor(remote.Net), appName, localAddr.Port, req.RequireFirstHopTypes); err != nil {
		if cErr := wrappedConn.Close(); cErr != nil {
			r.log.WithError(cErr).Debug("Error closing a conn refused by pool.require_tp_types.")
		}
		free()
		return err
	}

	if err := r.cm.Set(*reservedConnID, wrappedConn); err != nil {
		if cErr := wrappedConn.Close(); cErr != nil {
			r.log.WithError(cErr).Error("Error closing wrappedConn.")
		}
		free()
		return err
	}

	resp.ConnID = *reservedConnID
	resp.LocalPort = localAddr.Port
	// This app now owns that port, which is what lets it report tunnel events
	// on the route group behind it (NoteMuxEvent).
	r.noteDialedPort(localAddr.Port)

	return nil
}

// finishLocalDial hands a local-service conn to the app. There is no route group, so
// LocalPort stays 0 and there are no mux events.
func (r *RPCIngressGateway) finishLocalDial(conn net.Conn, connID uint16, free func() bool, resp *DialResp) error {
	wrappedConn, err := appnet.WrapConn(conn)
	if err != nil {
		if cErr := conn.Close(); cErr != nil {
			r.log.WithError(cErr).Debug("Error closing an unwrappable local-service conn.")
		}
		free()
		return err
	}

	if err := r.cm.Set(connID, wrappedConn); err != nil {
		if cErr := wrappedConn.Close(); cErr != nil {
			r.log.WithError(cErr).Error("Error closing local-service conn.")
		}
		free()
		return err
	}

	resp.ConnID = connID
	resp.LocalPort = 0

	return nil
}

// dialWithMuxRoutes uses DialContext, or SkywireNetworker's DialOptions path when options
// are set. Other networkers silently get a single route.
func dialWithMuxRoutes(ctx context.Context, remote appnet.Addr, req *DialOptionsReq) (net.Conn, error) {
	// Use the default path only when nothing explicit was requested, as zero means inherit
	// the visor-global value.
	if req == nil || !req.Explicit() {
		return appnet.DialContext(ctx, remote)
	}
	nw, err := appnet.ResolveNetworker(remote.Net)
	if err != nil {
		return nil, err
	}
	sw, ok := nw.(*appnet.SkywireNetworker)
	if !ok && req.Local {
		return nil, appnet.ErrNoLocalLink
	}
	if !ok {
		// Non-skynet networker (e.g. dmsg) — per-call opts are no-op
		// concepts at this layer. Fall through to the default dial.
		return appnet.DialContext(ctx, remote)
	}
	opts := router.DefaultDialOptions()
	opts.MuxRoutes = req.MuxRoutes
	opts.MinHops = req.MinHops
	opts.ForwardMinHops = req.ForwardMinHops
	opts.ReverseMinHops = req.ReverseMinHops
	opts.ForwardMuxRoutes = req.ForwardMuxRoutes
	opts.ReverseMuxRoutes = req.ReverseMuxRoutes
	opts.DiversifyTransports = req.DiversifyTransports
	opts.RequireDisjointFirstHop = req.RequireDisjointFirstHop
	opts.TunnelRole = req.TunnelRole
	opts.AdoptReservePort = routing.Port(req.AdoptReservePort)
	// Exclude pool.exclude_pks as first hops and as intermediates, or the peer could still
	// appear mid-path.
	if excl := parsePKList(req.ExcludeFirstHopPKs); len(excl) > 0 {
		opts.ExcludeFirstHopPeers = append(opts.ExcludeFirstHopPeers, excl...)
		opts.ExcludeIntermediatePKs = append(opts.ExcludeIntermediatePKs, excl...)
	}
	opts.LocalOnly = req.Local
	if req.Direct {
		// Force a 1-hop direct dial without the route-finder, recreating a missing transport
		// instead of failing.
		opts.EnsureDirectTransport = true
		opts.UseExistingTpOnly = true
		opts.MinHops = 1
		opts.MuxRoutes = 0
		opts.ForwardMuxRoutes = 0
		opts.ReverseMuxRoutes = 0
	}
	return sw.DialContextWithOptions(ctx, remote, opts)
}

// Listen starts listening.
func (r *RPCIngressGateway) Listen(local *appnet.Addr, lisID *uint16) (err error) {
	defer rpcutil.LogCall(r.log, "Listen", local)(lisID, &err)

	nextLisID, free, err := r.lm.ReserveNextID()
	if err != nil {
		return err
	}

	l, err := appnet.Listen(*local)
	if err != nil {
		free()
		return err
	}

	if err := r.lm.Set(*nextLisID, l); err != nil {
		if cErr := l.Close(); cErr != nil {
			r.log.WithError(cErr).Error("Error closing listener.")
		}
		free()
		return err
	}

	*lisID = *nextLisID
	return nil
}

// AcceptResp contains response parameters for `Accept`.
type AcceptResp struct {
	Remote appnet.Addr
	ConnID uint16
}

// Accept accepts connection from the listener specified by `lisID`.
func (r *RPCIngressGateway) Accept(lisID *uint16, resp *AcceptResp) (err error) {
	defer rpcutil.LogCall(r.log, "Accept", lisID)(resp, &err)

	log := r.log.WithField("func", "Accept")

	log.Debug("Getting listener...")
	lis, err := r.getListener(*lisID)
	if err != nil {
		return err
	}

	log.Debug("Reserving next ID...")
	connID, free, err := r.cm.ReserveNextID()
	if err != nil {
		return err
	}

	log.Debug("Accepting conn...")
	conn, err := lis.Accept()
	if err != nil {
		free()
		return err
	}

	log.Debug("Wrapping conn...")
	wrappedConn, err := appnet.WrapConn(conn)
	if err != nil {
		_ = conn.Close() //nolint:errcheck
		free()
		return err
	}

	if err := r.cm.Set(*connID, wrappedConn); err != nil {
		if cErr := wrappedConn.Close(); cErr != nil {
			r.log.WithError(cErr).Error("Failed to close wrappedConn.")
		}
		free()
		return err
	}

	remote := wrappedConn.RemoteAddr().(appnet.Addr)

	resp.Remote = remote
	resp.ConnID = *connID

	return nil
}

// WriteReq contains arguments for `Write`.
type WriteReq struct {
	ConnID uint16
	B      []byte
}

// WriteResp contains response parameters for `Write`.
type WriteResp struct {
	N   int
	Err *RPCIOErr
}

// Write writes to the connection.
func (r *RPCIngressGateway) Write(req *WriteReq, resp *WriteResp) error {
	conn, err := r.getConn(req.ConnID)
	if err != nil {
		return err
	}

	resp.N, err = conn.Write(req.B)
	resp.Err = ioErrToRPCIOErr(err)

	// avoid error in RPC pipeline, error is included in response body
	return nil
}

// ReadReq contains arguments for `Read`.
type ReadReq struct {
	ConnID uint16
	BufLen int
}

// ReadResp contains response parameters for `Read`.
type ReadResp struct {
	B   []byte
	N   int
	Err *RPCIOErr
}

// Read reads data from connection specified by `connID`.
func (r *RPCIngressGateway) Read(req *ReadReq, resp *ReadResp) error {
	conn, err := r.getConn(req.ConnID)
	if err != nil {
		return err
	}

	buf := make([]byte, req.BufLen)

	resp.N, err = conn.Read(buf)
	if resp.N != 0 {
		resp.B = make([]byte, resp.N)
		copy(resp.B, buf[:resp.N])
	}
	if err != nil {
		if err.Error() != io.EOF.Error() {
			// we don't print warning if the conn is already closed
			_, ok := r.cm.Get(req.ConnID)
			if ok {
				r.log.WithError(err).Warn("Received unexpected error when reading from server.")
			}
		}
	}

	if wrappedConn, ok := conn.(*appnet.WrappedConn); ok {
		if skywireConn, ok := wrappedConn.Conn.(*appnet.SkywireConn); ok {
			if ngErr := skywireConn.GetError(); ngErr != nil {
				err = ngErr
			}
		}
	}

	resp.Err = ioErrToRPCIOErr(err)

	// avoid error in RPC pipeline, error is included in response body
	return nil
}

// CloseConn closes connection specified by `connID`.
func (r *RPCIngressGateway) CloseConn(connID *uint16, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "CloseConn", connID)(nil, &err)

	conn, err := r.popConn(*connID)
	if err != nil {
		return err
	}

	return conn.Close()
}

// CloseListener closes listener specified by `lisID`.
func (r *RPCIngressGateway) CloseListener(lisID *uint16, _ *struct{}) (err error) {
	defer rpcutil.LogCall(r.log, "CloseListener", lisID)(nil, &err)

	lis, err := r.popListener(*lisID)
	if err != nil {
		return err
	}

	return lis.Close()
}

// DeadlineReq contains arguments for deadline methods.
type DeadlineReq struct {
	ConnID   uint16
	Deadline time.Time
}

// SetDeadline sets deadline for connection specified by `connID`.
func (r *RPCIngressGateway) SetDeadline(req *DeadlineReq, _ *struct{}) error {
	conn, err := r.getConn(req.ConnID)
	if err != nil {
		return err
	}

	return conn.SetDeadline(req.Deadline)
}

// SetReadDeadline sets read deadline for connection specified by `connID`.
func (r *RPCIngressGateway) SetReadDeadline(req *DeadlineReq, _ *struct{}) error {
	conn, err := r.getConn(req.ConnID)
	if err != nil {
		return err
	}

	return conn.SetReadDeadline(req.Deadline)
}

// SetWriteDeadline sets read deadline for connection specified by `connID`.
func (r *RPCIngressGateway) SetWriteDeadline(req *DeadlineReq, _ *struct{}) error {
	conn, err := r.getConn(req.ConnID)
	if err != nil {
		return err
	}

	return conn.SetWriteDeadline(req.Deadline)
}

// popListener gets listener from the manager by `lisID` and removes it.
// Handles type assertion.
func (r *RPCIngressGateway) popListener(lisID uint16) (net.Listener, error) {
	lisIfc, err := r.lm.Pop(lisID)
	if err != nil {
		return nil, fmt.Errorf("no listener: %w", err)
	}

	return idmanager.AssertListener(lisIfc)
}

// popConn gets conn from the manager by `connID` and removes it.
// Handles type assertion.
func (r *RPCIngressGateway) popConn(connID uint16) (net.Conn, error) {
	connIfc, err := r.cm.Pop(connID)
	if err != nil {
		return nil, fmt.Errorf("no conn: %w", err)
	}

	return idmanager.AssertConn(connIfc)
}

// getListener gets listener from the manager by `lisID`. Handles type assertion.
func (r *RPCIngressGateway) getListener(lisID uint16) (net.Listener, error) {
	lisIfc, ok := r.lm.Get(lisID)
	if !ok {
		return nil, fmt.Errorf("no listener with key %d", lisID)
	}

	return idmanager.AssertListener(lisIfc)
}

// getConn gets conn from the manager by `connID`. Handles type assertion.
func (r *RPCIngressGateway) getConn(connID uint16) (net.Conn, error) {
	connIfc, ok := r.cm.Get(connID)
	if !ok {
		return nil, fmt.Errorf("no conn with key %d", connID)
	}

	return idmanager.AssertConn(connIfc)
}

func ioErrToRPCIOErr(err error) *RPCIOErr {
	if err == nil {
		return nil
	}

	rpcIOErr := &RPCIOErr{
		Text: err.Error(),
	}

	if netErr, ok := err.(net.Error); ok {
		rpcIOErr.NetErr = true
		rpcIOErr.Timeout = netErr.Timeout()
	}

	return rpcIOErr
}
