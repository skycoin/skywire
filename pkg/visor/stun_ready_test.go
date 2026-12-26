// Package visor pkg/visor/stun_ready_test.go c3-vis-core
package visor

import "testing"

// TestIsStunReadyRequiresAClient: a browser closes stun.ready with a nil client, so "ready"
// must mean readable or Overview panics on it.
func TestIsStunReadyRequiresAClient(t *testing.T) {
	v := &Visor{}
	v.stun.ready = make(chan struct{})

	if v.isStunReady() {
		t.Error("reported ready before the channel closed")
	}

	// The browser's shape: closed, but nothing was ever probed.
	close(v.stun.ready)
	if v.isStunReady() {
		t.Fatal("reported ready with a nil stun client — Overview dereferences " +
			"v.stun.client the moment this is true, and panics")
	}
}
