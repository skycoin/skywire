// Package router pkg/router/setup_rpc_gateway.go c2-net-routing
package router

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"time"

	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/router/setupmetrics"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/transport/network"
)

// errCascadeUnavailable is returned by the cascade-sign RPCs when the RSN
// has no CascadeBuilder configured (cascade disabled / DMSG-only mode).
var errCascadeUnavailable = errors.New("cascade signing unavailable on this setup node")

// SetupRPCGateway is a RPC interface for setup node.
type SetupRPCGateway struct {
	Metrics setupmetrics.Metrics
	Ctx     context.Context
	Conn    net.Conn
	ReqPK   cipher.PubKey
	Dialer  network.Dialer
	Pool    *ClientPool     // optional: reuse connections across requests
	Cascade *CascadeBuilder // optional: cascade route setup
	Timeout time.Duration
}

// Setup-node capability names. A client sends a newer request shape only when the node has
// advertised it, so an old setup node never gets a message it cannot decode.
const (
	// CapBatchRouteSetup means DialRouteGroupBatch is implemented: N routes to
	// one destination in one request, with the per-hop work coalesced.
	CapBatchRouteSetup = "batch-route-setup"
	// CapCascadeSign means the CascadeSign* RPCs are implemented (the
	// source-driven cascade, where the node signs and the source injects).
	CapCascadeSign = "cascade-sign"
	// CapTransportQuery means SignTransportQuery is implemented (the RSN-oracle
	// destination-transport query).
	CapTransportQuery = "transport-query"
)

// setupCaps is what this build advertises. Order is stable so the list reads
// the same on every node.
func (g *SetupRPCGateway) setupCaps() []string {
	caps := []string{CapBatchRouteSetup}
	if g.Cascade != nil {
		caps = append(caps, CapCascadeSign, CapTransportQuery)
	}
	return caps
}

// CapabilitiesArgs is the request for the Capabilities RPC.
type CapabilitiesArgs struct{}

// CapabilitiesReply lists the request shapes this setup node understands.
type CapabilitiesReply struct {
	Caps []string `json:"caps"`
}

// Capabilities is the handshake a client uses before sending a newer request shape. An old
// setup node answers "can't find method", which the client reads as no capabilities.
func (g *SetupRPCGateway) Capabilities(_ *CapabilitiesArgs, reply *CapabilitiesReply) error {
	reply.Caps = g.setupCaps()
	return nil
}

// DialRouteGroupBatch sets up every route in the batch in one request. A failed route gets a
// per-route Error, and an error return means the whole batch was refused.
func (g *SetupRPCGateway) DialRouteGroupBatch(batch *routing.BidirectionalRouteBatch, reply *routing.BidirectionalRouteBatchReply) error {
	log := logging.MustGetLogger("batch-request:" + g.ReqPK.String())
	if batch == nil {
		return routing.ErrBatchEmpty
	}
	if err := batch.Check(); err != nil {
		log.WithError(err).Warn("DialRouteGroupBatch: invalid batch")
		return err
	}

	// The batch shares one deadline with its members. It scales with the batch size, capped so
	// a client cannot pin a handler open with MaxBatchRoutes.
	timeout := g.Timeout
	if n := len(batch.Routes); n > 1 {
		timeout = time.Duration(n) * g.Timeout / 2
		if ceil := 4 * g.Timeout; timeout > ceil {
			timeout = ceil
		}
	}
	ctx, cancel := context.WithTimeout(g.Ctx, timeout)
	defer cancel()

	results, savings := CreateRouteGroupBatch(ctx, g.Dialer, g.Pool, *batch, g.Metrics)
	reply.Results = results
	log.WithField("routes", savings.Routes).
		WithField("rpcs_saved", savings.Saved()).
		Debug("Batched route setup answered")
	return nil
}

