//go:build !js

// Package commands cmd/cx/commands/appscreen.go c4-app-cx
package commands

import (
	"net"
	"sync"
	"time"
)

// The size of an appScreen. A connection carries no size, so it is fixed.
const (
	appScreenColumns = 80
	appScreenRows    = 24
)

// appScreenKeysMaximum is how many typed bytes wait for the program.
const appScreenKeysMaximum = 4096

// appScreenWriteTimeout is how long a viewer may stop reading before it is
// cut off, so it does not hold the program.
const appScreenWriteTimeout = 2 * time.Second

// appScreen is the terminal of a CX app: a loopback TCP port that
// `skywire cli util nc --raw` connects a real terminal to. The newest viewer
// has the screen. The program runs on when nobody looks.
type appScreen struct {
	listener net.Listener
	mu       sync.Mutex
	viewer   net.Conn
	keys     []byte
}

func appScreenListen(address string) (*appScreen, error) {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	screen := &appScreen{listener: listener}
	go screen.viewersAccept()
	return screen, nil
}

// Close ends the port and the viewer.
func (screen *appScreen) Close() {
	screen.listener.Close() //nolint:errcheck,gosec
	screen.mu.Lock()
	defer screen.mu.Unlock()
	if screen.viewer != nil {
		screen.viewer.Close() //nolint:errcheck,gosec
		screen.viewer = nil
	}
}

// viewerClose cuts off the viewer and drops the keys it typed.
func (screen *appScreen) viewerClose() {
	screen.mu.Lock()
	defer screen.mu.Unlock()
	screen.keys = screen.keys[:0]
	if screen.viewer != nil {
		screen.viewer.Close() //nolint:errcheck,gosec
		screen.viewer = nil
	}
}

func (screen *appScreen) viewersAccept() {
	for {
		viewer, err := screen.listener.Accept()
		if err != nil {
			return
		}
		screen.mu.Lock()
		if screen.viewer != nil {
			screen.viewer.Close() //nolint:errcheck,gosec
		}
		screen.viewer = viewer
		// The program set up its screen before this terminal came: the
		// alternate screen, no cursor and no line wrap. Ctrl-L makes it draw
		// everything again.
		screen.viewerWrite([]byte("\x1b[?1049h\x1b[?25l\x1b[?7l\x1b[0m\x1b[2J"))
		screen.keys = append(screen.keys[:0], '\f')
		screen.mu.Unlock()
		go screen.viewerRead(viewer)
	}
}

func (screen *appScreen) viewerRead(viewer net.Conn) {
	buffer := make([]byte, 256)
	for {
		count, err := viewer.Read(buffer)
		screen.mu.Lock()
		current := screen.viewer == viewer
		if current && len(screen.keys)+count <= appScreenKeysMaximum {
			screen.keys = append(screen.keys, buffer[:count]...)
		}
		if current && err != nil {
			screen.viewer = nil
		}
		screen.mu.Unlock()
		if err != nil || !current {
			viewer.Close() //nolint:errcheck,gosec
			return
		}
	}
}

// viewerWrite writes to the viewer, if any. The caller holds mu.
func (screen *appScreen) viewerWrite(sequence []byte) {
	if screen.viewer == nil {
		return
	}
	screen.viewer.SetWriteDeadline(time.Now().Add(appScreenWriteTimeout)) //nolint:errcheck,gosec
	if _, err := screen.viewer.Write(sequence); err != nil {
		screen.viewer.Close() //nolint:errcheck,gosec
		screen.viewer = nil
	}
}

// ScreenSizeGet implements terminal.Screen.
func (screen *appScreen) ScreenSizeGet() (columns int32, rows int32) {
	return appScreenColumns, appScreenRows
}

// ScreenWrite implements terminal.Screen.
func (screen *appScreen) ScreenWrite(sequence []byte) {
	screen.mu.Lock()
	defer screen.mu.Unlock()
	screen.viewerWrite(sequence)
}

// ScreenRawSet implements terminal.Screen. The viewer sends raw keys.
func (screen *appScreen) ScreenRawSet(bool) bool { return true }

// ScreenInputRead implements terminal.Screen.
func (screen *appScreen) ScreenInputRead(buffer []byte) int {
	screen.mu.Lock()
	defer screen.mu.Unlock()
	count := copy(buffer, screen.keys)
	screen.keys = screen.keys[:copy(screen.keys, screen.keys[count:])]
	return count
}
