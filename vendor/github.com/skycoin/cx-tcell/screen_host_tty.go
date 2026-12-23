package cxtcell

import (
	"errors"
	"io"
	"sync"
	"time"

	"github.com/gdamore/tcell/v3"
	terminal "github.com/skycoin/skycoin-cx/t0-cx-library-terminal"
)

// screenHostPollInterval is how often screenHostTty looks for keys and for a
// new size, as a terminal.Screen gives both without waiting.
const screenHostPollInterval = 10 * time.Millisecond

// screenHostTty is the screen the host gave a program as the tty of a tcell
// screen.
type screenHostTty struct {
	screenHostTtyScreen terminal.Screen

	screenHostTtyLock    sync.Mutex
	screenHostTtyStopped bool
	screenHostTtyResized chan<- bool
}

func (tty *screenHostTty) Start() error {
	if !tty.screenHostTtyScreen.ScreenRawSet(true) {
		return errors.New("the screen of the program has no raw keys")
	}
	tty.screenHostTtyLock.Lock()
	defer tty.screenHostTtyLock.Unlock()
	tty.screenHostTtyStopped = false
	return nil
}

func (tty *screenHostTty) Stop() error {
	tty.screenHostTtyScreen.ScreenRawSet(false)
	return nil
}

// Drain ends the wait of Read.
func (tty *screenHostTty) Drain() error {
	tty.screenHostTtyLock.Lock()
	defer tty.screenHostTtyLock.Unlock()
	tty.screenHostTtyStopped = true
	return nil
}

func (tty *screenHostTty) Close() error { return tty.Drain() }

func (tty *screenHostTty) NotifyResize(resized chan<- bool) {
	tty.screenHostTtyLock.Lock()
	defer tty.screenHostTtyLock.Unlock()
	tty.screenHostTtyResized = resized
}

func (tty *screenHostTty) WindowSize() (tcell.WindowSize, error) {
	columns, rows := tty.screenHostTtyScreen.ScreenSizeGet()
	return tcell.WindowSize{Width: int(columns), Height: int(rows)}, nil
}

// Read waits for keys and reports a new size of the screen meanwhile.
func (tty *screenHostTty) Read(keys []byte) (int, error) {
	columns, rows := tty.screenHostTtyScreen.ScreenSizeGet()
	for {
		tty.screenHostTtyLock.Lock()
		stopped, resized := tty.screenHostTtyStopped, tty.screenHostTtyResized
		tty.screenHostTtyLock.Unlock()
		if stopped {
			return 0, io.EOF
		}
		if count := tty.screenHostTtyScreen.ScreenInputRead(keys); count > 0 {
			return count, nil
		}
		if columnsNow, rowsNow := tty.screenHostTtyScreen.ScreenSizeGet(); resized != nil && (columnsNow != columns || rowsNow != rows) {
			columns, rows = columnsNow, rowsNow
			select {
			case resized <- true:
			default:
			}
		}
		time.Sleep(screenHostPollInterval)
	}
}

func (tty *screenHostTty) Write(sequence []byte) (int, error) {
	tty.screenHostTtyScreen.ScreenWrite(sequence)
	return len(sequence), nil
}
