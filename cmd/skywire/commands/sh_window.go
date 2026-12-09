//go:build unix && !ios && !tinygo && !(android && !cgo)

// Package commands cmd/skywire/commands/sh_window.go c4-vis-cli
package commands

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	"image/png"
	"net/url"
	"os"
	"sync"

	"github.com/0magnet/progterm/glterm"
	"github.com/0magnet/websh/childtty"
	"github.com/0magnet/websh/console"

	"github.com/skycoin/skywire/pkg/cmdutil"
)

// windowIconPNG is the icon the Linux packages install as skywire.png, so the
// window's own icon matches the panel's.
//
//go:embed sh_window_icon.png
var windowIconPNG []byte

// windowIcon is the window's icon, or nil if it cannot be decoded.
func windowIcon() image.Image {
	img, err := png.Decode(bytes.NewReader(windowIconPNG))
	if err != nil {
		return nil
	}
	return img
}

// keepRunning, where set, keeps the process running while the window is not in
// front: on Android, a foreground service.
var keepRunning func()

// launcherShortcutOpen, where set, acts on a URL the system asks the app to
// open: on Android, the launcher shortcuts the Makefile declares. Returning
// true closes the window.
var launcherShortcutOpen func(u *url.URL) (windowClose bool)

// runWindow opens a window whose tabs each run websh with opt, and returns
// when it closes. The first tab, and one more for each after the first, starts
// by running a command line of tabs; a tab opened later is a plain shell.
func runWindow(opt console.Options, font string, tabs []string) error {
	if keepRunning != nil {
		keepRunning()
	}
	opt.Run = "" // each tab has its own, from tabs
	// A full-screen command draws on its tab, which is not the process's /dev/tty.
	childtty.Terminal = func() *os.File {
		if f, ok := cmdutil.Stdin().(*os.File); ok && f != os.Stdin {
			return f
		}
		return nil
	}
	// Once a tab is open, the process's own stdout and stderr show in the
	// first tab, and the terminal that started the window sees none of it.
	var capture *stdioCapture
	var captureStart sync.Once
	windowOpened := false
	tabOpen := func(tty *os.File, firstTab bool) (tabClose func()) {
		captureStart.Do(func() {
			windowOpened = true
			c, err := stdioCaptureStart()
			if err != nil {
				fmt.Fprintln(os.Stderr, "skywire sh: the window cannot show this process's output:", err) //nolint:errcheck
				return
			}
			capture = c
		})
		if capture == nil {
			return func() {}
		}
		capture.tabAdd(tty, firstTab)
		return func() { capture.tabRemove(tty) }
	}
	shell := func(o console.Options, firstTab bool) func(tty *os.File, sig <-chan os.Signal) int {
		return func(tty *os.File, sig <-chan os.Signal) int {
			defer tabOpen(tty, firstTab)()
			o.In, o.Out, o.Signals = tty, tty, sig
			o.Env = []string{"TERM=xterm-256color", "COLORTERM=truecolor", "TERM_PROGRAM=skywire"}
			code, _ := console.Run(o) //nolint:errcheck // a tab shows its own errors
			return code
		}
	}
	var first sync.Once
	gopt := glterm.Options{Title: "skywire", Icon: windowIcon(), Font: font, OpenURL: launcherShortcutOpen, Run: func(tty *os.File, sig <-chan os.Signal) int {
		o := opt
		firstTab := false
		first.Do(func() {
			firstTab = true
			if len(tabs) > 0 {
				o.Run = tabs[0]
			}
		})
		return shell(o, firstTab)(tty, sig)
	}}
	for i := 1; i < len(tabs); i++ {
		o := opt
		o.Run = tabs[i]
		gopt.Tabs = append(gopt.Tabs, glterm.Tab{Run: shell(o, false)})
	}
	err := openWindow(gopt)
	captureStart.Do(func() {}) // orders the reads below after a tab's start
	if !windowOpened && err != nil {
		return windowOpenError{err}
	}
	if capture != nil {
		capture.stop()
	}
	return err
}
