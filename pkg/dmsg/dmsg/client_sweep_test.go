package dmsg

import (
	"context"
	"testing"
)

// TestServerSweepIsOptIn checks a plain context never sweeps, or a dead PK would cause a
// handshake storm.
func TestServerSweepIsOptIn(t *testing.T) {
	if serverSweepEnabled(context.Background()) {
		t.Fatal("a plain context must not enable the server sweep")
	}
}

// TestWithServerSweepEnables checks the opt-in survives wrapping with WithTimeout.
func TestWithServerSweepEnables(t *testing.T) {
	ctx := WithServerSweep(context.Background())
	if !serverSweepEnabled(ctx) {
		t.Fatal("WithServerSweep must enable the sweep")
	}

	wrapped, cancel := context.WithCancel(ctx)
	defer cancel()
	if !serverSweepEnabled(wrapped) {
		t.Error("the sweep opt-in must survive context wrapping")
	}
}

// TestServerSweepKeyIsTyped checks that a string key with the same text cannot set the
// sweep.
func TestServerSweepKeyIsTyped(t *testing.T) {
	ctx := context.WithValue(context.Background(), "serverSweep", true) //nolint:staticcheck,revive // deliberately the wrong key shape
	if serverSweepEnabled(ctx) {
		t.Error("a string-keyed value must not enable the sweep")
	}
}
