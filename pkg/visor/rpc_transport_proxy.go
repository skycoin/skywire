// Package visor pkg/visor/rpc_transport_proxy.go c3-vis-core
// CLI access to a remote visor's RPC over our transport to it. The remote must have our PK
// in its hypervisor or dmsgpty whitelist.
package visor

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	rpc "github.com/0magnet/gobrpc"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

// TransportRPCProxyRequest is the request for the TransportRPCProxy RPC method.
type TransportRPCProxyRequest struct {
	RemotePK cipher.PubKey `json:"remote_pk"`
	Method   string        `json:"method"`
	Args     []byte        `json:"args"` // JSON-encoded RPC args
}

// TransportRPCProxyReply is the response from the TransportRPCProxy RPC method.
type TransportRPCProxyReply struct {
	Result []byte `json:"result"` // JSON-encoded RPC result
	Error  string `json:"error,omitempty"`
}

// TransportRPCCall proxies an RPC over a VStream, with optional JSON args. It must use
// v.transportRPCMux, the VisorRPCPacket handler, or responses never arrive.
func (v *Visor) TransportRPCCall(remotePK cipher.PubKey, method string, args json.RawMessage) (json.RawMessage, error) {
	if v.tpM == nil {
		return nil, fmt.Errorf("transport manager not available")
	}
	if v.transportRPCMux == nil {
		return nil, fmt.Errorf("transport RPC not initialized")
	}

	// The transport may not exist yet on a fresh visor, so try to create one.
	if err := v.ensureFastTransport(remotePK); err != nil {
		return nil, fmt.Errorf("transport rpc: ensure transport to %s: %w", remotePK.String(), err)
	}

	rpcC, err := DialTransportRPC(v.transportRPCMux, remotePK)
	if err != nil {
		return nil, err
	}
	defer rpcC.Close() //nolint:errcheck,gosec

	var rpcArgs any = &struct{}{}
	if len(args) > 0 {
		rpcArgs = &args
	}

	var result json.RawMessage
	if err := rpcC.Call(method, rpcArgs, &result); err != nil {
		return nil, fmt.Errorf("remote RPC %s: %w", method, err)
	}
	return result, nil
}

// ensureFastTransport makes a direct transport if none exists, within 8s. dmsg is
// excluded since VStreamMux cannot use it.
func (v *Visor) ensureFastTransport(remotePK cipher.PubKey) error {
	ctx, cancel := context.WithTimeout(context.Background(), fastTransportWait)
	defer cancel()
	return v.ensureFastTransportCtx(ctx, remotePK)
}

// ensureDirectTransport is ensureFastTransport for a waiting skynet dial. It tries the LAN
// address first, asks AR uncached and ends with ctx.
func (v *Visor) ensureDirectTransport(ctx context.Context, remotePK cipher.PubKey) error {
	if v.tpM == nil {
		return errors.New("transport manager not available yet")
	}
	ctx = addrresolver.AskResolver(ctx)
	if hasFastTransportTo(v.tpM, remotePK) {
		v.fastTransportUpgrade(ctx, remotePK)
		return nil
	}
	err := v.tpM.EnsureLocalTransport(ctx, remotePK)
	if err == nil || !errors.Is(err, transport.ErrNotLocal) {
		return err
	}
	return v.ensureFastTransportCtx(ctx, remotePK)
}

// ensureFastTransportCtx waits for the race until ctx ends. The race goes on after that, so
// that a slow type such as WebRTC serves the next dial.
func (v *Visor) ensureFastTransportCtx(ctx context.Context, remotePK cipher.PubKey) error {
	if v.tpM == nil {
		return errors.New("transport manager not available yet")
	}
	if hasFastTransportTo(v.tpM, remotePK) {
		v.fastTransportUpgrade(ctx, remotePK)
		return nil
	}
	err := v.fastTransports.wait(ctx, remotePK, func(raceCtx context.Context) error {
		first, later := fastTransportWaves(v.tpM.PreferredDirectCreateOrder())
		return v.fastTransportRun(raceCtx, remotePK, first, later, hasFastTransportTo)
	})
	// Re-check, since SaveTransport can error on an existing entry while the transport is fine.
	if err == nil || hasFastTransportTo(v.tpM, remotePK) {
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("transport create timed out: %w", err)
	}
	return fmt.Errorf("transport create failed: %w", err)
}

// fastTransportRun races the types to remotePK, and has the peer dial back when none is quick.
// ready says when a transport that the peer made has arrived here.
func (v *Visor) fastTransportRun(ctx context.Context, remotePK cipher.PubKey, first, later []tptypes.Type, ready func(*transport.Manager, cipher.PubKey) bool) error {
	race := fastTransportRace{
		save: func(ctx context.Context, t tptypes.Type) (*transport.ManagedTransport, error) {
			// A peer on mobile data refuses automatic ones.
			return v.tpM.SaveTransport(ctx, remotePK, t, transport.LabelUser)
		},
		drop:       func(tp *transport.ManagedTransport) { v.tpM.DeleteTransport(tp.Entry.ID) },
		laterAfter: fastTransportLaterAfter,
	}
	return directOrDialBack(ctx, peerDialBackAfter, func(ctx context.Context) error {
		return race.run(ctx, first, later)
	}, func(ctx context.Context) error {
		return v.peerDialBack(ctx, remotePK, func() bool { return ready(v.tpM, remotePK) })
	})
}

