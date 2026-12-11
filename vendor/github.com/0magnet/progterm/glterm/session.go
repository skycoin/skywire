//go:build unix

package glterm

import (
	"errors"
	"image"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/0magnet/xterm-go/vt"
	"github.com/creack/pty"
)

// Session is a shell on a pty, with the terminal it draws on.
//
// The terminal is read and written from two goroutines — the pty's output and
// the window's input and drawing — so every use of Term goes through Lock and
// Unlock, or through the methods here, which take them.
type Session struct {
	Term *vt.Terminal

	mu   sync.Mutex
	pty  *os.File
	cmd  *exec.Cmd
	done chan struct{}
	err  error
	// hangup takes SIGHUP for a program run in this process (StartFunc), and
	// programEnded is closed when it has returned.
	hangup       chan<- os.Signal
	programEnded chan struct{}
	// commandRunning is set between a command's OSC 133 C and D marks.
	commandRunning atomic.Bool

	// surface is the TabSurface a program has open, and surfaceSize and
	// surfaceScale the tab's area for the next one.
	surfaceMu    sync.Mutex
	surface      *TabSurface
	surfaceSize  image.Point
	surfaceScale float32

	// OnChange is called, from the reading goroutine, whenever the screen
	// may have changed. OpenTab sets it under onChangeMu, as the reading
	// goroutine may already run.
	OnChange   func()
	onChangeMu sync.Mutex
}

// ProgramEndWait is how long a closed session waits for a program run in
// this process to return, as websh's does once it has ended what it runs.
const ProgramEndWait = 3 * time.Second

// Start runs shell, with args, on a pty of cols by rows.
func Start(shell string, args []string, cols, rows int) (*Session, error) {
	o := vt.NewOptions()
	o.Scrollback = 5000
	o.XTVersion = "progterm-gl"
	s := &Session{Term: vt.NewTerminal(o), done: make(chan struct{})}
	s.Term.Resize(cols, rows)

	cmd := exec.Command(shell, args...) //nolint:gosec // the user's own shell, by their flag
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}) //nolint:gosec // a window's size in cells
	if err != nil {
		return nil, err
	}
	if f, err = pollable(f); err != nil {
		cmd.Process.Kill() //nolint:errcheck,gosec // it has no terminal to run on
		cmd.Wait()         //nolint:errcheck,gosec // as above
		return nil, err
	}
	s.pty, s.cmd = f, cmd
	// What the terminal says goes to the program: typed keys, and its
	// replies to the program's queries.
	s.Term.OnData = func(d string) { s.pty.WriteString(d) } //nolint:errcheck,gosec // a closed pty ends the session on the read side
	s.commandMarksWatch()
	go s.read()
	return s, nil
}

// commandMarksWatch follows the shell's OSC 133 marks for Busy, and closes a
// TabSurface left open by a command that has ended. The handler returns false
// so the terminal's own still keeps the marks.
func (s *Session) commandMarksWatch() {
	s.Term.InputHandler().RegisterOscHandler(133, func(data string) bool {
		switch {
		case strings.HasPrefix(data, "C"):
			s.commandRunning.Store(true)
		case strings.HasPrefix(data, "A"), strings.HasPrefix(data, "B"), strings.HasPrefix(data, "D"):
			s.commandRunning.Store(false)
			s.surfaceClose()
		}
		return false
	})
}

// Busy reports whether a program runs in the session beyond a shell waiting
// at its prompt: a command between OSC 133 C and D marks, or another process
// group in front of a shell program on its pty.
func (s *Session) Busy() bool {
	select {
	case <-s.done:
		return false
	default:
	}
	if s.commandRunning.Load() {
		return true
	}
	if s.cmd == nil || s.cmd.Process == nil {
		return false
	}
	g := foregroundGroup(s.pty)
	return g > 0 && g != s.cmd.Process.Pid
}

func (s *Session) read() {
	defer close(s.done)
	defer s.surfaceClose()
	buf := make([]byte, 32*1024)
	for {
		n, err := s.pty.Read(buf)
		if n > 0 {
			s.mu.Lock()
			s.Term.Write(buf[:n])
			s.mu.Unlock()
			s.changed()
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, os.ErrClosed) {
				s.err = err
			}
			if s.cmd != nil {
				s.cmd.Wait() //nolint:errcheck,gosec // the shell's exit status is its own business
			}
			// The pty ends at once when it is closed here, before the program
			// has stopped what it runs; a window that exits then leaves orphans.
			if s.programEnded != nil {
				select {
				case <-s.programEnded:
				case <-time.After(ProgramEndWait):
				}
			}
			return
		}
	}
}

// Lock and Unlock guard Term against the reading goroutine.
func (s *Session) Lock()   { s.mu.Lock() }
func (s *Session) Unlock() { s.mu.Unlock() }

// Input is what was typed, encoded as the terminal sends it.
func (s *Session) Input(data string) {
	if data == "" {
		return
	}
	s.mu.Lock()
	s.Term.ScrollToBottom()
	s.Term.Input(data, true)
	s.mu.Unlock()
}

// Resize makes the terminal and the pty cols by rows, with the window's size
// in pixels for a program that draws pictures to fit.
func (s *Session) Resize(cols, rows, wpx, hpx int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cols == s.Term.Cols() && rows == s.Term.Rows() {
		return
	}
	s.Term.Resize(cols, rows)
	ptySizeSet(s.pty, cols, rows, wpx, hpx)
}

// Done is closed when the shell has exited.
func (s *Session) Done() <-chan struct{} { return s.done }

// Close ends the session: the shell gets a hangup, as when a terminal closes,
// and so does a program run in this process, which websh takes as the end of
// the command it runs.
func (s *Session) Close() error {
	s.surfaceClose()
	if s.cmd != nil && s.cmd.Process != nil {
		s.cmd.Process.Signal(syscall.SIGHUP) //nolint:errcheck,gosec // it may have exited
	}
	if s.hangup != nil {
		select {
		case s.hangup <- syscall.SIGHUP:
		default: // a signal is already waiting
		}
	}
	return s.pty.Close()
}

// DefaultShell is websh where it is installed, and otherwise the user's shell.
func DefaultShell() string {
	if p, err := exec.LookPath("websh"); err == nil {
		return p
	}
	if s := os.Getenv("SHELL"); s != "" {
		return s
	}
	return "/bin/sh"
}

// Paste sends pasted text to the program: line endings as Enter, and inside
// the bracketed-paste markers when the program asked for them, so a shell
// does not run a pasted line before it is looked at.
func (s *Session) Paste(text string) {
	text = strings.ReplaceAll(text, "\r\n", "\r")
	text = strings.ReplaceAll(text, "\n", "\r")
	s.mu.Lock()
	if s.Term.CoreService().DecPrivateModes.BracketedPasteMode {
		text = "\x1b[200~" + text + "\x1b[201~"
	}
	s.Term.ScrollToBottom()
	s.Term.Input(text, true)
	s.mu.Unlock()
}

// changed calls OnChange, if it is set.
func (s *Session) changed() {
	s.onChangeMu.Lock()
	f := s.OnChange
	s.onChangeMu.Unlock()
	if f != nil {
		f()
	}
}

// onChangeSet sets OnChange where the reading goroutine may already run.
func (s *Session) onChangeSet(f func()) {
	s.onChangeMu.Lock()
	s.OnChange = f
	s.onChangeMu.Unlock()
}
