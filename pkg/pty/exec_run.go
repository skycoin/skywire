// Package pty pkg/pty/exec_run.go c3-vis-pty
package pty

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

// execOutputGrace is how long the output may stay open after the command and
// its process group were killed.
const execOutputGrace = 2 * time.Second

// execRun runs cmd, made with ctx, and copies its output until it is closed.
// The end of ctx kills what cmd started too, even after cmd itself has exited.
func execRun(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) error {
	// cmd gets plain files, so Wait returns when cmd exits. With a Writer it
	// waits for each process that holds the output, and ctx no longer counts.
	var readers, writers []*os.File
	closeAll := func(files []*os.File) {
		for _, f := range files {
			_ = f.Close() //nolint:errcheck
		}
	}
	defer func() { closeAll(readers) }()
	for range 2 {
		r, w, err := os.Pipe()
		if err != nil {
			closeAll(writers)
			return err
		}
		readers, writers = append(readers, r), append(writers, w)
	}
	cmd.Stdout, cmd.Stderr = writers[0], writers[1]
	// This bounds only the copy of stdin, for a child that never reads it.
	cmd.WaitDelay = execOutputGrace

	err := cmd.Start()
	closeAll(writers)
	if err != nil {
		return err
	}
	defer context.AfterFunc(ctx, func() { execGroupKill(cmd.Process) })()

	var copies sync.WaitGroup
	for i, dst := range []io.Writer{stdout, stderr} {
		copies.Go(func() {
			_, _ = io.Copy(dst, readers[i]) //nolint:errcheck
			// A failed write ends the copy, and the command must not block on it.
			_ = readers[i].Close() //nolint:errcheck
		})
	}
	copied := make(chan struct{})
	go func() {
		copies.Wait()
		close(copied)
	}()

	err = cmd.Wait()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	select {
	case <-copied:
		return err
	case <-ctx.Done():
	}
	select {
	case <-copied:
	case <-time.After(execOutputGrace):
		// A process that left the group still holds the output.
		closeAll(readers)
		<-copied
	}
	return err
}
