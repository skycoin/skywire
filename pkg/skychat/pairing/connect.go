// Package pairing pkg/skychat/pairing/connect.go c3-app-chat
package pairing

import (
	"context"
	"sync"
	"time"
)

const (
	// connectTimeout bounds one try to reach the peer.
	connectTimeout = 15 * time.Second
	// connectRetryMin and connectRetryMax bound the wait between two tries.
	connectRetryMin = 5 * time.Second
	connectRetryMax = 5 * time.Minute
)

// connectLoop is a pair's background connecting. The zero value is ready.
type connectLoop struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	again  chan struct{}
	done   chan struct{}
	closed bool
}

// ConnectStart connects to the peer in the background and tries again until
// it succeeds or the pair closes. A call during a wait ends the wait.
func (p *Pair) ConnectStart() {
	p.connect.start(p.Connect, connectRetryMin, connectRetryMax)
}

func (l *connectLoop) start(connect func(context.Context) error, retryMin, retryMax time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	if l.done != nil {
		select {
		case l.again <- struct{}{}:
		default:
		}
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	l.cancel, l.again, l.done = cancel, make(chan struct{}, 1), make(chan struct{})
	go l.run(ctx, connect, retryMin, retryMax)
}

func (l *connectLoop) run(ctx context.Context, connect func(context.Context) error, wait, retryMax time.Duration) {
	defer close(l.done)
	for {
		tctx, cancel := context.WithTimeout(ctx, connectTimeout)
		err := connect(tctx)
		cancel()
		if ctx.Err() != nil || (err == nil && l.finish()) {
			return
		}
		if err == nil {
			continue
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-l.again:
			t.Stop()
		case <-t.C:
			wait = min(2*wait, retryMax)
		}
	}
}

// finish ends the loop after a success, unless another try was asked for.
func (l *connectLoop) finish() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	select {
	case <-l.again:
		return false
	default:
	}
	if !l.closed {
		l.cancel()
		l.done = nil
	}
	return true
}

// stop ends the loop for good and waits for a try in progress.
func (l *connectLoop) stop() {
	l.mu.Lock()
	l.closed = true
	done := l.done
	if done != nil {
		l.cancel()
	}
	l.mu.Unlock()
	if done != nil {
		<-done
	}
}
