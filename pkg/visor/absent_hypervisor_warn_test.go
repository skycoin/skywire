// Package visor pkg/visor/absent_hypervisor_warn_test.go c3-vis-core
package visor

import "testing"

// TestAbsentWarnAfterIsPastTheBackoffCeiling checks that the absent hypervisor notice comes
// after minutes of absence, so a reload is not noise and stale keys still show.
func TestAbsentWarnAfterIsPastTheBackoffCeiling(t *testing.T) {
	if absentDialBackoff(absentWarnAfter) != rpcAbsentMaxBackoff {
		t.Errorf("by attempt %d the backoff is %v, not the %v ceiling — the notice "+
			"can fire while a peer is still plausibly returning",
			absentWarnAfter, absentDialBackoff(absentWarnAfter), rpcAbsentMaxBackoff)
	}
	// And it must not be so late that the operator never sees it. Ten attempts
	// at a 1-minute ceiling is a few minutes; a hundred would be over an hour.
	if absentWarnAfter > 30 {
		t.Errorf("absentWarnAfter = %d is too late to be an operator signal", absentWarnAfter)
	}
}
