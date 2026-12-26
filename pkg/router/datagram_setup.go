// Package router pkg/router/datagram_setup.go c2-net-routing
//
// A DatagramRouteGroup sibling shares the reliable route's rules, transport and keys (#2607).
// Each end builds it from local intent only, so a one-sided sibling just drops datagrams.
package router

import (
	"context"
	"fmt"
	"io"
	"net"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/noise"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// DialRoutesDatagram dials with Datagram forced on and returns the conn and sibling. Keep
// the conn alive, since closing it tears down the route and the sibling.
func (r *router) DialRoutesDatagram(ctx context.Context, rPK cipher.PubKey, lPort, rPort routing.Port, opts *DialOptions) (net.Conn, *DatagramRouteGroup, error) {
	if opts == nil {
		opts = DefaultDialOptions()
	}
	opts.Datagram = true

	conn, err := r.DialRoutes(ctx, rPK, lPort, rPort, opts)
	if err != nil {
		return nil, nil, err
	}

	// The sibling uses the same descriptor as the initiator's route (forwardDesc).
	desc := routing.NewRouteDescriptor(r.conf.PubKey, rPK, lPort, rPort)
	dg, ok := r.datagramRouteGroup(desc)
	if !ok || dg == nil {
		// The peer registered no datagram intent for rPort, so the dial fails and is torn down.
		conn.Close() //nolint:errcheck,gosec // tearing down on the error path
		return nil, nil, fmt.Errorf("datagram: route to %s:%d established but peer registered no datagram sibling (is the remote port in datagram mode?)", rPK, rPort)
	}
	return conn, dg, nil
}

// acceptDatagramBuf bounds the accept backlog. When full the accept notice is lost but the
// route stays.
const acceptDatagramBuf = 64

// datagramAccept pairs an accept-side sibling with the local port it targets.
type datagramAccept struct {
	dg      *DatagramRouteGroup
	dstPort routing.Port
}

// AcceptDatagram blocks for the next accept-side sibling and its local port, or until ctx is
// done.
func (r *router) AcceptDatagram(ctx context.Context) (*DatagramRouteGroup, routing.Port, error) {
	select {
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	case <-r.done:
		return nil, 0, io.ErrClosedPipe
	case a := <-r.acceptDatagram:
		return a.dg, a.dstPort, nil
	}
}

// offerAcceptDatagram hands a sibling to the consumer without blocking, dropping it with a
// log if the backlog is full.
func (r *router) offerAcceptDatagram(dg *DatagramRouteGroup, dstPort routing.Port) {
	select {
	case r.acceptDatagram <- datagramAccept{dg: dg, dstPort: dstPort}:
	default:
		r.logger.WithField("dst_port", dstPort).
			Warn("datagram accept backlog full, dropping sibling notification")
	}
}

// RegisterDatagramPort makes routes to this local port get a datagram sibling. Pair it with
// UnregisterDatagramPort on teardown.
func (r *router) RegisterDatagramPort(port routing.Port) {
	r.mx.Lock()
	defer r.mx.Unlock()
	r.datagramPorts[port] = struct{}{}
}

// UnregisterDatagramPort clears a port's faithful-UDP intent.
func (r *router) UnregisterDatagramPort(port routing.Port) {
	r.mx.Lock()
	defer r.mx.Unlock()
	delete(r.datagramPorts, port)
}

// isDatagramPort reports whether port carries faithful-UDP intent.
func (r *router) isDatagramPort(port routing.Port) bool {
	r.mx.Lock()
	defer r.mx.Unlock()
	_, ok := r.datagramPorts[port]
	return ok
}

// closeDatagramSibling removes the sibling for desc, if any. It cannot detect a dead route
// itself, so every teardown of the reliable route must call this.
func (r *router) closeDatagramSibling(desc routing.RouteDescriptor) {
	r.mx.Lock()
	dg, ok := r.rgsDatagrams[desc]
	if ok {
		delete(r.rgsDatagrams, desc)
	}
	r.mx.Unlock()
	if ok && dg != nil {
		dg.Close() //nolint:errcheck,gosec // idempotent, always returns nil
	}
}

// buildDatagramSibling registers a sibling keyed from the reliable session, on a best-effort
// basis. Failures only log. wrapped is the network.EncryptConn conn.
func (r *router) buildDatagramSibling(rules routing.EdgeRules, nsConf noise.Config, wrapped net.Conn, tp *transport.ManagedTransport) {
	session, ok := wrapped.(sessionKeyExporter)
	if !ok {
		// An unencrypted route has no key to derive, so it gets no sibling.
		r.logger.WithField("desc", rules.Desc.String()).
			Warn("datagram sibling requested but route is not noise-encrypted; skipping")
		return
	}
	master, err := deriveDatagramMasterKey(session)
	if err != nil {
		r.logger.WithError(err).WithField("desc", rules.Desc.String()).
			Warn("datagram sibling: master-key derivation failed; skipping")
		return
	}

	// Each cipher uses the sender's role subkey and binds AAD to the receiver.
	myRole, peerRole := RoleResponder, RoleInitiator
	if nsConf.Initiator {
		myRole, peerRole = RoleInitiator, RoleResponder
	}
	outCipher, err := NewDatagramCipher(master, myRole, nsConf.RemotePK, nil)
	if err != nil {
		r.logger.WithError(err).WithField("desc", rules.Desc.String()).
			Warn("datagram sibling: out-cipher construction failed; skipping")
		return
	}
	inCipher, err := NewDatagramCipher(master, peerRole, nsConf.LocalPK, nil)
	if err != nil {
		r.logger.WithError(err).WithField("desc", rules.Desc.String()).
			Warn("datagram sibling: in-cipher construction failed; skipping")
		return
	}

	dg := NewDatagramRouteGroup(DefaultRouteGroupConfig(), r.rt, rules.Desc, r.mLogger)
	dg.AddRule(rules.Forward, tp, rules.Reverse)
	dg.SetCiphers(outCipher, inCipher)
	r.setDatagramRouteGroup(rules.Desc, dg)

	r.logger.WithField("desc", rules.Desc.String()).
		Debugf("datagram sibling registered (role=%d)", myRole)

	// Only the accept side offers the sibling. The dialer keeps its own.
	if !nsConf.Initiator {
		r.offerAcceptDatagram(dg, rules.Desc.DstPort())
	}
}
