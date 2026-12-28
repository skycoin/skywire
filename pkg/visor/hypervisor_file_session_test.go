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
