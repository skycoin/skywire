//go:build windows && !tinygo

// Package hostservice pkg/hostservice/run_windows.go c2-vis-service
package hostservice

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skywireconfig/skyenvfile"
)

// Started reports whether the Windows service manager started this process.
var Started = sync.OnceValue(func() bool {
	service, err := svc.IsWindowsService()
	return err == nil && service
})

// LogPath is the log of the service.
func LogPath() string {
	return filepath.Join(filepath.FromSlash(skyenv.SkywirePath), "local", "logs", "skywire_service.log")
}

// Prepare sets the folder and the log of a process the Windows service manager started.
func Prepare() error {
	if !Started() {
		return nil
	}
	if err := os.Chdir(skyenv.SkywirePath); err != nil {
		return err
	}
	if os.Getenv(skyenvfile.SKYENVVar) == "" {
		if err := os.Setenv(skyenvfile.SKYENVVar, skyenvfile.DefaultPath()); err != nil {
			return err
		}
	}
	return logOpen(LogPath())
}

// Run calls run, and ends it when the Windows service manager asks for it. It waits while
// another visor, such as one started with the icon, answers at visorAddr.
func Run(visorAddr string, run func(context.Context) error) error {
	logoffIgnore()
	return svc.Run(Name, visorService{visorAddr: visorAddr, run: run})
}

// logoffIgnore keeps the logoff of any user from ending the service. The Go runtime
// makes a SIGTERM of it.
func logoffIgnore() {
	const logoffEvent, shutdownEvent = 5, 6
	callback := windows.NewCallback(func(event uintptr) uintptr {
		if event == logoffEvent || event == shutdownEvent {
			return 1
		}
		return 0
	})
	set := windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler")
	if ok, _, err := set.Call(callback, 1); ok == 0 {
		fmt.Fprintln(os.Stderr, "SetConsoleCtrlHandler:", err) //nolint:errcheck
	}
}

// visorService runs the visor for the service manager.
type visorService struct {
	visorAddr string
	run       func(context.Context) error
}

// Execute runs the visor until the service manager asks for a stop. An end that was not
// asked for gives an exit code, so that the service manager starts the service again.
func (s visorService) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ended := make(chan error, 1)
	go func() {
		otherVisorWait(ctx, s.visorAddr)
		if ctx.Err() != nil {
			ended <- nil
			return
		}
		ended <- s.run(ctx)
	}()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	// The service runs again after an update, also after one that failed and was undone.
	go func() {
		if err := trayResume(); err != nil {
			fmt.Fprintln(os.Stderr, "the tray icons were not opened again:", err) //nolint:errcheck
		}
	}()
	for {
		select {
		case err := <-ended:
			fmt.Fprintln(os.Stderr, "the visor ended by itself:", err) //nolint:errcheck
			return true, 1
		case request := <-requests:
			switch request.Cmd {
			case svc.Interrogate:
				status <- request.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending, WaitHint: uint32(stopTimeout / time.Millisecond)}
				cancel()
				select {
				case err := <-ended:
					fmt.Fprintln(os.Stderr, "the visor stopped:", err) //nolint:errcheck
				case <-time.After(stopTimeout):
					fmt.Fprintln(os.Stderr, "the visor did not stop in", stopTimeout) //nolint:errcheck
				}
				return false, 0
			}
		}
	}
}

func stdRedirect(file *os.File) error {
	return errors.Join(
		windows.SetStdHandle(windows.STD_OUTPUT_HANDLE, windows.Handle(file.Fd())),
		windows.SetStdHandle(windows.STD_ERROR_HANDLE, windows.Handle(file.Fd())))
}
