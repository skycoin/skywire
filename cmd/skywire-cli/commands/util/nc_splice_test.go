package cliutil

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// ncTestPair is a TCP connection, both ends.
func ncTestPair(t *testing.T) (here, there *net.TCPConn) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer lis.Close() //nolint:errcheck
	a, err := net.Dial("tcp", lis.Addr().String())
	require.NoError(t, err)
	b, err := lis.Accept()
	require.NoError(t, err)
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() }) //nolint:errcheck
	return a.(*net.TCPConn), b.(*net.TCPConn)
}

func ncTestSplice(t *testing.T, conn net.Conn, input <-chan []byte, terminal bool, limit time.Duration) string {
	t.Helper()
	var out bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- ncSplice(conn, input, &out, terminal, limit) }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("nc did not end")
	}
	return out.String()
}

func TestNCReplyAfterInputEnds(t *testing.T) {
	here, there := ncTestPair(t)
	go func() {
		b, _ := io.ReadAll(there)               //nolint:errcheck
		_, _ = there.Write(append(b, " ok"...)) //nolint:errcheck
		_ = there.Close()                       //nolint:errcheck
	}()
	input := make(chan []byte, 1)
	input <- []byte("hello")
	close(input)
	require.Equal(t, "hello ok", ncTestSplice(t, here, input, false, 0))
}

func TestNCEndsWithPeerAtATerminal(t *testing.T) {
	here, there := ncTestPair(t)
	require.NoError(t, there.Close())
	ncTestSplice(t, here, make(chan []byte), true, 0)
}

func TestNCUploadToPeerThatSendsNothing(t *testing.T) {
	here, there := ncTestPair(t)
	require.NoError(t, there.CloseWrite())
	got := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(there) //nolint:errcheck
		got <- b
	}()
	input := make(chan []byte)
	go func() {
		defer close(input)
		time.Sleep(100 * time.Millisecond)
		input <- []byte("file")
	}()
	ncTestSplice(t, here, input, false, 0)
	require.Equal(t, "file", string(<-got))
}

func TestNCIdleLimit(t *testing.T) {
	here, _ := ncTestPair(t)
	ncTestSplice(t, here, make(chan []byte), false, 50*time.Millisecond)
}

// TestNCInputServesNextConnection types after the first peer is gone.
func TestNCInputServesNextConnection(t *testing.T) {
	input := make(chan []byte)
	here, there := ncTestPair(t)
	require.NoError(t, there.Close())
	ncTestSplice(t, here, input, true, 0)

	here, there = ncTestPair(t)
	go func() {
		input <- []byte("next")
		buf := make([]byte, 4)
		_, _ = io.ReadFull(there, buf) //nolint:errcheck
		_, _ = there.Write(buf)        //nolint:errcheck
		_ = there.Close()              //nolint:errcheck
	}()
	require.Equal(t, "next", ncTestSplice(t, here, input, true, 0))
}

func TestNCIdleLimitAfterPeerEnds(t *testing.T) {
	here, there := ncTestPair(t)
	require.NoError(t, there.CloseWrite())
	ncTestSplice(t, here, make(chan []byte), false, 50*time.Millisecond)
}
