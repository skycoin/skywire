// Package router pkg/router/route_group_close.go c2-net-routing
package router

import (
	"context"
	"fmt"
	"time"

	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

func (rg *RouteGroup) sendError(ctx context.Context, rule routing.Rule, tp *transport.ManagedTransport) error {
	errPayload := rg.GetError()
	if errPayload == nil {
		return nil
	}

	if !rg.isCloseInitiator() {
		return nil
	}

	packet, err := routing.MakeErrorPacket(rule.NextRouteID(), []byte(errPayload.Error()))
	if err != nil {
		return err
	}

	return rg.writePacket(ctx, tp, packet, rule.KeyRouteID())
}

// Close sends a Close packet with code on all ForwardRules, deletes all forward and
// consume rules from the routing table, and closes all Go channels.
func (rg *RouteGroup) close(code routing.CloseCode) error {
	if rg.isClosed() {
		return nil
	}

	rg.fireCloseObserver()

	// Snapshot the legs and release rg.mu before the slow broadcast and wait. The router's
	// single dispatch loop takes rg.mu for data packets, so holding it stalls all intake.
	rg.mu.Lock()
	for i := range rg.legs {
		if rg.legs[i].fwd == nil {
			rg.mu.Unlock()
			return ErrRuleTransportMismatch
		}
	}
	legs := append([]groupLeg(nil), rg.legs...)
	rg.mu.Unlock()

	closeInitiator := rg.isCloseInitiator()

	by, fallback := MuxByRemote, fmt.Sprintf("peer closed the group (code %d)", code)
	if closeInitiator {
		by, fallback = MuxByLocal, fmt.Sprintf("local close (code %d)", code)
	}
	rg.noteMuxEvent(MuxEvent{Event: MuxEventGroupClosed, By: by, LegIndex: -1, Legs: len(legs),
		Reason: rg.takeCloseReason(fallback)})

	if closeInitiator {
		// The first answer ends the wait. It also takes the group off the router's
		// map, so an answer on another leg would not get here.
		rg.closeDonePending.Store(1)
		rg.closeDone()
	}

	if closeInitiator {
		rg.broadcastClosePackets(code, legs)
	} else {
		// This runs on the packet loop of the whole visor, which must not wait
		// for the network.
		go rg.broadcastClosePackets(code, legs)
	}

	if closeInitiator && anyLiveTransport(legs) && rg.lastRecv.Load() != 0 {
		// As initiator, wait for the peer's close packets with a timeout, but only if a leg can
		// still carry the reply and the peer ever sent something. Otherwise none is coming.
		if err := rg.waitForCloseRouteGroup(closeRoutineTimeout); err != nil {
			rg.logger.Errorf("Error during close route group: %v", err)
		}
	} else if closeInitiator {
		// Not waiting, so nothing else will mark the close done.
		rg.closeDonePending.Store(0)
		rg.signalCloseDone()
	}

	// Re-read the rules under rg.mu, not the snapshot. The lock was released, so a leg may have
	// come or gone and every live rule must still be deleted.
	rg.mu.Lock()
	rules := make([]routing.RouteID, 0, 2*len(rg.legs)+len(rg.rvsOnly))
	for i := range rg.legs {
		if r := rg.legs[i].fwd; r != nil {
			rules = append(rules, r.KeyRouteID())
		}
	}
	// Delete reverse/consume rules too. Otherwise they linger until the keep-alive GC, and a
	// packet resolving one finds no route group (errRouteDescNotExist log spam).
	for i := range rg.legs {
		if r := rg.legs[i].rvs; r != nil {
			rules = append(rules, r.KeyRouteID())
		}
	}
	for _, r := range rg.rvsOnly {
		if r != nil {
			rules = append(rules, r.KeyRouteID())
		}
	}
	rg.mu.Unlock()

	rg.rt.DelRules(rules)

	if closeInitiator {
		rg.closedOnce.Do(func() { close(rg.closed) })
	}
	rg.once.Do(func() {
		// Do not close(rg.readCh). It has one sender per mux leg, so closing races with a send.
		// Closure is signaled only via rg.closed and rg.remoteClosed.
		rg.setRemoteClosed()
	})

	return nil
}

func (rg *RouteGroup) handleClosePacket(code routing.CloseCode) error {
	rg.logger.Debugf("Got close packet with code %d", code)

	if rg.isCloseInitiator() {
		// this route group initiated close loop and got response
		rg.logger.Debugf("Handling response close packet with code %d", code)

		if rg.closeDonePending.Add(-1) <= 0 {
			rg.signalCloseDone()
		}
		return nil
	}

	return rg.close(code)
}

// broadcastClosePackets sends error and close packets on a copy of the legs. It must run
// without rg.mu, since a dead transport can block it for closeRoutineTimeout.
func (rg *RouteGroup) broadcastClosePackets(code routing.CloseCode, legs []groupLeg) {
	// Use a timeout, or writePacket blocks forever on a dead transport and deadlocks the GC.
	ctx, cancel := context.WithTimeout(context.Background(), closeRoutineTimeout)
	defer cancel()

	for _, lg := range legs {
		tp, fwd := lg.tp, lg.fwd
		if tp == nil || fwd == nil {
			continue
		}

		if err := rg.sendError(ctx, fwd, tp); err != nil {
			rg.logger.WithError(err).Errorf("Failed to send error packet to %s", tp.Remote())
		}

		packet := routing.MakeClosePacket(fwd.NextRouteID(), code)
		if err := rg.writePacket(ctx, tp, packet, fwd.KeyRouteID()); err != nil {
			rg.logger.WithError(err).Errorf("Failed to send close packet to %s", tp.Remote())
		}
	}
}

// closeDone returns the channel the close initiator waits on, created on first use.
// It lasts the group's life, so a repeat close finds it signaled and does not wait.
func (rg *RouteGroup) closeDone() chan struct{} {
	rg.closeDoneMu.Lock()
	defer rg.closeDoneMu.Unlock()
	if rg.closeDoneCh == nil {
		rg.closeDoneCh = make(chan struct{})
	}
	return rg.closeDoneCh
}

// signalCloseDone releases every waiter, exactly once.
func (rg *RouteGroup) signalCloseDone() {
	ch := rg.closeDone()
	rg.closeDoneOnce.Do(func() { close(ch) })
}

func (rg *RouteGroup) waitForCloseRouteGroup(waitTimeout time.Duration) error {
	select {
	case <-rg.closeDone():
		return nil
	case <-time.After(waitTimeout):
		// Force-complete: zero the counter and signal the channel.
		rg.closeDonePending.Store(0)
		rg.signalCloseDone()
		return fmt.Errorf("close route group timed out after %v", waitTimeout)
	}
}

func (rg *RouteGroup) isCloseInitiator() bool {
	return rg.closeInitiated.Load() == 1
}

func (rg *RouteGroup) setRemoteClosed() {
	rg.remoteClosedOnce.Do(func() {
		close(rg.remoteClosed)
	})
}

func (rg *RouteGroup) isRemoteClosed() bool {
	return chanClosed(rg.remoteClosed)
}

func (rg *RouteGroup) isClosed() bool {
	return chanClosed(rg.closed)
}

func chanClosed(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
	}

	return false
}

// SetCloseObserver sets a one-shot callback run on close with the group's age and payload
// bytes received. Call at most once per group. A nil fn clears it.
func (rg *RouteGroup) SetCloseObserver(fn func(age time.Duration, carried uint64)) {
	rg.closeObserverMu.Lock()
	rg.closeObserver = fn
	rg.closeObserverMu.Unlock()
}

// fireCloseObserver runs — and then drops — the close observer, so it is called
// exactly once even if close() is reached twice.
func (rg *RouteGroup) fireCloseObserver() {
	rg.closeObserverMu.Lock()
	fn := rg.closeObserver
	rg.closeObserver = nil
	rg.closeObserverMu.Unlock()
	if fn == nil {
		return
	}
	var age time.Duration
	if !rg.createdAt.IsZero() {
		age = time.Since(rg.createdAt)
	}
	fn(age, rg.networkStats.BandwidthReceived()+rg.networkStats.BandwidthSent())
}
