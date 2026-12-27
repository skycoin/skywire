// Package xfer pkg/skychat/xfer/accessors_test.go c3-app-chat
//
// AddListener adds listeners that appear after Serve starts, such as skynet. A nil one is
// a no-op.
package xfer

import (
	"context"
	"testing"
	"time"
)

func TestAddListener_LateBinding(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	m := NewManager(Config{})

	m.AddListener(ctx, nil) // must not panic or register anything
	m.mu.Lock()
	n := len(m.serving)
	m.mu.Unlock()
	if n != 0 {
		t.Errorf("a nil listener registered %d entries, want 0", n)
	}

	lis := newMemListener()
	m.AddListener(ctx, lis)
	m.mu.Lock()
	n = len(m.serving)
	m.mu.Unlock()
	if n != 1 {
		t.Errorf("serving = %d after AddListener, want 1", n)
	}

	// Canceling unwinds the accept loop it spawned.
	cancel()
	_ = lis.Close() //nolint:errcheck
	time.Sleep(50 * time.Millisecond)
}
