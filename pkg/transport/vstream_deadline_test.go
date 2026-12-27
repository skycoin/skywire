// Package transport pkg/transport/vstream_deadline_test.go c2-net-transport
package transport

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestVStreamDeadlines(t *testing.T) {
	s := &VStream{rq: newFrameQueue(), closed: make(chan struct{})}
	buf := make([]byte, 8)

	waited := make(chan error, 1)
	go func() {
		_, err := s.Read(buf)
		waited <- err
	}()
	time.Sleep(20 * time.Millisecond)
	require.NoError(t, s.SetReadDeadline(time.Now().Add(20*time.Millisecond)))
	require.ErrorIs(t, <-waited, os.ErrDeadlineExceeded, "a deadline set during a read must end it")

	s.rq.push([]byte("data"))
	_, err := s.Read(buf)
	require.ErrorIs(t, err, os.ErrDeadlineExceeded)
	require.NoError(t, s.SetReadDeadline(time.Time{}))
	n, err := s.Read(buf)
	require.NoError(t, err)
	require.Equal(t, "data", string(buf[:n]))

	require.NoError(t, s.SetWriteDeadline(time.Now().Add(-time.Second)))
	_, err = s.Write([]byte("x"))
	require.ErrorIs(t, err, os.ErrDeadlineExceeded)
}
