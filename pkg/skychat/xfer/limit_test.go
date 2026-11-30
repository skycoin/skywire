// Package xfer pkg/skychat/xfer/limit_test.go c3-app-chat
package xfer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/message"
)

// countingReader counts what the sender reads from its source.
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// abortRecorder is a destination that records whether it was aborted.
type abortRecorder struct {
	bytes.Buffer
	aborted, closed bool
}

func (a *abortRecorder) Close() error { a.closed = true; return nil }
func (a *abortRecorder) Abort() error { a.aborted = true; return nil }

func sendOver(t *testing.T, size int64, accept AcceptFunc, limit int64) (Receipt, *countingReader, error) {
	t.Helper()
	a, b := net.Pipe()
	defer func() { _ = b.Close() }() //nolint:errcheck
	from, _ := cipher.GenerateKeyPair()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	recv := make(chan error, 1)
	go func() {
		_, err := ReceiveLimited(ctx, from, b, accept, limit)
		recv <- err
	}()
	src := &countingReader{r: bytes.NewReader(make([]byte, size))}
	rc, err := Send(ctx, a, Offer{ID: "big", Name: "big.bin", Size: size, From: from}, src)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	_ = a.Close() //nolint:errcheck
	return rc, src, <-recv
}

func TestOverLimitRefusedByAcceptBeforeData(t *testing.T) {
	const limit = 1 << 10
	accept := func(_ cipher.PubKey, o Offer) (io.WriteCloser, bool) {
		if o.Size > limit {
			return Refuse(TooLargeReason(limit)), false
		}
		return nopWriteCloser{&bytes.Buffer{}}, true
	}
	rc, src, recvErr := sendOver(t, 64<<10, accept, 0)
	if rc.OK {
		t.Fatal("an over-limit offer was accepted")
	}
	if src.n != 0 {
		t.Fatalf("sender read %d body bytes for a refused offer", src.n)
	}
	if got, ok := TooLargeLimit(rc.Err); !ok || got != limit {
		t.Fatalf("receipt reason %q, want the limit %d", rc.Err, limit)
	}
	if !errors.Is(recvErr, ErrTooLarge) || !IsDeclined(recvErr) {
		t.Fatalf("receiver error %v, want a too-large decline", recvErr)
	}
	if !errors.Is(&RefusedError{Reason: rc.Err}, ErrTooLarge) {
		t.Fatal("the sender's refusal does not match ErrTooLarge")
	}
}

func TestOverLimitRefusedByReceiverLimit(t *testing.T) {
	dst := &abortRecorder{}
	accept := func(cipher.PubKey, Offer) (io.WriteCloser, bool) { return dst, true }
	rc, src, recvErr := sendOver(t, 8<<10, accept, 4<<10)
	if rc.OK || src.n != 0 || dst.Len() != 0 {
		t.Fatalf("ok=%v read=%d written=%d, want a refusal before any data", rc.OK, src.n, dst.Len())
	}
	if !dst.aborted {
		t.Fatal("the accepted destination was not aborted")
	}
	if !errors.Is(recvErr, ErrTooLarge) {
		t.Fatalf("receiver error %v, want ErrTooLarge", recvErr)
	}
}

func TestStorageFullRefusal(t *testing.T) {
	accept := func(cipher.PubKey, Offer) (io.WriteCloser, bool) { return Refuse(StorageFullReason), false }
	rc, src, recvErr := sendOver(t, 100, accept, 0)
	if rc.OK || src.n != 0 || rc.Err != StorageFullReason {
		t.Fatalf("receipt %+v read=%d, want a storage-full refusal", rc, src.n)
	}
	if !errors.Is(recvErr, ErrStorageFull) || errors.Is(recvErr, ErrTooLarge) {
		t.Fatalf("receiver error %v, want only ErrStorageFull", recvErr)
	}
}

// A sender that claims a small file and keeps streaming is cut off: the
// receiver writes no more than the claimed size and fails the transfer.
func TestLyingSenderCutOff(t *testing.T) {
	const claimed, limit, sent = 1 << 10, 4 << 10, 1 << 20
	a, b := net.Pipe()
	defer func() { _ = a.Close() }() //nolint:errcheck
	defer func() { _ = b.Close() }() //nolint:errcheck
	from, _ := cipher.GenerateKeyPair()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	dst := &abortRecorder{}
	recv := make(chan error, 1)
	go func() {
		_, err := ReceiveLimited(ctx, from, b, func(cipher.PubKey, Offer) (io.WriteCloser, bool) { return dst, true }, limit)
		recv <- err
		_ = b.Close() //nolint:errcheck
	}()

	hdr, _ := json.Marshal(Offer{ID: "lie", Name: "lie.bin", Size: claimed, From: from}) //nolint:errcheck
	if err := message.WriteFrame(a, hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := message.ReadFrame(a); err != nil {
		t.Fatal(err)
	}
	// net.Pipe has no buffer, so drain the receiver's verdict as a real
	// transport's buffer would.
	go func() { _, _ = io.Copy(io.Discard, a) }()                    //nolint:errcheck
	go func() { _, _ = a.Write(bytes.Repeat([]byte{0xff}, sent)) }() //nolint:errcheck

	select {
	case err := <-recv:
		if err == nil {
			t.Fatal("the receiver accepted a lying sender's stream")
		}
	case <-ctx.Done():
		t.Fatal("the receiver kept reading a lying sender")
	}
	if dst.Len() > claimed || dst.Len() > limit {
		t.Fatalf("wrote %d bytes, more than the claimed %d", dst.Len(), claimed)
	}
}

func TestCappedWriterStopsAtLimit(t *testing.T) {
	var buf bytes.Buffer
	w := &cappedWriter{w: &buf, max: 10}
	if _, err := w.Write(make([]byte, 8)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(make([]byte, 3)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("write past the cap: %v, want ErrTooLarge", err)
	}
	if buf.Len() != 8 {
		t.Fatalf("buffer holds %d bytes, want 8", buf.Len())
	}
}

func TestTooLargeReasonRoundTrip(t *testing.T) {
	if n, ok := TooLargeLimit(TooLargeReason(100 << 20)); !ok || n != 100<<20 {
		t.Fatalf("round trip gave %d %v", n, ok)
	}
	for _, s := range []string{"", "declined", HeldReason, StorageFullReason, "too large for the recipient: limit x bytes"} {
		if _, ok := TooLargeLimit(s); ok {
			t.Fatalf("%q parsed as a size limit", s)
		}
	}
}
