//go:build !tinygo && !(js && wasm)

package network

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestWebRTCCarrier_RoundTrip checks the pion carrier both ways over an in-memory signaling
// pipe, with loopback candidates only.
func TestWebRTCCarrier_RoundTrip(t *testing.T) {
	sigA, sigB := net.Pipe()

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	var aConn, bConn net.Conn
	var aErr, bErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); aConn, aErr = webrtcDial(ctx, sigA, nil, nil) }()
	go func() { defer wg.Done(); bConn, bErr = webrtcAccept(ctx, sigB, nil, nil) }()
	wg.Wait()

	if aErr != nil {
		t.Fatalf("webrtcDial (offerer): %v", aErr)
	}
	if bErr != nil {
		t.Fatalf("webrtcAccept (answerer): %v", bErr)
	}
	defer aConn.Close() //nolint:errcheck
	defer bConn.Close() //nolint:errcheck

	// offerer -> answerer
	if _, err := aConn.Write([]byte("ping")); err != nil {
		t.Fatalf("offerer write: %v", err)
	}
	buf := make([]byte, 4)
	if err := readFull(bConn, buf); err != nil {
		t.Fatalf("answerer read: %v", err)
	}
	if string(buf) != "ping" {
		t.Fatalf("answerer got %q, want ping", buf)
	}

	// answerer -> offerer
	if _, err := bConn.Write([]byte("pong")); err != nil {
		t.Fatalf("answerer write: %v", err)
	}
	buf2 := make([]byte, 4)
	if err := readFull(aConn, buf2); err != nil {
		t.Fatalf("offerer read: %v", err)
	}
	if string(buf2) != "pong" {
		t.Fatalf("offerer got %q, want pong", buf2)
	}
}

// TestWebRTCCarrier_LargePayload checks liveness with a payload far over 1 MiB, not
// throughput, as loopback RTT is about 0.
func TestWebRTCCarrier_LargePayload(t *testing.T) {
	sigA, sigB := net.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	var aConn, bConn net.Conn
	var aErr, bErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); aConn, aErr = webrtcDial(ctx, sigA, nil, nil) }()
	go func() { defer wg.Done(); bConn, bErr = webrtcAccept(ctx, sigB, nil, nil) }()
	wg.Wait()
	if aErr != nil || bErr != nil {
		t.Fatalf("carrier setup: dial=%v accept=%v", aErr, bErr)
	}
	defer aConn.Close() //nolint:errcheck
	defer bConn.Close() //nolint:errcheck

	const total = 4 * 1024 * 1024
	payload := make([]byte, total)
	if _, err := rand.Read(payload); err != nil {
		t.Fatalf("rand: %v", err)
	}

	got := make([]byte, total)
	var rErr error
	var rwg sync.WaitGroup
	rwg.Go(func() {
		rErr = readFull(bConn, got)
	})

	// Write in <=dcReadBuf chunks (a single SCTP message must fit the reader's buf).
	for off := 0; off < total; off += 64 * 1024 {
		end := min(off+64*1024, total)
		if _, err := aConn.Write(payload[off:end]); err != nil {
			t.Fatalf("write at %d: %v", off, err)
		}
	}
	rwg.Wait()
	if rErr != nil {
		t.Fatalf("read: %v", rErr)
	}
	if !bytes.Equal(payload, got) {
		t.Fatal("payload mismatch across the DataChannel")
	}
}

// fakeDeadlineDC records the last write deadline, to test forwarding without a
// PeerConnection.
type fakeDeadlineDC struct {
	wDeadline time.Time
	rDeadline time.Time
}

func (f *fakeDeadlineDC) Read([]byte) (int, error)                       { return 0, io.EOF }
func (f *fakeDeadlineDC) Write(p []byte) (int, error)                    { return len(p), nil }
func (f *fakeDeadlineDC) ReadDataChannel([]byte) (int, bool, error)      { return 0, false, io.EOF }
func (f *fakeDeadlineDC) WriteDataChannel(p []byte, _ bool) (int, error) { return len(p), nil }
func (f *fakeDeadlineDC) Close() error                                   { return nil }
func (f *fakeDeadlineDC) SetReadDeadline(t time.Time) error              { f.rDeadline = t; return nil }
func (f *fakeDeadlineDC) SetWriteDeadline(t time.Time) error             { f.wDeadline = t; return nil }

// TestDCConn_SetWriteDeadlineForwards checks that SetWriteDeadline reaches the SCTP stream,
// or wedged writes never time out.
func TestDCConn_SetWriteDeadlineForwards(t *testing.T) {
	fake := &fakeDeadlineDC{}
	c := &dcConn{raw: fake, notify: make(chan struct{})}

	want := time.Now().Add(5 * time.Second)
	if err := c.SetWriteDeadline(want); err != nil {
		t.Fatalf("SetWriteDeadline: %v", err)
	}
	if !fake.wDeadline.Equal(want) {
		t.Fatalf("write deadline not forwarded: got %v want %v", fake.wDeadline, want)
	}

	// SetDeadline must forward the write side too (the read side stays at the
	// dcConn layer, so we only assert the write deadline reached the stream).
	fake.wDeadline = time.Time{}
	want2 := time.Now().Add(9 * time.Second)
	if err := c.SetDeadline(want2); err != nil {
		t.Fatalf("SetDeadline: %v", err)
	}
	if !fake.wDeadline.Equal(want2) {
		t.Fatalf("SetDeadline did not forward write deadline: got %v want %v", fake.wDeadline, want2)
	}
}

// TestDCConn_FailSurfacesOnRead checks that fail() unblocks Read with its error.
func TestDCConn_FailSurfacesOnRead(t *testing.T) {
	c := &dcConn{raw: &fakeDeadlineDC{}, notify: make(chan struct{})}

	readErr := make(chan error, 1)
	go func() {
		_, err := c.Read(make([]byte, 8))
		readErr <- err
	}()

	// Read is blocked (no data, not closed). Simulate the state callback firing.
	sentinel := errors.New("webrtc: peer connection failed")
	time.AfterFunc(20*time.Millisecond, func() { c.fail(sentinel) })

	select {
	case err := <-readErr:
		if !errors.Is(err, sentinel) {
			t.Fatalf("Read returned %v, want %v", err, sentinel)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Read did not return after fail() — a dead channel would hang")
	}
}

// endlessDC always has another message to read.
type endlessDC struct{ fakeDeadlineDC }

func (*endlessDC) Read(p []byte) (int, error) { return len(p), nil }

// TestDCConn_UnreadDataIsBounded: the pump stops reading while nobody takes the
// data, goes on after a read, and ends with the conn.
func TestDCConn_UnreadDataIsBounded(t *testing.T) {
	c := &dcConn{raw: &endlessDC{}, pc: nil, notify: make(chan struct{})}
	c.readRoom.L = &c.mu
	ended := make(chan struct{})
	go func() { c.readPump(); close(ended) }()
	unread := func() int {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.buf)
	}
	full := func() bool { return unread() >= dcReadHighWater }
	require.Eventually(t, full, 5*time.Second, time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	require.LessOrEqual(t, unread(), dcReadHighWater+dcReadBuf)
	if _, err := c.Read(make([]byte, dcReadHighWater)); err != nil {
		t.Fatal(err)
	}
	require.Eventually(t, full, 5*time.Second, time.Millisecond)
	c.fail(io.EOF)
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the pump goes on after the conn ended")
	}
}
