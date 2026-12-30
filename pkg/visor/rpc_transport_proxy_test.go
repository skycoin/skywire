// Package visor pkg/visor/rpc_transport_proxy_test.go c3-vis-core
package visor

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

// fastTransportFake answers each type after its delay. A type without an
// answer hangs until the race ends.
type fastTransportFake struct {
	answers map[tptypes.Type]fastTransportFakeAnswer

	mu      sync.Mutex
	tried   []tptypes.Type
	dropped []*transport.ManagedTransport
}

type fastTransportFakeAnswer struct {
	after time.Duration
	tp    *transport.ManagedTransport
	err   error
}

func (f *fastTransportFake) race() fastTransportRace {
	return fastTransportRace{
		save: func(ctx context.Context, t tptypes.Type) (*transport.ManagedTransport, error) {
			f.mu.Lock()
			f.tried = append(f.tried, t)
			f.mu.Unlock()
			a, ok := f.answers[t]
			if !ok {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			time.Sleep(a.after)
			return a.tp, a.err
		},
		drop: func(tp *transport.ManagedTransport) {
			f.mu.Lock()
			f.dropped = append(f.dropped, tp)
			f.mu.Unlock()
		},
		laterAfter: fastTransportLaterAfter,
	}
}

var (
	fastFirst = []tptypes.Type{tptypes.STCPR, tptypes.QUIC, tptypes.SUDPH}
	fastLater = []tptypes.Type{tptypes.WEBRTC}
)

func TestFastTransportWaves(t *testing.T) {
	first, later := fastTransportWaves([]tptypes.Type{tptypes.STCPR, tptypes.QUIC, tptypes.SUDPH, tptypes.WEBRTC})
	require.Equal(t, fastFirst, first)
	require.Equal(t, fastLater, later)
}

// Two phones that reach each other over squicr or webrtc only got a DMSG server.
func TestFastTransportRaceSquicrOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fastTransportFake{answers: map[tptypes.Type]fastTransportFakeAnswer{
			tptypes.QUIC: {after: 100 * time.Millisecond, tp: new(transport.ManagedTransport)},
		}}
		require.NoError(t, f.race().run(t.Context(), fastFirst, fastLater))
		synctest.Wait()
		require.ElementsMatch(t, fastFirst, f.tried, "webrtc is not tried when squicr answers in time")
	})
}

func TestFastTransportRaceLaterTypes(t *testing.T) {
	webrtc := fastTransportFakeAnswer{after: 1500 * time.Millisecond, tp: new(transport.ManagedTransport)}
	synctest.Test(t, func(t *testing.T) {
		f := &fastTransportFake{answers: map[tptypes.Type]fastTransportFakeAnswer{tptypes.WEBRTC: webrtc}}
		start := time.Now()
		require.NoError(t, f.race().run(t.Context(), fastFirst, fastLater))
		require.Equal(t, fastTransportLaterAfter+webrtc.after, time.Since(start))
	})
	synctest.Test(t, func(t *testing.T) {
		refused := fastTransportFakeAnswer{err: errors.New("refused")}
		f := &fastTransportFake{answers: map[tptypes.Type]fastTransportFakeAnswer{
			tptypes.STCPR: refused, tptypes.QUIC: refused, tptypes.SUDPH: refused, tptypes.WEBRTC: webrtc,
		}}
		start := time.Now()
		require.NoError(t, f.race().run(t.Context(), fastFirst, fastLater))
		require.Equal(t, webrtc.after, time.Since(start), "no wait once the first types failed")
	})
	synctest.Test(t, func(t *testing.T) {
		f := &fastTransportFake{answers: map[tptypes.Type]fastTransportFakeAnswer{tptypes.WEBRTC: webrtc}}
		start := time.Now()
		require.NoError(t, f.race().run(t.Context(), nil, fastLater), "a browser visor has none of the first types")
		require.Equal(t, webrtc.after, time.Since(start))
	})
}

func TestFastTransportRaceDropsLosers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		winner, loser := new(transport.ManagedTransport), new(transport.ManagedTransport)
		f := &fastTransportFake{answers: map[tptypes.Type]fastTransportFakeAnswer{
			tptypes.QUIC:  {after: 100 * time.Millisecond, tp: winner},
			tptypes.SUDPH: {after: 300 * time.Millisecond, tp: loser},
		}}
		require.NoError(t, f.race().run(t.Context(), fastFirst, fastLater))
		time.Sleep(time.Second)
		synctest.Wait()
		f.mu.Lock()
		defer f.mu.Unlock()
		require.Len(t, f.dropped, 1)
		require.Same(t, loser, f.dropped[0])
	})
}

func TestFastTransportRaceErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fastTransportFake{answers: map[tptypes.Type]fastTransportFakeAnswer{
			tptypes.STCPR: {err: errors.New("refused")},
		}}
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		err := f.race().run(ctx, fastFirst, fastLater)
		require.ErrorContains(t, err, "stcpr: refused")
		require.ErrorContains(t, err, "webrtc: context deadline exceeded")
		synctest.Wait()
		require.ElementsMatch(t, append(fastFirst[:3:3], fastLater...), f.tried)
	})
}

// WebRTC between two phones needs longer than the Files page waits. The race must
// go on, serve a second dial, and end.
func TestFastTransportRacesOutliveDial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pk, _ := cipher.GenerateKeyPair()
		var races fastTransportRaces
		runs := 0
		run := func(ctx context.Context) error {
			runs++
			select {
			case <-time.After(7 * time.Second):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		dial := func(wait time.Duration) error {
			ctx, cancel := context.WithTimeout(t.Context(), wait)
			defer cancel()
			return races.wait(ctx, pk, run)
		}
		require.ErrorIs(t, dial(4*time.Second), context.DeadlineExceeded)
		require.NoError(t, dial(4*time.Second), "the second dial gets the result of the first race")
		require.Equal(t, 1, runs)
		require.Empty(t, races.running)
	})
}
