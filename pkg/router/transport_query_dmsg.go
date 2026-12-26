// Package router pkg/router/transport_query_dmsg.go c2-net-routing
//
// Delivers the RSN-signed transport query over dmsg to DmsgTransportQueryPort. It uses gob
// RPC like the setup-node path, and init_router.go wires both halves.
package router

import (
	"context"
	"errors"
	"time"

	gobrpc "github.com/0magnet/gobrpc"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/transport"
)

// transportQueryRPCName is the net/rpc service name the query gateway registers
// under; the deliverer calls transportQueryRPCName+".Query".
const transportQueryRPCName = "TransportQueryRPCGateway"

// TransportQueryRPCGateway is the destination's RPC gateway. It checks the RSN signature
// against TrustedRSNs and returns its own transports in compact form.
type TransportQueryRPCGateway struct {
	LocalPK cipher.PubKey
	// TrustedRSNs returns the current trusted-RSN public keys (typically
	// conf.EffectiveRouteSetupNodes) so allowlist edits at runtime are honored.
	TrustedRSNs func() []cipher.PubKey
	TM          *transport.Manager
	Log         *logging.Logger
}

// Query verifies the signed query and returns this visor's transport list. Verification
// errors reach the requester as RPC errors.
func (g *TransportQueryRPCGateway) Query(q *TransportQuery, reply *TransportQueryResponse) error {
	if q == nil {
		return errors.New("transport-query: nil query")
	}
	trusted := map[cipher.PubKey]struct{}{}
	if g.TrustedRSNs != nil {
		for _, pk := range g.TrustedRSNs() {
			trusted[pk] = struct{}{}
		}
	}
	resp, err := BuildTransportQueryResponse(q, g.LocalPK, trusted, g.TM)
	if err != nil {
		if g.Log != nil {
			g.Log.WithError(err).WithField("requester", q.RequesterPK).
				Warn("transport-query: rejected")
		}
		return err
	}
	*reply = *resp
	if g.Log != nil {
		g.Log.WithField("requester", q.RequesterPK).
			WithField("entries", len(resp.Entries)).
			Debug("transport-query: answered")
	}
	return nil
}

// ServeTransportQueryListener serves the gateway until ctx ends or the listener fails, so
// run it in a goroutine. It is only used when the RSN-oracle path is enabled.
func ServeTransportQueryListener(ctx context.Context, dmsgC *dmsg.Client, gw *TransportQueryRPCGateway, log *logging.Logger) error {
	if dmsgC == nil {
		return errors.New("transport-query: nil dmsg client")
	}
	lis, err := dmsgC.Listen(skyenv.DmsgTransportQueryPort)
	if err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		_ = lis.Close() //nolint:errcheck
	}()

	rpcS := gobrpc.NewServer()
	if err := registerTransportQueryRPCGateway(rpcS, transportQueryRPCName, gw); err != nil {
		return err
	}

	if log != nil {
		log.WithField("dmsg_port", skyenv.DmsgTransportQueryPort).
			Info("RSN-oracle transport-query listener started")
	}
	for {
		conn, err := lis.AcceptStream()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, dmsg.ErrEntityClosed) {
				return nil
			}
			return err
		}
		go func() {
			defer conn.Close()                                     //nolint:errcheck
			_ = conn.SetDeadline(time.Now().Add(30 * time.Second)) //nolint:errcheck
			rpcS.ServeConn(conn)
		}()
	}
}

// dmsgTransportQueryDeliverer implements TransportQueryDeliverer by dialing the
// destination over dmsg and issuing the Query RPC.
type dmsgTransportQueryDeliverer struct {
	dmsgC *dmsg.Client
	log   *logging.Logger
}

// NewDmsgTransportQueryDeliverer builds a dmsg-direct query deliverer.
func NewDmsgTransportQueryDeliverer(dmsgC *dmsg.Client, log *logging.Logger) TransportQueryDeliverer {
	return &dmsgTransportQueryDeliverer{dmsgC: dmsgC, log: log}
}

func (d *dmsgTransportQueryDeliverer) DeliverTransportQuery(ctx context.Context, dst cipher.PubKey, q *TransportQuery) (*TransportQueryResponse, error) {
	if d.dmsgC == nil {
		return nil, errors.New("transport-query: nil dmsg client")
	}
	dialCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	conn, err := d.dmsgC.Dial(dialCtx, dmsg.Addr{PK: dst, Port: skyenv.DmsgTransportQueryPort})
	if err != nil {
		return nil, err
	}
	defer conn.Close() //nolint:errcheck

	rpcC := gobrpc.NewClient(conn)
	defer rpcC.Close() //nolint:errcheck

	var reply TransportQueryResponse
	if err := rpcCall(ctx, rpcC, transportQueryRPCName+".Query", q, &reply); err != nil {
		return nil, err
	}
	return &reply, nil
}

// dmsgRSNOracle is the visor's DstTransportOracle. Each call opens a new RSN connection,
// gets a signed query and delivers it to the destination over dmsg.
type dmsgRSNOracle struct {
	dmsgC      *dmsg.Client
	setupNodes []cipher.PubKey
	deliverer  TransportQueryDeliverer
	log        *logging.Logger
}

// NewDmsgRSNOracle builds the production DstTransportOracle over dmsg, trusting setupNodes.
// It returns nil with no setup nodes, leaving the path inert.
func NewDmsgRSNOracle(dmsgC *dmsg.Client, setupNodes []cipher.PubKey, log *logging.Logger) DstTransportOracle {
	if dmsgC == nil || len(setupNodes) == 0 {
		return nil
	}
	return &dmsgRSNOracle{
		dmsgC:      dmsgC,
		setupNodes: setupNodes,
		deliverer:  NewDmsgTransportQueryDeliverer(dmsgC, log),
		log:        log,
	}
}

func (o *dmsgRSNOracle) DstTransports(ctx context.Context, src, dst cipher.PubKey) ([]*transport.Entry, error) {
	client, err := NewSetupClient(ctx, o.log, o.dmsgC, o.setupNodes)
	if err != nil {
		return nil, err
	}
	defer client.Close() //nolint:errcheck
	return fetchDstTransportsViaOracle(ctx, client.RPCClient(), o.deliverer, src, dst)
}
