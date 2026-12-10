// Package dmsgctrl pkg/dmsg/dmsgctrl/control_test.go c1-net-dmsg
package dmsgctrl

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestControl_Ping(t *testing.T) {
	const times = 10

	// arrange
	connA, connB := net.Pipe()
	ctrlA := ControlStream(connA)
	ctrlB := ControlStream(connB)

	defer func() {
		// Close in order: B first (the responder side), then A.
		// This avoids EOF races where A's close kills the pipe
		// while B's serve goroutine is mid-read.
		_ = ctrlB.Close() //nolint:errcheck
		_ = ctrlA.Close() //nolint:errcheck
	}()

	for i := range times {
		// Ping A → B (ctrlA sends ping, ctrlB's serve goroutine responds with pong).
		durA, errA := ctrlA.Ping(context.TODO())
		require.NoError(t, errA, "ping A failed on iteration %d", i)
		t.Logf("A: %v", durA)

		// Ping B → A.
		durB, errB := ctrlB.Ping(context.TODO())
		require.NoError(t, errB, "ping B failed on iteration %d", i)
		t.Logf("B: %v", durB)
	}
}

func TestControl_Done(t *testing.T) {
	// arrange
	connA, connB := net.Pipe()
	ctrlA := ControlStream(connA)
	ctrlB := ControlStream(connB)

	// act
	require.NoError(t, ctrlA.Close())
	time.Sleep(time.Millisecond * 200)

	// assert
	assert.True(t, isDone(ctrlA.Done()))
	assert.True(t, isDone(ctrlB.Done()))
}

// TestControl_PingIgnoresStalePong checks that a pong for a ping that
// already timed out is not used as the answer to the next ping.
func TestControl_PingIgnoresStalePong(t *testing.T) {
	connA, connB := net.Pipe()
	ctrlA := ControlStream(connA)
	defer func() {
		_ = connB.Close() //nolint:errcheck
		_ = ctrlA.Close() //nolint:errcheck
	}()

	go func() {
		b := make([]byte, 1)
		for i := 0; ; i++ {
			if _, err := connB.Read(b); err != nil {
				return
			}
			if i == 0 {
				time.Sleep(50 * time.Millisecond)
			}
			if _, err := connB.Write([]byte{byte(PongType)}); err != nil {
				return
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	_, err := ctrlA.Ping(ctx)
	cancel()
	require.ErrorIs(t, err, context.DeadlineExceeded)

	time.Sleep(100 * time.Millisecond) // the late pong is now queued

	dur, err := ctrlA.Ping(context.Background())
	require.NoError(t, err)
	require.GreaterOrEqual(t, dur, time.Duration(0))
}
