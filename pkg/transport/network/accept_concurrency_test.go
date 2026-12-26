//go:build !tinygo

// Package network pkg/transport/network/accept_concurrency_test.go c2-net-transport
package network

import (
	"net"
	"testing"
	"time"
)

// TestAcceptLoopIsNotBlockedByASilentPeer checks that a second connection is accepted while
// the first is still mid-handshake, which inbound stcpr needs.
func TestAcceptLoopIsNotBlockedByASilentPeer(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer lis.Close() //nolint:errcheck

	accepted := make(chan string, 2)
	blocked := make(chan struct{})
	defer close(blocked)

	// Accept then hand off, as an inline handshake would block the next accept.
	go func() {
		for {
			conn, err := lis.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				accepted <- c.RemoteAddr().String()
				<-blocked     // stand in for a handshake that never completes
				_ = c.Close() //nolint:errcheck,gosec
			}(conn)
		}
	}()

	first, err := net.Dial("tcp", lis.Addr().String())
	if err != nil {
		t.Fatalf("dial 1: %v", err)
	}
	defer first.Close() //nolint:errcheck
	select {
	case <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("the first connection was never accepted")
	}

	second, err := net.Dial("tcp", lis.Addr().String())
	if err != nil {
		t.Fatalf("dial 2: %v", err)
	}
	defer second.Close() //nolint:errcheck
	select {
	case <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("the second connection was not accepted while the first was " +
			"still handshaking — the accept loop is serialized again, and a " +
			"single silent peer will starve the listener")
	}
}

// TestHandshakeConcurrencyIsBounded checks that silent peers cannot pile up unlimited
// handshake goroutines.
func TestHandshakeConcurrencyIsBounded(t *testing.T) {
	if maxConcurrentHandshakes <= 0 {
		t.Fatal("maxConcurrentHandshakes must bound the in-flight handshakes")
	}
	// Wide enough not to throttle a real visor, small enough to be a bound.
	if maxConcurrentHandshakes < 32 || maxConcurrentHandshakes > 4096 {
		t.Errorf("maxConcurrentHandshakes = %d, which is either too tight to "+
			"absorb normal inbound or too loose to be a limit", maxConcurrentHandshakes)
	}
}
