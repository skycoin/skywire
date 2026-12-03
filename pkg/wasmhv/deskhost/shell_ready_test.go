package deskhost

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestWaitPromptWaitsForThePrompt(t *testing.T) {
	var drawn atomic.Bool
	go func() { time.Sleep(30 * time.Millisecond); drawn.Store(true) }()
	if !waitPrompt(drawn.Load, time.Millisecond, 5*time.Second) {
		t.Fatal("gave up although the prompt was drawn")
	}
	if !drawn.Load() {
		t.Fatal("returned before the prompt was drawn")
	}
}

func TestWaitPromptGivesUp(t *testing.T) {
	if waitPrompt(func() bool { return false }, time.Millisecond, 20*time.Millisecond) {
		t.Fatal("reported a prompt that never came")
	}
}
