//go:build !js

// Package commands cmd/cx/commands/app.go c4-app-cx
package commands

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"

	cxtcell "github.com/skycoin/cx-tcell"
	valuetypes "github.com/skycoin/skycoin-cx/t0-cx-core-valuetypes"
	cx "github.com/skycoin/skycoin-cx/t11-cx-command-cx"
	extension "github.com/skycoin/skycoin-cx/t4-cx-runtime-extension"

	"github.com/skycoin/skywire/pkg/app"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
)

// AppName is the launcher app that runs a CX program. An app entry whose
// binary is AppName runs its args as `cx` flags and source files.
const AppName = "cx"

// tcellLibraryRegister registers the terminal library, once per process.
var tcellLibraryRegister = sync.OnceValue(func() error {
	return extension.LibraryRegister(cxtcell.Library())
})

// AppRegister makes AppName, AgentAppName, AgentServerAppName and
// TetrisMatchAppName in-process launcher apps. It adds the terminal library
// to cx, which a program uses with --enable=tcell.
func AppRegister() {
	if err := tcellLibraryRegister(); err != nil {
		panic(err) // two libraries of this binary share a name
	}
	launcher.RegisterApp(TetrisMatchAppName, TetrisMatchAppRun)
	launcher.RegisterApp(AppName, AppRun)
	launcher.RegisterApp(AgentAppName, AgentAppRun)
	agentServerAppRegister()
}

// AppRun runs the CX program of args inside the visor until it ends or ctx
// is done. The program's output goes to the app log.
func AppRun(ctx context.Context, args []string) error {
	appCl := app.NewClient(nil)
	defer appCl.Close()
	logger := appCl.Log()
	if err := appCl.SetDetailedStatus(string(appserver.AppDetailedStatusRunning)); err != nil {
		logger.WithError(err).Warn("Failed to set status")
	}
	stdout := &appLogWriter{logLine: logger.Info}
	stderr := &appLogWriter{logLine: logger.Warn}
	err := programRunUntil(ctx, programArgsOutputInstant(args), stdout, stderr)
	stdout.flush()
	stderr.flush()
	if err != nil {
		if appErr := appCl.SetError(err.Error()); appErr != nil {
			logger.WithError(appErr).Warn("Failed to set error")
		}
	}
	return err
}

// programRunUntil runs the CX program of args until it ends or ctx is done.
// A program stopped by ctx, or one that exits 0, returns nil.
func programRunUntil(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("no CX program: set the app args to [cx flags] <file.cx>")
	}
	code := cx.ProgramRun(args, cx.ProgramRunOptions{
		ProgramRunOptionsStdoutWriter: stdout,
		ProgramRunOptionsStderrWriter: stderr,
		ProgramRunOptionsStopContext:  ctx,
	})
	if code == 0 || code == valuetypes.CXRuntimeStopped {
		return nil
	}
	return fmt.Errorf("cx program %s exited with code %d", strings.Join(args, " "), code)
}

// programArgsOutputInstant makes a vm run print each line as it happens, so
// the app log is live. The cx default, batch, writes only at exit.
func programArgsOutputInstant(args []string) []string {
	for _, a := range args {
		if a == "--output-mode" || strings.HasPrefix(a, "--output-mode=") {
			return args
		}
	}
	return append([]string{"--output-mode=instant"}, args...)
}

// appLogWriter turns program output into one log line per output line.
type appLogWriter struct {
	logLine func(args ...any)
	mu      sync.Mutex
	partial []byte
}

func (w *appLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.partial = append(w.partial, p...)
	for {
		i := bytes.IndexByte(w.partial, '\n')
		if i < 0 {
			break
		}
		w.logLine(string(w.partial[:i]))
		w.partial = w.partial[i+1:]
	}
	return len(p), nil
}

func (w *appLogWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.partial) > 0 {
		w.logLine(string(w.partial))
		w.partial = nil
	}
}
