//go:build unix && !tinygo

package cmdutil

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/creack/pty"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

// TestStderrTerminalOfRun covers a tab of the app: the run has a terminal
// while os.Stderr of the process is a pipe.
func TestStderrTerminalOfRun(t *testing.T) {
	master, tab, err := pty.Open()
	require.NoError(t, err)
	defer master.Close() //nolint:errcheck
	defer tab.Close()    //nolint:errcheck
	require.NoError(t, pty.Setsize(tab, &pty.Winsize{Rows: 40, Cols: 48}))
	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	defer reader.Close() //nolint:errcheck
	defer writer.Close() //nolint:errcheck
	previous := os.Stderr
	os.Stderr = writer
	defer func() { os.Stderr = previous }()

	run := func(stderr io.Writer) (terminalFound bool, cols int) {
		root := &cobra.Command{Use: "test", Run: func(*cobra.Command, []string) {
			terminalFound, cols = StderrTerminal()
		}}
		require.Zero(t, RunEnv(context.Background(), nil, root, []string{}, strings.NewReader(""), io.Discard, stderr))
		return terminalFound, cols
	}
	found, cols := run(tab)
	require.True(t, found)
	require.Equal(t, 48, cols)
	found, _ = run(writer)
	require.False(t, found)
}