const (
	// fastTransportWait bounds ensureFastTransport, whose callers have no deadline.
	fastTransportWait = 8 * time.Second
	// fastTransportRaceTimeout bounds a race. Between two phones WebRTC took 7s to open.
	fastTransportRaceTimeout = 25 * time.Second
	// fastTransportLaterAfter is the head start of the first wave.
	fastTransportLaterAfter = time.Second
)

// fastTransportRaces holds the race in progress to each peer. Dials to one peer share it.
type fastTransportRaces struct {
	mu      sync.Mutex
	running map[cipher.PubKey]*fastTransportRunning
}

// fastTransportRunning is one race. err is set before done is closed.
type fastTransportRunning struct {
	done chan struct{}
	err  error
}

// wait joins the race to remotePK, or starts it with run, and waits until it or ctx ends.
func (r *fastTransportRaces) wait(ctx context.Context, remotePK cipher.PubKey, run func(context.Context) error) error {
	r.mu.Lock()
	running := r.running[remotePK]
	if running == nil {
		running = &fastTransportRunning{done: make(chan struct{})}
		if r.running == nil {
			r.running = make(map[cipher.PubKey]*fastTransportRunning)
		}
		r.running[remotePK] = running
		go func() {
			raceCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fastTransportRaceTimeout)
			defer cancel()
			running.err = run(raceCtx)
			r.mu.Lock()
			delete(r.running, remotePK)
			r.mu.Unlock()
			close(running.done)
		}()
	}
	r.mu.Unlock()
	select {
	case <-running.done:
		return running.err
	case <-ctx.Done():
		return fmt.Errorf("no direct transport came up in time: %w", ctx.Err())
	}
}

// fastTransportWaves splits the direct types: stcpr, squicr and sudph cost little to try. The
// others, WebRTC above all, are for peers that those do not reach.
func fastTransportWaves(order []tptypes.Type) (first, later []tptypes.Type) {
	for _, t := range order {
		switch t {
		case tptypes.STCPR, tptypes.QUIC, tptypes.SUDPH:
			first = append(first, t)
		default:
			later = append(later, t)
		}
	}
	return first, later
}

// fastTransportAttempt is one transport type's answer in fastTransportRace.
type fastTransportAttempt struct {
	i   int
	tp  *transport.ManagedTransport
	err error
}

// fastTransportRace dials several types at once and keeps the first transport, since which
// types get through depends on the NAT of both peers.
type fastTransportRace struct {
	save       func(context.Context, tptypes.Type) (*transport.ManagedTransport, error)
	drop       func(*transport.ManagedTransport)
	laterAfter time.Duration
}

// run starts the later types after laterAfter, or once every first one failed. It returns on
// success or the end of ctx, else each type's error.
func (r fastTransportRace) run(ctx context.Context, first, later []tptypes.Type) error {
	attempts := slices.Concat(first, later)
	if len(attempts) == 0 {
		return errors.New("no transport type to try")
	}
	results := make(chan fastTransportAttempt, len(attempts))
	started := 0
	start := func(until int) {
		for ; started < until; started++ {
			go func(i int) {
				tp, err := r.save(ctx, attempts[i])
				results <- fastTransportAttempt{i: i, tp: tp, err: err}
			}(started)
		}
	}
	start(len(first))
	laterTimer := time.NewTimer(r.laterAfter)
	defer laterTimer.Stop()

	errs := make([]error, len(attempts))
	for answered := 0; answered < len(attempts) && ctx.Err() == nil; {
		if answered == started {
			start(len(attempts))
		}
		select {
		case a := <-results:
			if a.err == nil {
				go r.dropLosers(results, started-answered-1, a.tp)
				return nil
			}
			errs[a.i] = a.err
			answered++
		case <-laterTimer.C:
			start(len(attempts))
		case <-ctx.Done():
		}
	}
	err := fmt.Errorf("%s: %w", attempts[0], cmp.Or(errs[0], ctx.Err()))
	for i := 1; i < len(attempts); i++ {
		err = fmt.Errorf("%w; %s: %v", err, attempts[i], cmp.Or(errs[i], ctx.Err()))
	}
	return err
}

// dropLosers deletes the transports the n attempts still running bring up after winner did,
// so the race leaves one transport to the peer.
func (r fastTransportRace) dropLosers(results <-chan fastTransportAttempt, n int, winner *transport.ManagedTransport) {
	for range n {
		if a := <-results; a.err == nil && a.tp != nil && a.tp != winner {
			r.drop(a.tp)
		}
	}
}

// DialTransportRPC returns an RPC client over a VStream. mux must be the VisorRPCPacket
// handler (see Visor.transportRPCMux). The caller closes the client.
func DialTransportRPC(mux *transport.VStreamMux, remotePK cipher.PubKey) (*rpc.Client, error) {
	stream, err := mux.Dial(remotePK, "")
	if err != nil {
		return nil, fmt.Errorf("transport rpc: dial %s: %w", remotePK.String(), err)
	}
	return rpc.NewClient(stream), nil
}
