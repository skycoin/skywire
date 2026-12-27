//go:build android && cgo

// Package commands cmd/skywire/commands/sh_window_android.go c4-vis-cli
package commands

import (
	"net"
	"net/url"
	"os"
	"time"

	"github.com/0magnet/gio/app"
	_ "github.com/0magnet/gio/app/permission/foreground"   // declares the service in the APK
	_ "github.com/0magnet/gio/app/permission/networkstate" // lets the app follow the network
	"github.com/0magnet/websh/console"

	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// foregroundStop ends the foreground service keepRunning started.
var foregroundStop func()

// Android stops an app soon after it leaves the screen, and a visor or shell
// in it with it, unless a foreground service holds the process.
func init() {
	keepRunning = func() {
		androidDeviceExport()
		foregroundStop, _ = app.StartForeground(app.ForegroundOptions{Title: "Skywire", Text: "skywire sh is running"}) //nolint:errcheck // without it the app still runs while in front
		go followNetwork()
		go allFilesAskOnce()
	}
	launcherShortcutOpen = launcherShortcutRun
	documentsProviderStart()
	androidCommandsAdd()
	pty.ShellInProcess = ptyShellRun
}

// ptyShellRun is the default shell of a remote pty session, websh in process, as there is
// no skywire binary for /system/bin/sh to run.
func ptyShellRun(tty *os.File, sig <-chan os.Signal, env []string) int {
	opt := shConsoleOptions()
	opt.In, opt.Out, opt.Signals = tty, tty, sig
	opt.Env = append([]string{"TERM=xterm-256color", "COLORTERM=truecolor"}, env...)
	code, _ := console.Run(opt) //nolint:errcheck // the session shows its own errors
	return code
}

// networkRetry is how often an undelivered report is offered again, for
// a visor that is not up yet.
const networkRetry = 10 * time.Second

// followNetwork passes system network reports to the visor, covering network moves it
// cannot see and the metered flag for mobile data.
func followNetwork() {
	reports := make(chan app.NetworkInfo, 1)
	if _, err := app.WatchNetwork(func(i app.NetworkInfo) {
		select {
		case old := <-reports:
			i.Moved = i.Moved || old.Moved
		default:
		}
		reports <- i
	}); err != nil {
		return
	}
	var pending *app.NetworkInfo
	tick := time.NewTicker(networkRetry)
	defer tick.Stop()
	for {
		select {
		case i := <-reports:
			if pending != nil {
				i.Moved = i.Moved || pending.Moved
			}
			pending = &i
		case <-tick.C:
		}
		if pending != nil && tellVisor(*pending) == nil {
			pending = nil
		}
	}
}

func tellVisor(i app.NetworkInfo) error {
	conn, err := net.DialTimeout("tcp", clirpc.DefaultRPCAddr, 5*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close() //nolint:errcheck
	ev := visorapi.NetworkEvent{Event: "changed", Interface: i.Interface, Source: "android"}
	if i.Moved {
		ev.Event = "moved"
	}
	if i.MeteredKnown {
		m := i.Metered
		ev.Metered = &m
	}
	rc := visorapi.NewRPCClient(logging.MustGetLogger("network_watch"), conn, visorapi.RPCPrefix, 10*time.Second)
	return rc.NetworkEvent(ev)
}

// The launcher shortcuts, as the Makefile's -shortcuts names them. Each opens
// the app with gio-shortcut://<id>.
const (
	launcherShortcutVisorRestart = "visor-restart"
	launcherShortcutVisorStop    = "visor-stop"
)

// launcherShortcutRun handles Restart and Stop shortcuts. Stop closes the window, not
// exits, or Android relaunches the activity with the same shortcut.
func launcherShortcutRun(u *url.URL) (windowClose bool) {
	if u.Scheme != "gio-shortcut" {
		return false
	}
	logging.MustGetLogger("launcher_shortcut").WithField("shortcut", u.Host).Info("Launcher shortcut chosen.")
	switch u.Host {
	case launcherShortcutVisorRestart:
		_ = visorRPCCall(func(rc visorapi.API) error { return rc.Reload() }) //nolint:errcheck // a visor that is not up yet starts on its own
	case launcherShortcutVisorStop:
		_ = visorRPCCall(func(rc visorapi.API) error { return rc.Shutdown() }) //nolint:errcheck // ending the app stops a visor that did not answer
		go launcherShortcutExitAfterClose()
		return true
	}
	return false
}

// visorRPCCall runs call against the visor in this process.
func visorRPCCall(call func(rc visorapi.API) error) error {
	conn, err := net.DialTimeout("tcp", clirpc.DefaultRPCAddr, 5*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close() //nolint:errcheck
	return call(visorapi.NewRPCClient(logging.MustGetLogger("launcher_shortcut"), conn, visorapi.RPCPrefix, 30*time.Second))
}

// launcherShortcutExitWait is how long Stop waits for the window to close. Exiting with
// the activity on top makes Android restart it in a loop.
const launcherShortcutExitWait = 3 * time.Second

// launcherShortcutExitAfterClose ends the foreground service and process after the window
// closes, or the service would hold an empty process open.
func launcherShortcutExitAfterClose() {
	time.Sleep(launcherShortcutExitWait)
	if foregroundStop != nil {
		foregroundStop()
	}
	os.Exit(0)
}
