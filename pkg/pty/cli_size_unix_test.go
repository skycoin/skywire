//go:build unix && !tinygo

package pty

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cmdutil"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgtest"
)

// TestStartSizeOfTab covers a tab of the app: the run has a terminal while the
// process's own stdin is none. The remote starts at the tab's size and follows it.
func TestStartSizeOfTab(t *testing.T) {
	env := dmsgtest.NewEnv(t, dmsgtest.DefaultTimeout)
	require.NoError(t, env.Startup(dmsgtest.DefaultTimeout, 1, 1, &dmsg.Config{MinSessions: 1}))
	t.Cleanup(env.Shutdown)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	sock := serveCLI(ctx, t, env.AllClients()[0])

	master, tab, err := pty.Open()
	require.NoError(t, err)
	defer master.Close() //nolint:errcheck
	defer tab.Close()    //nolint:errcheck
	require.NoError(t, pty.Setsize(tab, &pty.Winsize{Rows: 20, Cols: 45}))

	var mu sync.Mutex
	var out bytes.Buffer
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := master.Read(b)
			mu.Lock()
			out.Write(b[:n])
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	shows := func(want string) func() bool {
		return func() bool {
			mu.Lock()
			defer mu.Unlock()
			return strings.Contains(out.String(), want)
		}
	}

	cli := &CLI{Dial: func() (net.Conn, error) { return net.Dial("unix", sock) }}
	root := &cobra.Command{Use: "test", RunE: func(*cobra.Command, []string) error {
		return cli.StartLocalPty(ctx, "/bin/sh", "-c", "stty size; while sleep 0.1; do stty size; done")
	}}
	stdin, stdinWriter := io.Pipe()
	defer stdinWriter.Close() //nolint:errcheck
	go func() {
		cmdutil.RunEnv(ctx, nil, root, []string{}, stdin, tab, os.Stderr)
	}()
	require.Eventually(t, shows("20 45"), 10*time.Second, 20*time.Millisecond)
	mu.Lock()
	first, _, _ := strings.Cut(strings.TrimSpace(out.String()), "\n")
	mu.Unlock()
	require.Equal(t, "20 45", strings.TrimSpace(first))
	require.NoError(t, pty.Setsize(tab, &pty.Winsize{Rows: 12, Cols: 60}))
	require.Eventually(t, shows("12 60"), 10*time.Second, 20*time.Millisecond)
	cancel()
}
