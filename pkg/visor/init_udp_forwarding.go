// Package visor pkg/visor/init_udp_forwarding.go c3-vis-core
// Accept side of faithful-UDP port forwarding (#2607 stage-4c), bridging datagram routes to
// local UDP services. The dial side is appnet DialPacket.
package visor

import (
	"net"
	"slices"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// udpForwardLivenessPoll is how often a bridge checks its route, since a one-way UDP flow
// has no writes to trip failure detection.
const udpForwardLivenessPoll = 10 * time.Second

// registerUDPForwardPorts marks every UDP forwarded port datagram-capable so the router
// accepts datagram routes to it. It is idempotent.
func (v *Visor) registerUDPForwardPorts() {
	if v.router == nil {
		return
	}
	for _, fp := range v.forwardedPorts.List() {
		if fp.UDP {
			v.router.RegisterDatagramPort(routing.Port(fp.Port)) //nolint:gosec // port fits routing.Port
		}
	}
}

// serveUDPForwards accepts datagram siblings and bridges each to its local UDP service
// until v.ctx is done or the router closes.
func (v *Visor) serveUDPForwards(log *logging.Logger) {
	for {
		dg, dstPort, err := v.router.AcceptDatagram(v.ctx)
		if err != nil {
			log.WithError(err).Debug("UDP-forward accept loop stopping")
			return
		}
		fp := v.forwardedPorts.Get(int(dstPort))
		if fp == nil || !fp.UDP {
			log.WithField("dst_port", dstPort).
				Warn("accepted datagram for an unknown/non-UDP forwarded port; closing sibling")
			dg.Close() //nolint:errcheck,gosec
			continue
		}
		if !udpPeerAllowed(fp.Whitelist, dg.RemoteAddr()) {
			log.WithField("dst_port", dstPort).WithField("remote", dg.RemoteAddr().String()).Info("UDP forward refused: not whitelisted")
			dg.Close() //nolint:errcheck,gosec
			continue
		}
		go v.bridgeUDPForward(dg, *fp, log)
	}
}

// udpPeerAllowed reports whether the peer at addr may use a UDP forward with
// this whitelist. An empty whitelist lets everyone in.
func udpPeerAllowed(whitelist []cipher.PubKey, addr net.Addr) bool {
	if len(whitelist) == 0 {
		return true
	}
	peer, ok := addr.(routing.Addr)
	return ok && slices.Contains(whitelist, peer.PubKey)
}

// bridgeUDPForward pumps datagrams between a sibling and the local UDP service until the
// route or the visor goes away.
func (v *Visor) bridgeUDPForward(dg *router.DatagramRouteGroup, fp visorapi.ForwardedPort, log *logging.Logger) {
	target := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: fp.EffectiveLocalPort()}

	// skynetToLocal writes to the service and localToSkynet sends its replies back.
	local, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		log.WithError(err).WithField("target", target.String()).
			Warn("UDP-forward: failed to bind local socket; dropping route")
		dg.Close() //nolint:errcheck,gosec
		return
	}

	var pk cipher.PubKey
	if peer, ok := dg.RemoteAddr().(routing.Addr); ok {
		pk = peer.PubKey
	}
	defer v.forwardConns.opened(fp.Port, pk, dg)()
	if !v.isPeerAllowed(fp.Port, pk) {
		_ = local.Close() //nolint:errcheck
		_ = dg.Close()    //nolint:errcheck
		return
	}

	bridge := NewUDPBridge(local, dg, UDPBridgeConfig{Logger: log})
	bridge.SetLocalPeer(target) // server side: send inbound to the service
	bridge.Start()
	log.WithField("port", fp.Port).WithField("local", target.String()).
		Debug("UDP-forward bridge established")

	// Poll IsAlive, since a one-way flow has no write failure to show the route died.
	defer bridge.Close() //nolint:errcheck
	for {
		select {
		case <-v.ctx.Done():
			return
		case <-bridge.closed:
			return
		default:
		}
		if !dg.Alive() {
			return
		}
		select {
		case <-v.ctx.Done():
			return
		case <-time.After(udpForwardLivenessPoll):
		}
	}
}
