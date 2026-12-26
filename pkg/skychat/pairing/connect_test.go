// Package pairing pkg/skychat/pairing/connect_test.go c3-app-chat
package pairing

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// tries counts the calls of a connect that fails until fails is used up.
func tries(fails int) (func(context.Context) error, chan int) {
	n, ch := 0, make(chan int, 100)
	return func(context.Context) error {
		n++
		ch <- n
		if n <= fails {
			return errors.New("the peer has not accepted yet")
		}
		return nil
	}, ch
}

func waitTry(t *testing.T, ch chan int, want int) {
	t.Helper()
	select {
	case n := <-ch:
		require.Equal(t, want, n)
	case <-time.After(5 * time.Second):
		t.Fatalf("no try %d", want)
	}
}

func TestConnectLoopTriesAgainUntilItConnects(t *testing.T) {
	var l connectLoop
	connect, ch := tries(2)
	l.start(connect, time.Millisecond, time.Millisecond)
	for i := 1; i <= 3; i++ {
		waitTry(t, ch, i)
	}
	require.Eventually(t, func() bool { l.mu.Lock(); defer l.mu.Unlock(); return l.done == nil }, 5*time.Second, time.Millisecond)
	// Asking again after a success connects again.
	l.start(connect, time.Millisecond, time.Millisecond)
	waitTry(t, ch, 4)
	l.stop()
}

func TestConnectLoopStartEndsTheWait(t *testing.T) {
	var l connectLoop
	connect, ch := tries(1)
	l.start(connect, time.Hour, time.Hour)
	waitTry(t, ch, 1)
	l.start(connect, time.Hour, time.Hour)
	waitTry(t, ch, 2)
	l.stop()
}

func TestConnectLoopStop(t *testing.T) {
	var l connectLoop
	entered := make(chan struct{})
	l.start(func(ctx context.Context) error {
		close(entered)
		<-ctx.Done()
		return ctx.Err()
	}, time.Hour, time.Hour)
	<-entered
	l.stop()
	l.start(func(context.Context) error { t.Error("connected after stop"); return nil }, time.Hour, time.Hour)
}
