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
	"strings"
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

// ensureFastTransport makes a stcpr or sudph transport if none exists, within 8s. dmsg is
// excluded since VStreamMux cannot use it.
func (v *Visor) ensureFastTransport(remotePK cipher.PubKey) error {
	return v.ensureFastTransportCtx(context.Background(), remotePK)
}

// ensureDirectTransport is ensureFastTransport for a waiting skynet dial. It tries the LAN
// address first, asks AR uncached and ends with ctx.
func (v *Visor) ensureDirectTransport(ctx context.Context, remotePK cipher.PubKey) error {
	if v.tpM == nil {
		return errors.New("transport manager not available yet")
	}
	ctx = addrresolver.AskResolver(ctx)
	err := v.tpM.EnsureLocalTransport(ctx, remotePK)
	if err == nil || !errors.Is(err, transport.ErrNotLocal) {
		return err
	}
	return v.ensureFastTransportCtx(ctx, remotePK)
}

func (v *Visor) ensureFastTransportCtx(parent context.Context, remotePK cipher.PubKey) error {
	if v.tpM == nil {
		return errors.New("transport manager not available yet")
	}
	if hasFastTransportTo(v.tpM, remotePK) {
		return nil
	}

	localSTCPR := v.tpM.KnownNetwork(tptypes.STCPR)
	localSUDPH := v.tpM.KnownNetwork(tptypes.SUDPH)
	if !localSTCPR && !localSUDPH {
		return fmt.Errorf("local visor has neither stcpr nor sudph available")
	}

	var attempts []tptypes.Type
	if localSTCPR {
		attempts = append(attempts, tptypes.STCPR)
	}
	if localSUDPH {
		attempts = append(attempts, tptypes.SUDPH)
	}
	raceErr := v.fastTransportRace(parent, remotePK, attempts)
	if raceErr == nil {
		return nil
	}
	// Re-check, since SaveTransport can error on an existing entry while the transport is fine.
	if hasFastTransportTo(v.tpM, remotePK) {
		return nil
	}
	if strings.Contains(raceErr.Error(), "context") {
		return fmt.Errorf("transport create timed out: %w", raceErr)
	}
	return fmt.Errorf("transport create failed: %w", raceErr)
}

// fastTransportAttemptTimeout bounds the race of all transport types.
const fastTransportAttemptTimeout = 8 * time.Second

// fastTransportAttempt is one transport type's answer in fastTransportRace.
type fastTransportAttempt struct {
	i   int
	tp  *transport.ManagedTransport
	err error
}

// fastTransportRace dials all types at once and keeps the first, since NATed peers never
// answer stcpr. It returns on success or parent's end, else each type's error.
func (v *Visor) fastTransportRace(parent context.Context, remotePK cipher.PubKey, attempts []tptypes.Type) error {
	if len(attempts) == 0 {
		return errors.New("no transport type to try")
	}
	ctx, cancel := context.WithTimeout(parent, fastTransportAttemptTimeout)
	defer cancel()
	results := make(chan fastTransportAttempt, len(attempts))
	for i, t := range attempts {
		go func() {
			tp, err := v.tpM.SaveTransport(ctx, remotePK, t, transport.LabelAutomatic)
			results <- fastTransportAttempt{i: i, tp: tp, err: err}
		}()
	}
	errs := make([]error, len(attempts))
	for left := len(attempts); left > 0; left-- {
		select {
		case r := <-results:
			if r.err == nil {
				go v.fastTransportRaceDrop(results, left-1, r.tp)
				return nil
			}
			errs[r.i] = r.err
		case <-ctx.Done():
			left = 0
		}
	}
	err := fmt.Errorf("%s: %w", attempts[0], cmp.Or(errs[0], ctx.Err()))
	for i := 1; i < len(attempts); i++ {
		err = fmt.Errorf("%w; %s: %v", err, attempts[i], cmp.Or(errs[i], ctx.Err()))
	}
	return err
}

// fastTransportRaceDrop deletes the transports the n attempts still running
// bring up after winner did, so the race leaves one transport to the peer.
func (v *Visor) fastTransportRaceDrop(results <-chan fastTransportAttempt, n int, winner *transport.ManagedTransport) {
	for range n {
		if r := <-results; r.err == nil && r.tp != nil && r.tp != winner {
			v.tpM.DeleteTransport(r.tp.Entry.ID)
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
