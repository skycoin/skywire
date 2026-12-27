// Unit tests for the input that cat listen gets before its peer.
package visor

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCatEarlyReadKeepsInput(t *testing.T) {
	cli, local := net.Pipe()
	defer cli.Close() //nolint:errcheck
	want := bytes.Repeat([]byte("0123456789"), 20_000)
	stop := make(chan struct{})
	got := make(chan catEarly, 1)
	go func() { got <- catEarlyRead(local, stop) }()

	_, err := cli.Write(want[:7])
	require.NoError(t, err)
	_, err = cli.Write(want[7:])
	require.NoError(t, err)
	close(stop)
	early := <-got
	require.NoError(t, early.err)
	require.False(t, early.ended)
	require.True(t, bytes.Equal(want, early.input))
}

func TestCatEarlyReadStopsAtLimit(t *testing.T) {
	cli, local := net.Pipe()
	defer cli.Close() //nolint:errcheck
	want := bytes.Repeat([]byte("x"), 2*catEarlyMax)
	go func() {
		_, _ = cli.Write(want) //nolint:errcheck
		_ = cli.Close()        //nolint:errcheck
	}()
	stop := make(chan struct{})
	got := make(chan catEarly, 1)
	go func() { got <- catEarlyRead(local, stop) }()
	time.Sleep(100 * time.Millisecond)
	close(stop)
	early := <-got
	require.NoError(t, early.err)
	require.GreaterOrEqual(t, len(early.input), catEarlyMax)

	require.NoError(t, local.SetReadDeadline(time.Time{}))
	rest, err := io.ReadAll(local)
	require.NoError(t, err)
	require.Len(t, rest, len(want)-len(early.input))
}

func TestCatEarlyReadEndedInput(t *testing.T) {
	cli, local := net.Pipe()
	require.NoError(t, cli.Close())
	stop := make(chan struct{})
	close(stop)
	early := catEarlyRead(local, stop)
	require.NoError(t, early.err)

	stop = make(chan struct{})
	time.AfterFunc(100*time.Millisecond, func() { close(stop) })
	early = catEarlyRead(local, stop)
	require.True(t, early.ended)
	require.Empty(t, early.input)
}
