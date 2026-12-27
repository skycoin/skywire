// Package transport pkg/cxo/node/transport/read_growing_test.go c2-net-cxo
package transport

import (
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReadGrowing(t *testing.T) {
	whole := bytes.Repeat([]byte("0123456789abcde"), 400_000)
	for _, size := range []int{0, 1, 1 << 20, 1<<20 + 1, len(whole)} {
		got, err := readGrowing(bytes.NewReader(whole), size)
		require.NoError(t, err)
		require.True(t, bytes.Equal(whole[:size], got))
	}
	_, err := readGrowing(bytes.NewReader(whole), len(whole)+1)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
}
