// Package visor pkg/visor/group_stream_send_count_test.go c3-vis-core
// Tests for the visor-wide stream_send_count counter (#2665), which operators compare as
// DeliverCount − SubDropCount ≈ StreamSendCount.

package visor

import (
	"sync"
	"testing"
)

func TestVisor_GroupStreamSendCount_DefaultsZero(t *testing.T) {
	// A fresh visor's counter starts at zero.
	v := &Visor{}
	if got := v.groupStreamSendCount(); got != 0 {
		t.Errorf("fresh visor: groupStreamSendCount = %d, want 0", got)
	}
}

func TestVisor_GroupStreamSendCount_IncrementsViaAdapter(t *testing.T) {
	// The rpcgrpc handler bumps the counter through visorPingAdapter, so test that path.
	v := &Visor{}
	a := &visorPingAdapter{v: v}

	for range 13 {
		a.IncGroupStreamSend()
	}
	if got := v.groupStreamSendCount(); got != 13 {
		t.Errorf("after 13 adapter calls: groupStreamSendCount = %d, want 13", got)
	}
}

func TestVisor_GroupStreamSendCount_IsAtomicUnderConcurrency(t *testing.T) {
	// Both PingServer instances share one adapter, so a non-atomic counter would lose
	// increments. Run 16 goroutines of 1000 bumps each.
	v := &Visor{}
	a := &visorPingAdapter{v: v}

	const goroutines = 16
	const perG = 1000

	var wg sync.WaitGroup
	wg.Add(goroutines)
	for range goroutines {
		go func() {
			defer wg.Done()
			for range perG {
				a.IncGroupStreamSend()
			}
		}()
	}
	wg.Wait()

	want := uint64(goroutines * perG)
	if got := v.groupStreamSendCount(); got != want {
		t.Errorf("after %d concurrent bumps: got %d, want %d", want, got, want)
	}
}

func TestVisor_GroupStreamSendCount_AccessorAndFieldAgree(t *testing.T) {
	// GroupInfo.StreamSendCount must be the raw counter, not a derived value.
	v := &Visor{}
	v.groupStreamSendCounter.Store(42)
	if got := v.groupStreamSendCount(); got != 42 {
		t.Errorf("accessor returned %d, want raw counter value 42", got)
	}
}
