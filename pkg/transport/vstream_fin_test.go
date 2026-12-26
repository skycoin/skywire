// Package transport pkg/transport/vstream_fin_test.go c2-net-transport
package transport

import (
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestVStreamReadDrainsBeforeEOF checks that data written before a FIN is read before EOF. It
// repeats, as a random select could pass once.
func TestVStreamReadDrainsBeforeEOF(t *testing.T) {
	for i := range 200 {
		s := &VStream{rq: newFrameQueue(), closed: make(chan struct{})}
		s.rq.push([]byte("hello, "))
		s.rq.push([]byte("world"))
		close(s.closed) // the FIN, behind the data

		got, err := io.ReadAll(s)
		require.NoError(t, err, "round %d", i)
		require.Equal(t, "hello, world", string(got), "round %d: data written before the FIN was lost", i)
	}
}
