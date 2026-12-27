package netutil

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const joinTestWait = 200 * time.Millisecond

// joinTestStream hides CloseWrite, as a skywire stream has none.
type joinTestStream struct{ net.Conn }

func joinTestTCP(t *testing.T) (here, there net.Conn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close() //nolint:errcheck
	here, err = net.Dial("tcp", ln.Addr().String())
	require.NoError(t, err)
	there, err = ln.Accept()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = here.Close()  //nolint:errcheck
		_ = there.Close() //nolint:errcheck
	})
	return here, there
}

// joinTestStart joins a TCP client with a server that is a stream and returns the far ends.
func joinTestStart(t *testing.T, wait time.Duration) (client *net.TCPConn, server net.Conn, ended chan time.Time) {
	t.Helper()
	client1, client2 := joinTestTCP(t)
	server1, server2 := joinTestTCP(t)
	ended = make(chan time.Time, 1)
	go func() {
		_, _ = Join(client2, joinTestStream{server1}, wait) //nolint:errcheck
		ended <- time.Now()
	}()
	return client1.(*net.TCPConn), server2, ended
}

func TestJoinKeepsLateReply(t *testing.T) {
	client, server, _ := joinTestStart(t, joinTestWait)
	_, err := client.Write([]byte("ask"))
	require.NoError(t, err)
	require.NoError(t, client.CloseWrite())

	buf := make([]byte, 3)
	_, err = io.ReadFull(server, buf)
	require.NoError(t, err)
	require.Equal(t, "ask", string(buf))
	go func() {
		// The whole reply takes longer than the wait, but no pause does.
		for range 5 {
			time.Sleep(joinTestWait / 2)
			_, _ = server.Write([]byte("reply")) //nolint:errcheck
		}
		_ = server.Close() //nolint:errcheck
	}()
	got, err := io.ReadAll(client)
	require.NoError(t, err)
	require.Equal(t, bytes.Repeat([]byte("reply"), 5), got)
}

func TestJoinEndsOnSilentServer(t *testing.T) {
	client, server, ended := joinTestStart(t, joinTestWait)
	start := time.Now()
	require.NoError(t, client.CloseWrite())
	require.GreaterOrEqual(t, (<-ended).Sub(start), joinTestWait)
	_, err := server.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)
}

func TestJoinWithoutLimit(t *testing.T) {
	client, server, ended := joinTestStart(t, -1)
	require.NoError(t, client.CloseWrite())
	select {
	case <-ended:
		t.Fatal("ended before the server closed")
	case <-time.After(2 * joinTestWait):
	}
	require.NoError(t, server.Close())
	<-ended
}

// TestJoinEndsReplyAtOnce checks that the client does not wait for the end of a reply.
func TestJoinEndsReplyAtOnce(t *testing.T) {
	client, server, _ := joinTestStart(t, 10*time.Second)
	_, err := server.Write([]byte("reply"))
	require.NoError(t, err)
	require.NoError(t, server.Close())
	start := time.Now()
	got, err := io.ReadAll(client)
	require.NoError(t, err)
	require.Equal(t, "reply", string(got))
	require.Less(t, time.Since(start), time.Second)
}

func TestJoinEndsOnBrokenClient(t *testing.T) {
	client, _, ended := joinTestStart(t, 10*time.Second)
	start := time.Now()
	require.NoError(t, client.SetLinger(0))
	require.NoError(t, client.Close())
	require.Less(t, (<-ended).Sub(start), time.Second)
}

// TestJoinTellsTCPServer checks a server that answers after the end of the request.
func TestJoinTellsTCPServer(t *testing.T) {
	client1, client2 := joinTestTCP(t)
	server1, server2 := joinTestTCP(t)
	go func() { _, _ = Join(client2, server1, joinTestWait) }() //nolint:errcheck
	go func() {
		all, _ := io.ReadAll(server2) //nolint:errcheck
		time.Sleep(2 * joinTestWait)
		_, _ = server2.Write(bytes.ToUpper(all)) //nolint:errcheck
		_ = server2.Close()                      //nolint:errcheck
	}()
	_, err := client1.Write([]byte("ask"))
	require.NoError(t, err)
	require.NoError(t, client1.(*net.TCPConn).CloseWrite())
	got, err := io.ReadAll(client1)
	require.NoError(t, err)
	require.Equal(t, "ASK", string(got))
}
