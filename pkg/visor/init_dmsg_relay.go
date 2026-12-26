// Package visor pkg/visor/init_dmsg_relay.go c3-vis-core
// dmsg over skynet through this visor (#4484 stage 3): a relay on DmsgRelayPort and the
// dial carrier for skynet:// servers. Neither registers or opens TCP.
package visor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/transport"
)

// skynetSessionDialTimeout bounds one relay session dial over skynet.
const skynetSessionDialTimeout = 30 * time.Second

// skynetSessionDialer dials a skynet://<pk>:<port> relay. As a carrier dial it uses an
// existing direct transport and sets up a route only without one (#4839).
func skynetSessionDialer(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != dmsg.CarrierSkynet {
		return nil, fmt.Errorf("dmsg session dialer: unsupported carrier %q", network)
	}
	pk, port, err := dmsg.ParseSkynetAddr(addr)
	if err != nil {
		return nil, err
	}
	// Mark a carrier dial so min_hops does not apply, or a private visor cannot converge onto
	// skynet.
	dialCtx, cancel := context.WithTimeout(appnet.WithCarrierDial(ctx), skynetSessionDialTimeout)
	defer cancel()
	return appnet.DialContext(dialCtx, appnet.Addr{
		Net:    appnet.TypeSkynet,
		PubKey: pk,
		Port:   routing.Port(port),
	})
}

// initDmsgRelay serves relay sessions on skynet DmsgRelayPort. The peer must pass
// relayPeerAllowed, and its dmsg key must match the route's key.
func (v *Visor) initDmsgRelay(ctx context.Context, dmsgC *dmsg.Client) {
	log := v.MasterLogger().PackageLogger("dmsg_relay")
	goServeSkynetMirror(ctx, v.conf.PK, skyenv.DmsgRelayPort, "dmsg_relay", log,
		func(lis net.Listener) {
			go func() {
				<-ctx.Done()
				_ = lis.Close() //nolint:errcheck
			}()
			for {
				conn, err := lis.Accept()
				if err != nil {
					if ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
						log.WithError(err).Warn("dmsg relay accept failed; relay listener stopped")
					}
					return
				}
				routePK, pkKnown := remotePK(conn.RemoteAddr())
				if pkKnown && !v.relayPeerAllowed(routePK) {
					// Refuse before the handshake: the route already names the
					// peer, so an unlisted one costs no crypto.
					log.WithField("peer", routePK.String()).Debug("dmsg relay: peer not whitelisted")
					_ = conn.Close() //nolint:errcheck
					continue
				}
				go func(conn net.Conn) {
					allow := func(pk cipher.PubKey) bool {
						if pkKnown && pk != routePK {
							return false
						}
						return v.relayPeerAllowed(pk)
					}
					if err := dmsgC.AcceptRelaySession(ctx, conn, allow); err != nil {
						log.WithError(err).Debug("dmsg relay session ended with error")
					}
				}(conn)
			}
		})
}

// relayPeerAllowed reports whether pk may use this visor's relay: a whitelisted peer or a
// visor this node manages as hypervisor.
func (v *Visor) relayPeerAllowed(pk cipher.PubKey) bool {
	if v.peerWhitelist != nil {
		if ok, err := v.peerWhitelist.Get(pk); err == nil && ok {
			return true
		}
	}
	if slices.Contains(v.remoteVisorKeys(), pk) {
		return true
	}
	// A peer we hold a transport to may relay through us: a transport is
	// mutual, and a tab served by this visor has exactly one — to us.
	return v.hasTransportTo(pk)
}

// relayNominationInterval is how often the visor re-derives its relay
// nominees from the transports it currently holds.
const relayNominationInterval = 10 * time.Second

// nominateRelayPeers keeps dmsg relay nominees current with no config, since a relay
// cannot read or forge streams. Hypervisors are never nominated.
func (v *Visor) nominateRelayPeers(ctx context.Context, dmsgC *dmsg.Client, log *logging.Logger) {
	t := time.NewTicker(relayNominationInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			v.scanPendingPairs()
			nominees := v.relayNominees()
			if dmsgC.SetRelayPeers(nominees, skyenv.DmsgRelayPort) {
				log.WithField("nominees", nominees).Info("dmsg relay nominees changed")
			}
		}
	}
}

