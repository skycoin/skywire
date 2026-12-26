package router

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
)

// TestHandleDataPacket_NoSendOnClosedReadCh drives handleDataPacket concurrently with a
// remote-initiated close and requires no send-on-closed-channel panic.
func TestHandleDataPacket_NoSendOnClosedReadCh(t *testing.T) {
	l := logging.NewMasterLogger()
	rt := routing.NewTable(l.PackageLogger("rgt"))

	pk1, _ := cipher.GenerateKeyPair()
	pk2, _ := cipher.GenerateKeyPair()
	desc := routing.NewRouteDescriptor(pk1, pk2, 1, 2)

	rg := NewRouteGroup(DefaultRouteGroupConfig(), rt, desc, l)

	// A real reverse rule lets handleDataPacket look something up. Nothing is added to rg.legs,
	// so broadcastClosePackets is a no-op and no live transport is needed.
	pkt, err := routing.MakeDataPacket(routing.RouteID(1), []byte("test-payload"))
	require.NoError(t, err)

	// Push packets while close() runs. The loop is large enough to hit the race under -race.
	const N = 200
	var sentOK, recovered atomic.Int32

	var wg sync.WaitGroup
	for range N {
		wg.Go(func() {
			defer func() {
				// Recover here so a panic fails the test instead of killing the test binary.
				if r := recover(); r != nil {
					recovered.Add(1)
				}
			}()
			if err := rg.handleDataPacket(pkt); err == nil {
				sentOK.Add(1)
			}
		})
	}

	// rg.close does not mark this side as close initiator, which is the remote-initiated path.
	time.Sleep(10 * time.Millisecond) // let some senders enter the select
	closeDone := make(chan error, 1)
	go func() {
		closeDone <- rg.close(routing.CloseRequested)
	}()

	wg.Wait()
	require.Eventually(t, func() bool {
		select {
		case <-closeDone: //nolint:errcheck
			return true
		default:
			return false
		}
	}, 5*time.Second, 50*time.Millisecond)

	// ErrClosedPipe or success are both fine. A nonzero count means a panic got past
	// handleDataPacket's own recover.
	require.Zero(t, recovered.Load(),
		"handleDataPacket panicked %d/%d times — fix incomplete",
		recovered.Load(), N)

	t.Logf("ok: %d/%d sends succeeded, %d goroutines recovered at test level",
		sentOK.Load(), N, recovered.Load())
}
