//go:build !tinygo

package logging

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRingBuffer_RetainsRecentAndBounds(t *testing.T) {
	rb := NewRingBuffer(16)

	// Recent content is retained verbatim while under capacity.
	if _, err := rb.Write([]byte("hello\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := string(rb.Bytes()); got != "hello\n" {
		t.Fatalf("got %q, want %q", got, "hello\n")
	}

	// Past capacity, oldest bytes are dropped (trimmed to a line boundary) and
	// the buffer never exceeds its cap.
	for range 20 {
		_, _ = rb.Write([]byte("xxxxx\n")) //nolint:errcheck // 6 bytes each, far over cap
	}
	got := rb.Bytes()
	if len(got) > 16 {
		t.Fatalf("buffer exceeded cap: %d > 16", len(got))
	}
	if strings.Contains(string(got), "hello") {
		t.Fatalf("expected oldest content dropped, got %q", got)
	}
	if !strings.Contains(string(got), "xxxxx") {
		t.Fatalf("expected recent content retained, got %q", got)
	}

	// Bytes returns a copy — mutating it must not affect the buffer.
	cp := rb.Bytes()
	if len(cp) > 0 {
		cp[0] = '!'
	}
	if string(rb.Bytes()) == string(cp) && len(cp) > 0 {
		t.Fatal("Bytes() did not return a copy")
	}
}

func TestRingBufferHookedUntilItsContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	rb := RingBufferHooked(ctx, "")
	MustGetLogger("ring").Info("first")
	if !strings.Contains(string(rb.Bytes()), "first") {
		t.Fatal("the line is missing")
	}
	cancel()
	hooks := func() (n int) {
		log.mu.Lock()
		defer log.mu.Unlock()
		for _, h := range log.Hooks[InfoLevel] {
			if w, ok := h.(*WriteHook); ok && w.w == rb {
				n++
			}
		}
		return n
	}
	for deadline := time.Now().Add(5 * time.Second); hooks() != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the hook stayed")
		}
	}
}
