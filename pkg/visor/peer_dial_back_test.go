// Package visor pkg/visor/peer_dial_back_test.go c3-vis-core
package visor

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// peerDialBackFake is a managed visor. A type without an entry in after fails.
type peerDialBackFake struct {
	visorapi.API
	after map[tptypes.Type]time.Duration

	mu      sync.Mutex
	made    map[tptypes.Type]uuid.UUID
	removed []uuid.UUID
}

func (p *peerDialBackFake) AddTransport(_ cipher.PubKey, tpType string, _ time.Duration, label string, _ bool, _ bool) (*visorapi.TransportSummary, error) {
	after, works := p.after[tptypes.Type(tpType)]
	if !works || label != string(transport.LabelUser) {
		return nil, errors.New("refused")
	}
	time.Sleep(after)
	p.mu.Lock()
	defer p.mu.Unlock()
	id := uuid.New()
	p.made[tptypes.Type(tpType)] = id
	return &visorapi.TransportSummary{ID: id}, nil
}

func (p *peerDialBackFake) RemoveTransport(id uuid.UUID) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.removed = append(p.removed, id)
	return nil
}

func TestPeerDialBackRace(t *testing.T) {
	own, _ := cipher.GenerateKeyPair()
	for name, test := range map[string]struct {
		after   map[tptypes.Type]time.Duration
		removed tptypes.Type
		fails   bool
	}{
		"one type":  {after: map[tptypes.Type]time.Duration{tptypes.QUIC: time.Second}},
		"two types": {after: map[tptypes.Type]time.Duration{tptypes.QUIC: time.Second, tptypes.STCPR: 2 * time.Second}, removed: tptypes.STCPR},
		"none":      {fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				peer := &peerDialBackFake{after: test.after, made: map[tptypes.Type]uuid.UUID{}}
				err := peerDialBackRace(t.Context(), peer, own)
				require.Equal(t, test.fails, err != nil, err)
				time.Sleep(5 * time.Second)
				synctest.Wait()
				if test.removed == "" {
					require.Empty(t, peer.removed)
					return
				}
				require.Equal(t, []uuid.UUID{peer.made[test.removed]}, peer.removed)
			})
		})
	}
}

func TestDirectOrDialBack(t *testing.T) {
	answer := func(after time.Duration, err error, calls *int) func(context.Context) error {
		return func(ctx context.Context) error {
			*calls++
			select {
			case <-time.After(after):
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	failed := errors.New("no way in")
	for name, test := range map[string]struct {
		direct, back       time.Duration
		directErr, backErr error
		asked              int
		took               time.Duration
		fails              error
	}{
		"direct is fast":        {direct: time.Second, took: time.Second},
		"direct hangs":          {direct: time.Hour, back: time.Second, asked: 1, took: 3 * time.Second},
		"direct fails early":    {direct: time.Second, directErr: failed, back: time.Second, asked: 1, took: 2 * time.Second},
		"direct wins later":     {direct: 4 * time.Second, back: time.Hour, asked: 1, took: 4 * time.Second},
		"peer is not managed":   {direct: 4 * time.Second, directErr: failed, backErr: errPeerNotManaged, asked: 1, took: 4 * time.Second, fails: failed},
		"nobody reaches nobody": {direct: time.Second, directErr: failed, back: time.Second, backErr: errors.New("refused"), asked: 1, took: 2 * time.Second, fails: failed},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start, direct, asked := time.Now(), 0, 0
				err := directOrDialBack(t.Context(), peerDialBackAfter, answer(test.direct, test.directErr, &direct), answer(test.back, test.backErr, &asked))
				require.ErrorIs(t, err, test.fails)
				require.Equal(t, test.took, time.Since(start))
				synctest.Wait() // the losing side has returned
				require.Equal(t, test.asked, asked)
				if errors.Is(test.backErr, errPeerNotManaged) {
					require.Equal(t, failed, err)
				}
			})
		})
	}
}
