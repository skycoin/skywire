//go:build unix && !tinygo

package pty

import (
	"context"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"github.com/skycoin/skywire/pkg/cmdutil"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgtest"
)

// TestInputLeftToNextCommand covers a tab of the app after its pty sessions
// have ended: no key typed then is lost to one of them.
func TestInputLeftToNextCommand(t *testing.T) {
	env := dmsgtest.NewEnv(t, dmsgtest.DefaultTimeout)
	require.NoError(t, env.Startup(dmsgtest.DefaultTimeout, 1, 1, &dmsg.Config{MinSessions: 1}))
	t.Cleanup(env.Shutdown)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	sock := serveCLI(ctx, t, env.AllClients()[0])

	master, slave, err := pty.Open()
	require.NoError(t, err)
	defer master.Close() //nolint:errcheck
	defer slave.Close()  //nolint:errcheck
	// As websh's console opens it, so that it can end a read.
	fd, err := unix.Dup(int(slave.Fd()))
	require.NoError(t, err)
	require.NoError(t, unix.SetNonblock(fd, true))
	tab := os.NewFile(uintptr(fd), "tab")
	defer tab.Close() //nolint:errcheck

	cli := &CLI{Dial: func() (net.Conn, error) { return net.Dial("unix", sock) }}
	for range 2 {
		root := &cobra.Command{Use: "test", RunE: func(*cobra.Command, []string) error {
			return cli.StartLocalPty(ctx, "/bin/sh", "-c", "exit 0")
		}}
		require.Zero(t, cmdutil.RunEnv(ctx, nil, root, []string{}, tab, io.Discard, io.Discard))
	}

	_, err = term.MakeRaw(int(slave.Fd()))
	require.NoError(t, err)
	require.NoError(t, unix.SetNonblock(fd, true))
	var got []byte
	key := make([]byte, 1)
	for _, k := range []byte("su wl") {
		_, err = master.Write([]byte{k})
		require.NoError(t, err)
		require.NoError(t, tab.SetReadDeadline(time.Now().Add(300*time.Millisecond)), "the tab must stay able to end a read")
		if n, _ := tab.Read(key); n == 1 { //nolint:errcheck // a lost key shows below
			got = append(got, key[0])
		}
	}
	require.Equal(t, "su wl", string(got))
}