// relayHubLimit bounds the nominated visor+dmsg-server hubs, since each costs a dial.
const relayHubLimit = 4

// relayNominees returns hubs first, then live transport peers, because an ordinary peer
// is useful only while it keeps sessions of its own.
func (v *Visor) relayNominees() []cipher.PubKey {
	if v.conf == nil {
		return nil
	}
	seen := make(map[cipher.PubKey]struct{})
	for _, pk := range v.conf.Hypervisors {
		seen[pk] = struct{}{} // never relay through something that manages us
	}
	seen[v.conf.PK] = struct{}{}
	out := v.hubRelayNominees(seen)
	out = append(out, v.transportRelayNominees(seen, relayNomineeLimit-len(out))...)
	return out
}

// relayNomineeLimit bounds the whole nominee set, since each nominee costs a dial.
const relayNomineeLimit = 6

// transportRelayNominees returns live transport peers, pinned ones first. A pin is not
// required.
func (v *Visor) transportRelayNominees(seen map[cipher.PubKey]struct{}, limit int) []cipher.PubKey {
	if v.tpM == nil || v.conf == nil || limit <= 0 {
		return nil
	}
	pinned := make(map[cipher.PubKey]struct{}, len(v.conf.PersistentTransports))
	for _, pt := range v.conf.PersistentTransports {
		pinned[pt.PK] = struct{}{}
	}
	var pins, rest []cipher.PubKey
	v.tpM.WalkTransports(func(tp *transport.ManagedTransport) bool {
		pk := tp.Remote()
		if tp.Closed() {
			return true
		}
		if _, dup := seen[pk]; dup {
			return true
		}
		seen[pk] = struct{}{}
		if _, ok := pinned[pk]; ok {
			pins = append(pins, pk)
			return true
		}
		rest = append(rest, pk)
		return true
	})
	// Keep a stable order, or the set looks changed each tick and restarts the serve pass.
	sortPubKeys(pins)
	sortPubKeys(rest)
	out := append(pins, rest...)
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// hubRelayNominees returns visors whose discovery entry has both Client and Server, so
// they can relay. Directly reachable ones come first.
func (v *Visor) hubRelayNominees(seen map[cipher.PubKey]struct{}) []cipher.PubKey {
	if v.dmsgServersCache == nil || v.conf == nil {
		return nil
	}
	var direct, remote []cipher.PubKey
	for _, e := range v.dmsgServersCache.All() {
		if e == nil || e.Server == nil || e.Client == nil {
			continue // a plain server, or a plain client: not a hub
		}
		pk := e.Static
		if pk == v.conf.PK {
			continue
		}
		if _, dup := seen[pk]; dup {
			continue
		}
		seen[pk] = struct{}{}
		if v.hasTransportTo(pk) {
			direct = append(direct, pk)
			continue
		}
		remote = append(remote, pk)
	}
	// Stable order: the nominee set is compared for equality every tick, and a
	// set that reshuffles would restart the client's serve pass each time.
	sortPubKeys(direct)
	sortPubKeys(remote)
	out := append(direct, remote...)
	if len(out) > relayHubLimit {
		out = out[:relayHubLimit]
	}
	return out
}

// sortPubKeys orders keys by their bytes, which matches their hex order.
func sortPubKeys(pks []cipher.PubKey) {
	slices.SortFunc(pks, func(a, b cipher.PubKey) int { return bytes.Compare(a[:], b[:]) })
}

// hasTransportTo reports whether this visor holds a live transport to pk.
func (v *Visor) hasTransportTo(pk cipher.PubKey) bool {
	if v.tpM == nil {
		return false
	}
	found := false
	v.tpM.WalkTransports(func(tp *transport.ManagedTransport) bool {
		if tp.Remote() == pk && !tp.Closed() {
			found = true
			return false
		}
		return true
	})
	return found
}