// DialRouteGroup dials RouteGroups for route and rules.
func (g *SetupRPCGateway) DialRouteGroup(route routing.BidirectionalRoute, rules *routing.EdgeRules) (err error) {
	log := logging.MustGetLogger("request:" + g.ReqPK.String())
	defer g.Metrics.RecordRequest()(rules, &err)
	if c, ok := g.Metrics.(*setupmetrics.Collector); ok {
		c.RecordSetupKind(setupmetrics.SetupKindSingle, 1)
	}

	ctx, cancel := context.WithTimeout(g.Ctx, g.Timeout)
	defer cancel()

	// Do not close g.Conn on deadline. serveSetup's RPC server owns it, and closing it here
	// corrupts router state so all later setups fail with "read/write on closed pipe".

	initRules, err := CreateRouteGroup(ctx, g.Dialer, g.Pool, g.Cascade, route, g.Metrics)
	if err != nil {
		log.WithError(err).Warn("CreateRouteGroup failed")
		return err
	}

	// Confirm routes with initiating visor.
	*rules = initRules
	return nil
}

// CascadeSignReserveArgs is the request for CascadeSignReserve.
type CascadeSignReserveArgs struct {
	Route routing.BidirectionalRoute
}

// CascadeSignReserveReply carries the RSN-signed reserve cascades. The source, not the RSN,
// sends them over its own transports and collects the route ID ACKs.
type CascadeSignReserveReply struct {
	FwdSessionID    uint64
	FwdReserveBytes []byte
	RevSessionID    uint64
	RevReserveBytes []byte
}

// CascadeSignReserve builds and signs the per-hop reserve cascades for both directions and
// returns them with the session IDs. It never dials hops or sends anything.
func (g *SetupRPCGateway) CascadeSignReserve(args *CascadeSignReserveArgs, reply *CascadeSignReserveReply) error {
	log := logging.MustGetLogger("cascade-sign-reserve:" + g.ReqPK.String())
	if c, ok := g.Metrics.(*setupmetrics.Collector); ok {
		c.RecordSetupKind(setupmetrics.SetupKindCascadeSign, 1)
	}
	if g.Cascade == nil {
		return errCascadeUnavailable
	}
	if err := args.Route.Check(); err != nil {
		log.WithError(err).Warn("CascadeSignReserve: invalid route")
		return err
	}

	fwdSessionID, fwdBytes, revSessionID, revBytes, err := signReserveCascades(g.Cascade, args.Route)
	if err != nil {
		log.WithError(err).Warn("CascadeSignReserve failed")
		return err
	}

	reply.FwdSessionID = fwdSessionID
	reply.FwdReserveBytes = fwdBytes
	reply.RevSessionID = revSessionID
	reply.RevReserveBytes = revBytes
	return nil
}

// CascadeSignInstallArgs is the CascadeSignInstall request. The RSN recomputes rules from
// the route and collected route IDs and does not trust source-supplied rules.
type CascadeSignInstallArgs struct {
	Route        routing.BidirectionalRoute
	FwdSessionID uint64
	RevSessionID uint64
	FwdRouteIDs  []routing.RouteID
	RevRouteIDs  []routing.RouteID
}

// CascadeSignInstallReply carries the RSN-signed install cascades plus the
// initiating-edge rules the source installs locally and returns to the dialer.
type CascadeSignInstallReply struct {
	FwdInstallBytes []byte
	RevInstallBytes []byte
	InitEdge        routing.EdgeRules
}

// CascadeSignInstall recomputes the rules from the source-collected route IDs and returns the
// signed install cascades for the source to inject, plus the initiating EdgeRules.
func (g *SetupRPCGateway) CascadeSignInstall(args *CascadeSignInstallArgs, reply *CascadeSignInstallReply) error {
	log := logging.MustGetLogger("cascade-sign-install:" + g.ReqPK.String())
	if g.Cascade == nil {
		return errCascadeUnavailable
	}
	if err := args.Route.Check(); err != nil {
		log.WithError(err).Warn("CascadeSignInstall: invalid route")
		return err
	}

	fwdBytes, revBytes, initEdge, err := signInstallCascades(
		g.Cascade, args.Route,
		args.FwdSessionID, args.RevSessionID,
		args.FwdRouteIDs, args.RevRouteIDs,
	)
	if err != nil {
		log.WithError(err).Warn("CascadeSignInstall failed")
		return err
	}

	reply.FwdInstallBytes = fwdBytes
	reply.RevInstallBytes = revBytes
	reply.InitEdge = initEdge
	return nil
}

