// Package cmdutil pkg/cmdutil/stdio.go c1-com-util
package cmdutil

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"sync/atomic"
)

// active counts the runs in progress, so a process with none pays nothing.
var active atomic.Int32

// family maps goroutines a run started to it, under runsMu. maxFamily bounds it
// for a long run that keeps starting goroutines; it is rebuilt as they print.
var family = map[uint64]*inproc{}

const maxFamily = 1 << 16

// orphaned is set once a Run has ended, after which family may hold goroutines
// it left behind, so current looks them up even with no run in progress.
var orphaned atomic.Bool

// Stdout is where the calling command writes its output: the stdout of the
// in-process run (Run) it belongs to, or the process's own. A goroutine left
// behind by a run that has ended writes nowhere.
func Stdout() io.Writer {
	if r := current(); r != nil && r.ended.Load() {
		return io.Discard
	} else if r != nil && r.stdout != nil {
		return r.stdout
	}
	return os.Stdout
}

// Stderr is the calling command's standard error, as Stdout.
func Stderr() io.Writer {
	if r := current(); r != nil && r.ended.Load() {
		return io.Discard
	} else if r != nil && r.stderr != nil {
		return r.stderr
	}
	return os.Stderr
}

// Stdin is the calling command's standard input, as Stdout.
func Stdin() io.Reader {
	if r := current(); r != nil && r.stdin != nil {
		return r.stdin
	}
	return os.Stdin
}

// current is the run of the calling goroutine: its own, its creator's, or the
// only one in progress if that is not a Contain. It never stops the world.
func current() *inproc {
	if active.Load() == 0 && !orphaned.Load() {
		return nil
	}
	var buf [4096]byte
	stack := buf[:runtime.Stack(buf[:], false)]
	id := leadingID(bytes.TrimPrefix(stack, []byte("goroutine ")))
	var parent uint64
	if i := bytes.LastIndex(stack, []byte(" in goroutine ")); i >= 0 {
		parent = leadingID(stack[i+len(" in goroutine "):])
	}
	runsMu.Lock()
	defer runsMu.Unlock()
	if r := runs[id]; r != nil {
		return r
	}
	if r := family[id]; r != nil {
		return r
	}
	r := runs[parent]
	if r == nil {
		r = family[parent]
	}
	if r == nil {
		r = onlyRun()
	}
	if r != nil {
		if len(family) >= maxFamily {
			family = map[uint64]*inproc{}
		}
		family[id] = r
	}
	return r
}

// forget drops a finished run's goroutines. runsMu is held.
func forget(r *inproc) {
	for id, v := range family {
		if v == r {
			delete(family, id)
		}
	}
}

// Print is fmt.Print to Stdout.
func Print(a ...any) (int, error) { return fmt.Fprint(Stdout(), a...) }

// Printf is fmt.Printf to Stdout.
func Printf(format string, a ...any) (int, error) { return fmt.Fprintf(Stdout(), format, a...) }

// Println is fmt.Println to Stdout.
func Println(a ...any) (int, error) { return fmt.Fprintln(Stdout(), a...) }

// Eprint is fmt.Fprint to Stderr.
func Eprint(a ...any) (int, error) { return fmt.Fprint(Stderr(), a...) }

// Eprintf is fmt.Fprintf to Stderr.
func Eprintf(format string, a ...any) (int, error) { return fmt.Fprintf(Stderr(), format, a...) }

// Eprintln is fmt.Fprintln to Stderr.
func Eprintln(a ...any) (int, error) { return fmt.Fprintln(Stderr(), a...) }

// Context is the context of the in-process run (Run) the caller belongs to,
// which its host cancels on Ctrl+C or when its terminal closes, or
// context.Background outside one.
func Context() context.Context {
	if r := current(); r != nil && r.ctx != nil {
		return r.ctx
	}
	return context.Background()
}

// StderrOfRun is the calling in-process run's standard error, held for the
// run: it reaches the run's terminal from any goroutine, including one that
// cannot be traced back to the run, and drops what is written once the run has
// ended. A command hands it to a logger its goroutines share, so their lines
// never land in another run's terminal. ok is false outside a run.
func StderrOfRun() (w io.Writer, ok bool) {
	r := current()
	if r == nil || r.ended.Load() || r.stderr == nil {
		return nil, false
	}
	return runStderr{r}, true
}

// runStderr writes to a run's stderr until the run has ended. A failed write
// is dropped: the run's terminal may be closed while it stops, and a logger
// would report that on the process's stderr, in another terminal.
type runStderr struct{ r *inproc }

func (w runStderr) Write(p []byte) (int, error) {
	if !w.r.ended.Load() {
		_, _ = w.r.stderr.Write(p) //nolint:errcheck // see above
	}
	return len(p), nil
}

// Unwrap returns the run's stderr, so a logger can tell it is a terminal.
func (w runStderr) Unwrap() io.Writer { return w.r.stderr }
