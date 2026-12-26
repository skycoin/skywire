package transport

import (
	"testing"

	"github.com/google/uuid"
)

// TestPingSlotSpreadsTransports checks that transports spread evenly over slots and keep the
// same slot.
func TestPingSlotSpreadsTransports(t *testing.T) {
	const n, slots = 400, 20
	counts := make([]int, slots)
	for range n {
		id := uuid.New()
		s := pingSlot(id, slots)
		if s != pingSlot(id, slots) {
			t.Fatal("a transport's slot changed between calls")
		}
		counts[s]++
	}
	for s, c := range counts {
		if c == 0 || c > 3*n/slots {
			t.Errorf("slot %d holds %d of %d transports, want about %d", s, c, n, n/slots)
		}
	}
}
