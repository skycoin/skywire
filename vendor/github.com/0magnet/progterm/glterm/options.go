package glterm

import (
	"image"
	"net/url"
	"os"
)

// Options configure Run.
type Options struct {
	// Shell and Args are the program the window runs.
	Shell string
	Args  []string
	// Run, when set, runs in this process in place of Shell, on a pty of its
	// own (StartFunc), in the first tab and each tab opened after it.
	Run func(tty *os.File, sig <-chan os.Signal) int
	// RunStream, when set, runs in this process in place of Shell and Run,
	// with no pty (StartStream), as in a browser, where there are none.
	RunStream func(t *TabStream, sig <-chan os.Signal) int
	// Font is the font, "Family Size" as GTK names one ("DejaVu Sans Mono 10").
	// Empty means the desktop terminal's (DesktopFont), and Go Mono where
	// there is none or it cannot be loaded.
	Font string
	// FontPt, when set, is the font size in points in place of Font's.
	FontPt float64
	// Cols and Rows are the size a window opens at, in cells. Zero means 100
	// by 30, made smaller where the screen is.
	Cols, Rows int
	// ScrollBar puts a scroll bar on the terminal's right edge. x11term sets it,
	// and gioterm on a desktop, where no finger scrolls the text itself.
	ScrollBar bool
	// Title is the window's title. Empty means progterm.
	Title string
	// Icon, when set, is the window's icon, given to the window manager at
	// the sizes it draws icons in.
	Icon image.Image
	// Tabs are more programs a window with tabs opens beside the first.
	Tabs []Tab
	// OpenURL, when set, is called for each URL the system asks the app to
	// open, such as an Android launcher shortcut. It runs on its own goroutine,
	// and returning true closes the window, which ends the program.
	OpenURL func(u *url.URL) (windowClose bool)
}

// Tab is a program a tab runs: RunStream or Run in this process, or else
// Shell, where an empty Shell is the Options' own.
type Tab struct {
	Title     string
	Shell     string
	Args      []string
	Run       func(tty *os.File, sig <-chan os.Signal) int
	RunStream func(t *TabStream, sig <-chan os.Signal) int
}
