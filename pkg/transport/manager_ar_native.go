// Package transport pkg/transport/manager_ar_native.go c2-net-transport
package transport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/transport/network"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// ARClient returns the address resolver client. arClient is `any` to keep addrresolver and
// net/http out of the TinyGo graph.
func (tm *Manager) ARClient() addrresolver.APIClient {
	c, _ := tm.arClient.(addrresolver.APIClient)
	return c
}

// ErrNotLocal is EnsureLocalTransport's answer for a peer that is not on this
// visor's local network.
var ErrNotLocal = errors.New("peer is not on the local network")

// Bounds on EnsureLocalTransport, so an unreachable peer costs a sender little before it uses
// its usual network.
const (
	localResolveTimeout = 5 * time.Second
	localDialTimeout    = 8 * time.Second
)

// How long a failed peer gets ErrNotLocal without retrying. One behind the same public IP
// that did not answer costs a dial timeout, so it waits longer.
const (
	notLocalBackoff    = time.Minute
	unreachableBackoff = 10 * time.Minute
)

// EnsureLocalTransport makes a non-dmsg transport to a peer on our LAN (same public IP or
// subnet). Otherwise it returns ErrNotLocal and creates nothing.
func (tm *Manager) EnsureLocalTransport(ctx context.Context, remote cipher.PubKey) error {
	if tm.hasDirectTransport(remote) {
		return nil
	}
	return tm.AddLocalTransport(ctx, remote)
}

// AddLocalTransport is EnsureLocalTransport for a peer that already has a direct transport,
// such as a sudph one, which is slower than a connection on the LAN.
func (tm *Manager) AddLocalTransport(ctx context.Context, remote cipher.PubKey) error {
	if until, ok := tm.localMiss.Load(remote); ok && time.Now().Before(until.(time.Time)) { //nolint:forcetypeassert
		return ErrNotLocal
	}
	backoff, err := tm.makeLocalTransport(ctx, remote)
	switch {
	case err == nil:
		tm.localMiss.Delete(remote)
	case ctx.Err() == nil:
		tm.localMiss.Range(func(peer, until any) bool {
			if time.Now().After(until.(time.Time)) { //nolint:forcetypeassert
				tm.localMiss.Delete(peer)
			}
			return true
		})
		tm.localMiss.Store(remote, time.Now().Add(backoff))
	}
	return err
}

// makeLocalTransport makes the transport, or says how long to leave remote be.
func (tm *Manager) makeLocalTransport(ctx context.Context, remote cipher.PubKey) (time.Duration, error) {
	ar := tm.ARClient()
	if ar == nil {
		return notLocalBackoff, ErrNotLocal
	}
	rctx, cancel := context.WithTimeout(ctx, localResolveTimeout)
	data, err := ar.Resolve(rctx, string(types.STCPR), remote)
	cancel()
	if err != nil {
		return notLocalBackoff, fmt.Errorf("%w: %w", ErrNotLocal, err)
	}
	if !data.Local && !sameIP(data.RemoteAddr, ar.LocalPublicIP()) &&
		len(netutil.OnNetworks(data.Addresses, localNetworks())) == 0 {
		return notLocalBackoff, ErrNotLocal
	}
	t := types.STCPR
	if !tm.KnownNetwork(t) {
		t = types.QUIC
	}
	if !tm.KnownNetwork(t) {
		return notLocalBackoff, ErrNotLocal
	}
	dctx, cancel := context.WithTimeout(ctx, localDialTimeout)
	_, err = tm.SaveTransport(network.WithSameLAN(dctx), remote, t, LabelAutomatic)
	cancel()
	if err != nil {
		return unreachableBackoff, fmt.Errorf("%s: %w", t, err)
	}
	return 0, nil
}

// localNetworks is netutil.LocalNetworks, replaced in tests.
var localNetworks = netutil.LocalNetworks

// hasDirectTransport reports whether a live transport other than dmsg reaches
// remote, which is what VStreamMux.Dial rides.
func (tm *Manager) hasDirectTransport(remote cipher.PubKey) bool {
	found := false
	tm.WalkTransports(func(tp *ManagedTransport) bool {
		found = tp.Remote() == remote && !tp.Closed() && tp.Type() != types.DMSG
		return !found
	})
	return found
}

// sameIP reports whether addr, with or without a port, is the IP ip.
func sameIP(addr, ip string) bool {
	if host, _, err := net.SplitHostPort(addr); err == nil {
		addr = host
	}
	return ip != "" && addr == ip
}
