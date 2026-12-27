package appnet

import (
	"bufio"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/logging"
)

// bannerServer behaves like sshd: it speaks first on every accepted conn,
// then echoes until the peer closes.
func bannerServer(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() }) //nolint:errcheck
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()                            //nolint:errcheck
				_, _ = c.Write([]byte("SSH-2.0-test\r\n")) //nolint:errcheck
				_, _ = io.Copy(c, c)                       //nolint:errcheck
			}(c)
		}
	}()
	return l.Addr().String()
}

func readBanner(t *testing.T, addr string) {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	require.NoError(t, err)
	defer c.Close() //nolint:errcheck
	require.NoError(t, c.SetDeadline(time.Now().Add(5*time.Second)))
	_, err = c.Write([]byte("SSH-2.0-client\r\n"))
	require.NoError(t, err)
	line, err := bufio.NewReader(c).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "SSH-2.0-test\r\n", line)
}

// TestFunctionalRawTCPForwardSequentialConns connects to a forwarded port,
// reads the banner, disconnects, and connects again, as two ssh sessions do.
func TestFunctionalRawTCPForwardSequentialConns(t *testing.T) {
	target := bannerServer(t)
	first, err := net.Dial("tcp", target)
	require.NoError(t, err)

	dial := func() (net.Conn, error) { return net.Dial("tcp", target) }
	fwd, err := NewRawTCPForwardConn(logging.MustGetLogger("fwd-seq"), "skynet", first, dial, 22, 0, false)
	require.NoError(t, err)
	defer fwd.Close() //nolint:errcheck
	fwd.Serve()

	local := fwd.listener.Addr().String()
	for i := 0; i < 3; i++ {
		readBanner(t, local)
	}
}

// TestRawTCPForwardListenAddress checks that only a shared forward listens beyond 127.0.0.1.
func TestRawTCPForwardListenAddress(t *testing.T) {
	for _, shared := range []bool{false, true} {
		fwd, err := NewRawTCPForwardConn(logging.MustGetLogger("fwd-listen"), "skynet", nil, nil, 22, 0, shared)
		require.NoError(t, err)
		addr, ok := fwd.listener.Addr().(*net.TCPAddr)
		require.True(t, ok)
		require.Equal(t, shared, addr.IP.IsUnspecified(), addr.String())
		require.Equal(t, !shared, addr.IP.IsLoopback(), addr.String())
		require.Equal(t, !shared, fwd.LocalOnly)
		require.NoError(t, fwd.Close())
	}
}
