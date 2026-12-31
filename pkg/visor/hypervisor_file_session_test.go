//go:build !mobile

// Package visor pkg/visor/hypervisor_file_session_test.go c3-vis-core
package visor

import (
	"bytes"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/0magnet/sftp"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/visor/ui2"
)

func TestProcessStatusRoot(t *testing.T) {
	require.True(t, processStatusRoot(strings.NewReader("Name:\tskywire\nUid:\t1000\t0\t0\t0\n")))
	require.False(t, processStatusRoot(strings.NewReader("Name:\tskywire\nUid:\t0\t10234\t10234\t10234\nGid:\t0\t0\t0\t0\n")))
	require.False(t, processStatusRoot(strings.NewReader("Name:\tskywire\n")), "unknown is not root")
}

func TestProcessStatusRootOverSftp(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux has /proc/self/status")
	}
	served, conn := net.Pipe()
	server, err := sftp.NewServer(served)
	require.NoError(t, err)
	go func() { _ = server.Serve() }() //nolint:errcheck
	client, err := sftp.NewClientPipe(conn, conn)
	require.NoError(t, err)
	defer client.Close() //nolint:errcheck

	status, err := client.Open("/proc/self/status")
	require.NoError(t, err)
	read, err := io.ReadAll(status)
	require.NoError(t, err)
	require.Contains(t, string(read), "\nUid:")
	require.Equal(t, os.Geteuid() == 0, processStatusRoot(bytes.NewReader(read)))
}

func TestFileSessionLink(t *testing.T) {
	require.Equal(t, ui2.FilesLinkDirect, fileSessionLink(routedConn{}))
	require.Equal(t, ui2.FilesLinkRoute, fileSessionLink(routedConn{routed: true}))
	served, conn := net.Pipe()
	defer served.Close() //nolint:errcheck
	defer conn.Close()   //nolint:errcheck
	require.Equal(t, ui2.FilesLinkDmsg, fileSessionLink(conn), "only skynet conns say whether they are routed")
}

// A page opened over a DMSG server moves to a direct transport that came up
// later, and asks for it only once.
func TestFileSessionsBetterLink(t *testing.T) {
	open := func(link ui2.FilesLink) *fileSession {
		served, conn := net.Pipe()
		server, err := sftp.NewServer(served)
		require.NoError(t, err)
		go func() { _ = server.Serve() }() //nolint:errcheck
		client, err := sftp.NewClientPipe(conn, conn)
		require.NoError(t, err)
		t.Cleanup(func() { _ = client.Close() }) //nolint:errcheck
		return &fileSession{Client: client, link: link}
	}
	var sessions fileSessions
	var dialed *fileSession
	var dialErr error
	dials, direct, stcpr := 0, false, false
	use := func() *fileSession {
		var used *fileSession
		require.NoError(t, sessions.Use(fileSessionKey{},
			func() (*fileSession, error) { dials++; return dialed, dialErr },
			func(session *fileSession) bool {
				return direct && session.link == ui2.FilesLinkDmsg ||
					stcpr && session.link == ui2.FilesLinkDirect && !session.upgraded
			},
			func(session *fileSession) error { used = session; return nil }))
		return used
	}
	first := open(ui2.FilesLinkDmsg)
	dialed = first
	require.Same(t, first, use())
	require.Same(t, first, use())
	require.Equal(t, 1, dials)

	direct = true
	dialed, dialErr = nil, io.EOF
	require.Same(t, first, use(), "a failed dial keeps the session that works")
	second := open(ui2.FilesLinkDmsg)
	dialed, dialErr = second, nil
	require.Same(t, second, use())
	require.Same(t, second, use())
	require.Equal(t, 3, dials, "a link that did not get better is not dialed for on every click")

	sessions = fileSessions{}
	dialed = open(ui2.FilesLinkDmsg)
	use()
	sudph := open(ui2.FilesLinkDirect)
	dialed = sudph
	require.Same(t, sudph, use())
	stcpr = true
	upgraded := open(ui2.FilesLinkDirect)
	upgraded.upgraded = true
	dialed = upgraded
	require.Same(t, upgraded, use(), "a session over sudph moves on to stcpr")
	dialed = nil
	require.Same(t, upgraded, use())
}
