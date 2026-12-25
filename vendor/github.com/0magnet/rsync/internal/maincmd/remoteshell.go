package maincmd

import (
	"io"
	"os/exec"
	"sync"
)

// serverOutput is what the server writes: the -e (ssh) process, or a
// goroutine for a local copy. Close waits for the server and returns its
// error. Waiting for a process during the transfer would close the pipe
// while the last of the output is still unread.
type serverOutput struct {
	io.ReadCloser
	wait func() error
	kill func() // ends the server, so that Close does not wait for it
}

func (s *serverOutput) Close() error { return s.wait() }

func processOutput(cmd *exec.Cmd, stdout io.ReadCloser) *serverOutput {
	return &serverOutput{
		ReadCloser: stdout,
		wait: sync.OnceValue(func() error {
			stdout.Close()
			return cmd.Wait()
		}),
		kill: func() { _ = cmd.Process.Kill() },
	}
}

func localOutput(stdout io.ReadCloser, done <-chan error) *serverOutput {
	return &serverOutput{
		ReadCloser: stdout,
		wait: sync.OnceValue(func() error {
			stdout.Close()
			return <-done
		}),
		kill: func() {},
	}
}
