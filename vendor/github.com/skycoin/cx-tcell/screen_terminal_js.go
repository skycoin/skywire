//go:build js

package cxtcell

import (
	"errors"
	"time"

	"github.com/0magnet/bottle/proc"
	"github.com/gdamore/tcell/v3"
)

// The terminal bottle's proc gave this process, as websh does for a program
// run from its prompt. proc.Term must run during package initialization.
var screenProcTerminal, screenProcTerminalFound = proc.Term()

// screenProcTty is the proc terminal as the tty of a tcell screen.
type screenProcTty struct {
	terminal *proc.Terminal
	resized  chan<- bool
}

func (t *screenProcTty) Start() error { t.terminal.SetRaw(true); return nil }
func (t *screenProcTty) Stop() error  { t.terminal.SetRaw(false); return nil }
func (t *screenProcTty) Drain() error { return nil }
func (t *screenProcTty) Close() error { t.terminal.SetRaw(false); return nil }

func (t *screenProcTty) NotifyResize(resized chan<- bool) { t.resized = resized }

func (t *screenProcTty) WindowSize() (tcell.WindowSize, error) {
	columns, rows := t.terminal.Size()
	return tcell.WindowSize{Width: columns, Height: rows}, nil
}

func (t *screenProcTty) Read(p []byte) (int, error)  { return t.terminal.Read(p) }
func (t *screenProcTty) Write(p []byte) (int, error) { return t.terminal.Write(p) }

// screenTerminalNew returns a screen on the proc terminal.
func screenTerminalNew() (tcell.Screen, error) {
	if !screenProcTerminalFound {
		return nil, errors.New("no terminal: run the program from the desk shell")
	}
	tty := &screenProcTty{terminal: screenProcTerminal}
	screenProcTerminal.OnResize(func(int, int) {
		if tty.resized != nil {
			select {
			case tty.resized <- true:
			default:
			}
		}
	})
	return tcell.NewTerminfoScreenFromTty(tty)
}

// screenPaintYield gives the page's thread back for a moment, as a program
// on the page only lets the browser paint when every goroutine blocks. The
// Go reference, termanim tetris Play, sleeps the same millisecond per frame.
func screenPaintYield(simulated bool) {
	if !simulated {
		time.Sleep(time.Millisecond)
	}
}