// SignTransportQueryArgs is the request for SignTransportQuery: the source asks
// the RSN to sign a transport-query capability targeting a destination.
type SignTransportQueryArgs struct {
	RequesterPK cipher.PubKey // source S making the request
	TargetPK    cipher.PubKey // destination D whose transports are requested
}

// SignTransportQueryReply carries the RSN-signed query. The RSN does not contact the
// destination. The source sends it there and the destination checks its trusted RSNs.
type SignTransportQueryReply struct {
	Query *TransportQuery
}

// SignTransportQuery signs a TransportQuery for args.TargetPK on behalf of args.RequesterPK.
// It uses the cascade RSN keypair, so the same trusted-RSN authorization gates it.
func (g *SetupRPCGateway) SignTransportQuery(args *SignTransportQueryArgs, reply *SignTransportQueryReply) error {
	log := logging.MustGetLogger("sign-transport-query:" + g.ReqPK.String())
	if g.Cascade == nil {
		return errCascadeUnavailable
	}
	var nonceBuf [8]byte
	if _, err := rand.Read(nonceBuf[:]); err != nil {
		return err
	}
	q := &TransportQuery{
		RSNPK:       g.Cascade.rsnPK,
		TargetPK:    args.TargetPK,
		RequesterPK: args.RequesterPK,
		Nonce:       binary.BigEndian.Uint64(nonceBuf[:]),
	}
	if err := q.Sign(g.Cascade.rsnSK); err != nil {
		log.WithError(err).Warn("SignTransportQuery: sign failed")
		return err
	}
	reply.Query = q
	return nil
}

// RelayPeersArgs is the request for the RelayPeers RPC.
type RelayPeersArgs struct{}

// RelayPeersReply contains the RSN's transport peer PKs so visors
// can cache them for future relay-based route setup without DMSG.
type RelayPeersReply struct {
	Peers []cipher.PubKey `json:"peers"`
}

// RelayPeers returns visors with direct transports to this RSN, so callers can relay later
// setup requests through them instead of using DMSG.
func (g *SetupRPCGateway) RelayPeers(_ *RelayPeersArgs, reply *RelayPeersReply) error {
	if g.Cascade == nil || g.Cascade.tm == nil {
		reply.Peers = nil
		return nil
	}
	var peers []cipher.PubKey
	g.Cascade.tm.WalkTransports(func(tp *transport.ManagedTransport) bool {
		if !tp.Closed() {
			peers = append(peers, tp.Remote())
		}
		return true
	})
	reply.Peers = peers
	return nil
}

// HealthCheckArgs is an empty struct for the health check call.
type HealthCheckArgs struct{}

// HealthCheckReply is returned by the HealthCheck RPC method.
type HealthCheckReply struct {
	Status string `json:"status"`
	// Caps lists the request shapes this node understands, as the Capabilities RPC does, so a
	// health probe doubles as negotiation.
	Caps    []string `json:"caps,omitempty"`
	Version string   `json:"version,omitempty"`
	Commit  string   `json:"commit,omitempty"`
	Date    string   `json:"date,omitempty"`
}

// HealthCheck to test if the setup node is responsive.
func (g *SetupRPCGateway) HealthCheck(_ *HealthCheckArgs, reply *HealthCheckReply) error {
	log := logging.MustGetLogger("health-check")
	log.WithField("remote_pk", g.ReqPK.String()).Info("Health check received from RSN")
	info := buildinfo.Get()
	reply.Status = "OK"
	reply.Caps = g.setupCaps()
	reply.Version = info.Version
	reply.Commit = info.Commit
	reply.Date = info.Date
	return nil
}
