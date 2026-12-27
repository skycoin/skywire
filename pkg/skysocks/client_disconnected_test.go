// Package skysocks disconnected-state (no exit session) listener tests.
package skysocks

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// serveDisconnected runs ServeDisconnected on a free loopback port with a nil app client
// and returns the addr and a stop func.
func serveDisconnected(t *testing.T) (addr string, stop func()) {
	t.Helper()
	addr = freeAddr(t)
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("bind disconnected listener: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ServeDisconnected(ctx, lis, nil, nil)
	}()
	waitDial(t, addr)
	return addr, func() {
		cancel()
		<-done
	}
}

// TestDisconnectedServesStatusSkysocks checks that with no exit session, status.skysocks on
// a non-80 port still returns the status page.
func TestDisconnectedServesStatusSkysocks(t *testing.T) {
	addr, stop := serveDisconnected(t)
	defer stop()

	conn := socks5Connect(t, addr, "status.skysocks", 8080)
	defer conn.Close() //nolint:errcheck
	if _, err := conn.Write([]byte("GET / HTTP/1.1\r\nHost: status.skysocks\r\nConnection: close\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second)) //nolint:errcheck
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("status page not served while disconnected: %v", err)
	}
	defer resp.Body.Close()          //nolint:errcheck
	body, _ := io.ReadAll(resp.Body) //nolint:errcheck
	if !strings.Contains(string(body), "per-leg mux") {
		t.Fatalf("status page not served in-process; body=%q", string(body))
	}
	if strings.Contains(string(body), "Building a route") {
		t.Fatalf("status.skysocks was shadowed by the interstitial; body=%q", string(body))
	}
	// The "no active session to the exit" note is the disconnected snapshot's tell.
	if !strings.Contains(string(body), "no active session to the exit") {
		t.Fatalf("disconnected status page missing the no-session note; body=%q", string(body))
	}
}

// TestDisconnectedRealHostGetsInterstitial checks that a real host with no session gets the
// interstitial, not the status page or a hang.
func TestDisconnectedRealHostGetsInterstitial(t *testing.T) {
	addr, stop := serveDisconnected(t)
	defer stop()

	conn := socks5Connect(t, addr, "example.com", 80)
	defer conn.Close() //nolint:errcheck
	if _, err := conn.Write([]byte("GET / HTTP/1.1\r\nHost: example.com\r\nConnection: close\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second)) //nolint:errcheck
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("interstitial not served for real host while disconnected: %v", err)
	}
	defer resp.Body.Close()          //nolint:errcheck
	body, _ := io.ReadAll(resp.Body) //nolint:errcheck
	if !strings.Contains(string(body), "Building a route") {
		t.Fatalf("real host did not get the interstitial; body=%q", string(body))
	}
	if strings.Contains(string(body), "per-leg mux") {
		t.Fatalf("real host wrongly got the status page; body=%q", string(body))
	}
}

// TestDisconnectedNonHTTPPortDeclined checks that a non-HTTP target such as TLS 443 is
// closed rather than sent an HTML body.
func TestDisconnectedNonHTTPPortDeclined(t *testing.T) {
	addr, stop := serveDisconnected(t)
	defer stop()

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close() //nolint:errcheck
	// Greeting → local no-auth method reply.
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		t.Fatal(err)
	}
	method := make([]byte, 2)
	if _, err := io.ReadFull(conn, method); err != nil {
		t.Fatalf("read method reply: %v", err)
	}
	if method[0] != 0x05 || method[1] != 0x00 {
		t.Fatalf("unexpected method reply %v", method)
	}
	// A non-reserved host on a non-HTTP port is declined, not given HTML that would corrupt the
	// TLS stream.
	host := "example.com"
	req := []byte{0x05, 0x01, 0x00, 0x03, byte(len(host))} //nolint:gosec
	req = append(req, []byte(host)...)
	req = append(req, byte(443>>8), byte(443&0xff))
	if _, err := conn.Write(req); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second)) //nolint:errcheck
	buf := make([]byte, 512)
	n, _ := conn.Read(buf) //nolint:errcheck // expect EOF (0 bytes): declined + closed
	if n != 0 {
		t.Fatalf("expected the non-HTTP CONNECT to be declined with no body, got %d bytes: %q", n, string(buf[:n]))
	}
}

// TestServeDisconnectedWaitCoversReconnectGap checks that status.skysocks is served during
// the reconnect delay and the port is freed afterwards.
func TestServeDisconnectedWaitCoversReconnectGap(t *testing.T) {
	addr := freeAddr(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ServeDisconnectedWait(context.Background(), addr, nil, 2*time.Second, nil)
	}()
	waitDial(t, addr)

	conn := socks5Connect(t, addr, "status.skysocks", 80)
	defer conn.Close() //nolint:errcheck
	if _, err := conn.Write([]byte("GET / HTTP/1.1\r\nHost: status.skysocks\r\nConnection: close\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second)) //nolint:errcheck
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("status page not served during the reconnect delay: %v", err)
	}
	defer resp.Body.Close()          //nolint:errcheck
	body, _ := io.ReadAll(resp.Body) //nolint:errcheck
	if !strings.Contains(string(body), "no active session to the exit") {
		t.Fatalf("reconnect-gap request did not get the disconnected status page; body=%q", string(body))
	}

	// The wait must actually expire (it is the reconnect delay) and hand the port
	// back for the next cycle's listener.
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("ServeDisconnectedWait did not return when its delay elapsed")
	}
}

// TestServeDisconnectedWaitHonorsCancel: a visor stop must not be made to wait
// out the reconnect delay.
func TestServeDisconnectedWaitHonorsCancel(t *testing.T) {
	addr := freeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ServeDisconnectedWait(ctx, addr, nil, time.Minute, nil)
	}()
	waitDial(t, addr)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ServeDisconnectedWait ignored ctx cancellation")
	}
}
