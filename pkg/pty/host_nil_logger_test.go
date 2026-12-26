// Package pty pkg/pty/host_nil_logger_test.go c3-vis-pty
package pty

import (
	"context"
	"net"
	"net/url"
	"testing"
	"time"

	rpc "github.com/0magnet/gobrpc"

	"github.com/skycoin/skywire/pkg/cipher"
)

// TestHostLog_NilDmsgClient checks that log() works on NewHost(nil, wl), as `cli pty host`
// builds it.
func TestHostLog_NilDmsgClient(t *testing.T) {
	h := NewHost(nil, NewMemoryWhitelist())
	if got := h.log(); got == nil {
		t.Fatal("log() returned nil for a host with no dmsg client")
	}
	h.log().Debug("must not panic")
}

// TestHandlePty_TeardownWithNilDmsgClient checks that a direct TCP host does not panic when
// its first session ends. Reaching the end of the test is the assertion.
func TestHandlePty_TeardownWithNilDmsgClient(t *testing.T) {
	h := NewHost(nil, NewMemoryWhitelist())

	ctx, cancel := context.WithCancel(context.Background())
	if err := handlePty(h)(ctx, &url.URL{}, rpc.NewServer()); err != nil {
		t.Fatalf("handlePty: %v", err)
	}

	// Canceling is what fires the teardown goroutine.
	cancel()
	time.Sleep(250 * time.Millisecond)
}

// TestServeCLI_NilDmsgClient checks that a host without dmsg serves its CLI listener.
func TestServeCLI_NilDmsgClient(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h := NewHost(nil, NewMemoryWhitelist())
	if err := h.ServeCLI(ctx, lis); err != nil {
		t.Fatalf("ServeCLI: %v", err)
	}
	if _, err := h.dialer.DialStream(context.Background(), cipher.PubKey{}, 22); err == nil {
		t.Fatal("a dial without dmsg must fail")
	}
}
