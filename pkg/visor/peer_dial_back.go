// Package visor pkg/visor/peer_dial_back.go c3-vis-core
package visor

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

const (
	// peerDialBackAfter is the head start of our own dials.
	peerDialBackAfter = 2 * time.Second
	// peerDialBackTimeout is the limit that AddTransport uses for any timeout above 0.
	peerDialBackTimeout = 20 * time.Second
)

// peerDialBackTypes need only our side to be reachable.
var peerDialBackTypes = []tptypes.Type{tptypes.STCPR, tptypes.QUIC}

// peerDialBack is that of the hypervisor of this visor, if there is one. It returns once ready
// says that the transport is here too.
func (v *Visor) peerDialBack(ctx context.Context, remotePK cipher.PubKey, ready func() bool) error {
	if v.hvInstance == nil {
		return errPeerNotManaged
	}
	if err := v.hvInstance.peerDialBack(ctx, remotePK); err != nil {
		return err
	}
	// The peer can be ready before we have added its transport.
	for ; !ready(); time.Sleep(50 * time.Millisecond) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return nil
}

var errPeerNotManaged = errors.New("this hypervisor does not manage the visor")

// peerDialBack asks a visor that this hypervisor manages for a transport to us. A phone on
// mobile data can dial out, but nobody can dial it.
func (hv *Hypervisor) peerDialBack(ctx context.Context, remotePK cipher.PubKey) error {
	conn, managed := hv.visorConn(remotePK)
	if !managed || conn.API == nil {
		return errPeerNotManaged
	}
	return peerDialBackRace(ctx, conn.API, hv.c.PK)
}

// peerDialBackRace lets peer try each type to ownPK, keeps the first transport and has the
// peer remove a second one.
func peerDialBackRace(ctx context.Context, peer visorapi.API, ownPK cipher.PubKey) error {
	type answer struct {
		id  uuid.UUID
		err error
	}
	answers := make(chan answer, len(peerDialBackTypes))
	for _, t := range peerDialBackTypes {
		go func() {
			tp, err := peer.AddTransport(ownPK, string(t), peerDialBackTimeout, string(transport.LabelUser), false, false)
			if err != nil {
				answers <- answer{err: fmt.Errorf("%s: %w", t, err)}
				return
			}
			answers <- answer{id: tp.ID}
		}()
	}
	var failed error
	for left := len(peerDialBackTypes) - 1; left >= 0; left-- {
		select {
		case a := <-answers:
			if a.err != nil {
				failed = errors.Join(failed, a.err)
				continue
			}
			go func() {
				for range left {
					if second := <-answers; second.err == nil && second.id != a.id {
						_ = peer.RemoveTransport(second.id) //nolint:errcheck
					}
				}
			}()
			return nil
		case <-ctx.Done():
			return errors.Join(failed, ctx.Err())
		}
	}
	return failed
}

// directOrDialBack runs direct, and dialBack too once direct failed or took longer than after.
// The first success ends it.
func directOrDialBack(ctx context.Context, after time.Duration, direct, dialBack func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	directDone, backDone := make(chan error, 1), make(chan error, 1)
	go func() { directDone <- direct(ctx) }()
	headStart := time.NewTimer(after)
	defer headStart.Stop()

	var directErr error
	select {
	case directErr = <-directDone:
		if directErr == nil {
			return nil
		}
		directDone = nil
	case <-headStart.C:
	}
	go func() { backDone <- dialBack(ctx) }()
	var backErr error
	for directDone != nil || backDone != nil {
		select {
		case directErr = <-directDone:
			if directErr == nil {
				return nil
			}
			directDone = nil
		case backErr = <-backDone:
			if backErr == nil {
				return nil
			}
			backDone = nil
		}
	}
	if errors.Is(backErr, errPeerNotManaged) {
		return directErr
	}
	return fmt.Errorf("%w; the peer dialed back: %w", directErr, backErr)
}
