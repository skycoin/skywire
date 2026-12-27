//go:build unix

// Package cmdutil pkg/cmdutil/signal_context_test.go c1-com-util
package cmdutil

import (
	"context"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The first signal asks for a shutdown. The second has to end a process whose
// shutdown never finishes, and used to be ignored.
func TestSignalContextSecondSignalEnds(t *testing.T) {
	if os.Getenv("SIGNAL_CONTEXT_CHILD") != "" {
		ctx, cancel := SignalContext(context.Background(), nil)
		defer cancel()
		os.Stdout.WriteString("r") //nolint:errcheck,gosec
		<-ctx.Done()
		os.Stdout.WriteString("s") //nolint:errcheck,gosec
		time.Sleep(time.Minute)    // the stuck shutdown
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSignalContextSecondSignalEnds$") //nolint:gosec
	cmd.Env = append(os.Environ(), "SIGNAL_CONTEXT_CHILD=1")
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	defer cmd.Process.Kill() //nolint:errcheck
	for _, want := range []string{"r", "s"} {
		b := make([]byte, 1)
		_, err := out.Read(b)
		require.NoError(t, err)
		require.Equal(t, want, string(b))
		require.NoError(t, cmd.Process.Signal(syscall.SIGINT))
	}
	ended := make(chan struct{})
	go func() { cmd.Wait(); close(ended) }() //nolint:errcheck,gosec
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the second signal was ignored")
	}
}
