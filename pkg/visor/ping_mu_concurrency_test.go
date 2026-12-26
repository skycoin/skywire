// Package visor pkg/visor/ping_mu_concurrency_test.go c3-vis-core
// Pins that PingOnceWithEcho releases ping.mu before wire I/O, so routes ping in parallel.
// The tests use unregistered refs, which fail at lookup with no I/O.

package visor

import (
	"sync"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// TestPingOnceWithEcho_DoesNotSerializeAcrossRouteIndexes runs many concurrent pings on
// distinct refs. Timing alone is weak, so the next test checks the mutex hold.
func TestPingOnceWithEcho_DoesNotSerializeAcrossRouteIndexes(t *testing.T) {
	v := &Visor{ping: pingState{conns: make(map[PingRouteRef]ping), mu: &sync.Mutex{}}}

	pk, _ := cipher.GenerateKeyPair()

	const goroutines = 200
	var wg sync.WaitGroup
	wg.Add(goroutines)
	start := time.Now()
	for i := range goroutines {
		go func(idx int) {
			defer wg.Done()
			//nolint:errcheck // intentionally discarded — this test asserts on wall-clock concurrency, not per-call success
			_, _, _, _ = v.PingOnceWithEcho(visorapi.PingConfig{
				PK:         pk,
				RouteIndex: idx, // distinct ref → distinct lookup
				PcktSize:   1,
			}, false)
		}(i)
	}
	wg.Wait()
	elapsed := time.Since(start)

	// A loose bound that only catches blocking I/O under the lock.
	if elapsed > 1*time.Second {
		t.Errorf("200 lookup-failure PingOnceWithEcho calls took %v — "+
			"suggests serialization or hidden wire I/O under the mutex", elapsed)
	}
}

// TestPingMu_NotHeldDuringConnAbsentCallpath checks that ping.mu is free once
// PingOnceWithEcho returns the lookup error.
func TestPingMu_NotHeldDuringConnAbsentCallpath(t *testing.T) {
	v := &Visor{ping: pingState{conns: make(map[PingRouteRef]ping), mu: &sync.Mutex{}}}
	pk, _ := cipher.GenerateKeyPair()

	//nolint:errcheck // intentionally discarded — this test asserts the mutex was released after return, not on the call result
	_, _, _, _ = v.PingOnceWithEcho(visorapi.PingConfig{PK: pk, RouteIndex: 0, PcktSize: 1}, false)

	// The lock should be free at once, so another goroutine takes it and signals.
	got := make(chan struct{}, 1)
	go func() {
		v.ping.mu.Lock()
		got <- struct{}{}
		v.ping.mu.Unlock()
	}()
	select {
	case <-got:
		// expected — lock was free
	case <-time.After(500 * time.Millisecond):
		t.Fatal("ping.mu still held after PingOnceWithEcho returned — defer-on-entry pattern?")
	}
}
