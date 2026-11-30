package api

import (
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSUDPHSessionEndsCountOncePerSession(t *testing.T) {
	a := &API{}
	conn, _ := net.Pipe()

	a.sudphSessionStart(conn, nil, "1.2.3.4:5000")
	a.sudphSessionEnd(conn, sudphEndEchoFailed)
	a.sudphSessionEnd(conn, sudphEndReadError)

	n := a.counters.snapshot()
	require.Equal(t, uint64(1), n[chartSUDPHEnd+sudphEndEchoFailed])
	require.Zero(t, n[chartSUDPHEnd+sudphEndReadError])
	require.Equal(t, uint64(1), n[chartSUDPHAge+"under 1 min"])
}

func TestSUDPHSessionReplacedWinsOverTheReadErrorItCauses(t *testing.T) {
	a := &API{}
	same1, _ := net.Pipe()
	same2, _ := net.Pipe()
	other1, _ := net.Pipe()
	other2, _ := net.Pipe()

	a.sudphSessionStart(same1, nil, "1.2.3.4:5000")
	a.sudphSessionStart(same2, same1, "1.2.3.4:6000")
	a.sudphSessionEnd(same1, sudphEndReadError)

	a.sudphSessionStart(other1, nil, "1.2.3.4:5000")
	a.sudphSessionStart(other2, other1, "5.6.7.8:5000")
	a.sudphSessionEnd(other1, sudphEndReadError)

	n := a.counters.snapshot()
	require.Equal(t, uint64(1), n[chartSUDPHEnd+sudphEndReplacedSameIP])
	require.Equal(t, uint64(1), n[chartSUDPHEnd+sudphEndReplacedOtherIP])
	require.Zero(t, n[chartSUDPHEnd+sudphEndReadError])
}

func TestSUDPHReadEndReasonSeparatesTimeouts(t *testing.T) {
	require.Equal(t, sudphEndReadTimeout, sudphReadEndReason(os.ErrDeadlineExceeded))
	require.Equal(t, sudphEndReadError, sudphReadEndReason(errors.New("io: read/write on closed pipe")))

	c1, c2 := net.Pipe()
	defer c2.Close() //nolint:errcheck
	require.NoError(t, c1.SetReadDeadline(time.Now().Add(-time.Second)))
	_, err := c1.Read(make([]byte, 1))
	require.Equal(t, sudphEndReadTimeout, sudphReadEndReason(err))
}

func TestSUDPHStallCountsOnlySlowPackets(t *testing.T) {
	a := &API{}
	a.sudphCountStall("lookup", time.Second)
	a.sudphCountStall("lookup", 12*time.Second)
	require.Equal(t, uint64(1), a.counters.snapshot()[chartSUDPHStall+"lookup"])
}
