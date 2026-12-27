//go:build !js

// Package appserver pkg/app/appserver/proc_external_native.go c2-vis-appsvc
//
// External (OS-subprocess) launch path for a Proc. It uses os/exec and the
// james-barrow/golang-ipc Windows IPC server, neither of which compiles on the
// TinyGo js/wasm target. proc.go therefore types Proc.cmd / Proc.ipcServer as
// `any` and routes every os/exec- and ipc-touching operation through the
// helpers below; proc_external_tinygo.go provides fail-closed stubs so an
// edge-only browser visor (which runs apps in-process, RunModeInternal) still
// compiles. See appcommon.RunModeExternal vs RunModeInternal.
package appserver

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"time"

	ipc "github.com/0magnet/golang-ipc"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// newExternalCmd builds the *exec.Cmd for an external-mode app (nil for
// in-process apps). Returned as `any` to match the Proc.cmd field type.
func newExternalCmd(conf appcommon.ProcConfig, mLog *logging.MasterLogger, moduleName string) any {
	if conf.EffectiveRunMode() != appcommon.RunModeExternal {
		return nil
	}
	envs := conf.Envs()
	cmd := exec.Command(conf.BinaryLoc, conf.ProcArgs...) //nolint:gosec
	cmd.Env = append(os.Environ(), envs...)
	cmd.Dir = conf.ProcWorkDir
	// A child of the app that keeps its output open must not hold up the wait for its exit.
	cmd.WaitDelay = 5 * time.Second
	// Drop privileges before exec when AppConfig set User/Group.
	// applyProcCredentials is POSIX-only (the windows build returns
	// a hard error so a misconfiguration surfaces loudly). When
	// the lookup fails or the visor lacks CAP_SETUID, we leave the
	// cmd ready-to-run and let exec.Start surface the kernel's
	// EPERM at startup; the resulting log line points at proc.go.
	if conf.ProcUser != "" {
		if cerr := applyProcCredentials(cmd, conf.ProcUser, conf.ProcGroup); cerr != nil {
			mLog.PackageLogger(moduleName).WithError(cerr).
				Warnf("Could not set credentials for %s; spawning under the visor's UID instead", conf.AppName)
		}
	}
	return cmd
}

// attachCmdLogs wires an external cmd's stdout/stderr to the app logger and
// returns the stderr pipe (nil for in-process apps).
func attachCmdLogs(cmdAny any, appLog *logging.MasterLogger, moduleName string) io.ReadCloser {
	cmd, _ := cmdAny.(*exec.Cmd)
	if cmd == nil {
		return nil
	}
	cmd.Stdout = appLog.WithField("_module", moduleName).WithField("func", "(STDOUT)").WriterLevel(logging.DebugLevel)

	errorLog := appLog.WithField("_module", moduleName).WithField("func", "(STDERR)")
	// With a writer, Wait returns after the last line of a crash was read.
	stderr, w := io.Pipe()
	cmd.Stderr = w
	printStdErr(stderr, errorLog)
	return stderr
}

// Cmd returns the underlying os/exec command (nil for in-process apps).
func (p *Proc) Cmd() *exec.Cmd {
	cmd, _ := p.cmd.(*exec.Cmd)
	return cmd
}

// pid returns the external app's OS process id, or 0 for in-process apps.
func (p *Proc) pid() int {
	cmd, _ := p.cmd.(*exec.Cmd)
	if cmd == nil || cmd.Process == nil {
		return 0
	}
	return cmd.Process.Pid
}

// isExitError reports whether err is an *exec.ExitError (a non-zero process
// exit), which the proc manager treats as a normal app exit rather than a
// launch failure.
func isExitError(err error) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee)
}

// startWindowsIPCServer starts the Windows IPC server for an app (no-op off
// Windows). Used by both the in-process and external start paths.
func (p *Proc) startWindowsIPCServer() error {
	if runtime.GOOS != "windows" {
		return nil
	}
	ipcServer, err := ipc.StartServer(p.appName, nil)
	if err != nil {
		return err
	}
	p.ipcServer = ipcServer
	p.ipcServerDone()
	return nil
}

// kill ends an external app that did not stop when asked to.
func (p *Proc) kill() {
	cmd, _ := p.cmd.(*exec.Cmd)
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := cmd.Process.Kill(); err == nil {
		p.log.Warnf("App %s did not stop in time and was killed", p.appName)
	}
}

// signalStop delivers the stop signal to an external app: SIGINT on POSIX, an
// IPC shutdown message on Windows. No-op for in-process apps (nil cmd).
func (p *Proc) signalStop() error {
	cmd, _ := p.cmd.(*exec.Cmd)
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if runtime.GOOS != "windows" {
		if err := cmd.Process.Signal(os.Interrupt); !errors.Is(err, os.ErrProcessDone) {
			return err
		}
		return nil
	}
	p.ipcServerWg.Wait()
	if srv, ok := p.ipcServer.(*ipc.Server); ok && srv != nil {
		return srv.Write(skyenv.IPCShutdownMessageType, []byte(""))
	}
	return nil
}

// closeIPCServer closes the Windows IPC server if one is running.
func (p *Proc) closeIPCServer() {
	if srv, ok := p.ipcServer.(*ipc.Server); ok && srv != nil {
		srv.Close()
	}
}

// startExternal starts the app as a separate OS process.
func (p *Proc) startExternal() error {
	cmd, _ := p.cmd.(*exec.Cmd)

	// Lifecycle context, canceled on teardown (Stop -> appCancelCtx, and the
	// deferred m.Stop in the goroutine below). Mirrors startInProcess so the
	// readyCh waiter can wake on teardown instead of leaking when an external
	// app dies before it ever reports Running.
	p.appCtx, p.appCancelCtx = context.WithCancel(context.Background()) //nolint:gosec

	if err := cmd.Start(); err != nil {
		if p.cmdStderr != nil {
			_ = p.cmdStderr.Close() //nolint:errcheck
		}
		p.waitMx.Unlock()
		return err
	}

	waitErrCh := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		if errors.Is(err, exec.ErrWaitDelay) {
			err = nil // the app itself ended well
		}
		waitErrCh <- err
	}()

	go func() {
		defer p.ended()
		defer p.waitMx.Unlock()
		defer p.appCancelCtx()
		defer p.ipcServerDone()

		select {
		case <-p.connCh:
		case p.waitErr = <-waitErrCh:
			p.connOnce.Do(func() { close(p.connCh) })
			return
		}

		if !p.AwaitConn() {
			_ = cmd.Process.Kill() //nolint:errcheck
			return
		}

		go p.discStartWhenReady()
		defer p.discStop()

		if err := p.startWindowsIPCServer(); err != nil {
			p.log.WithError(err).Error("Failed to start the IPC server.")
			_ = cmd.Process.Kill() //nolint:errcheck
			return
		}

		p.waitErr = <-waitErrCh
		p.connsClose()
	}()

	return nil
}
