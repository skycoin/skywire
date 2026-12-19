//go:build unix

package glterm

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/0magnet/xterm-go/vt"
	"github.com/creack/pty"
)

// hangupSignal is what Close sends a session's program.
var hangupSignal os.Signal = syscall.SIGHUP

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

// ptyFile is the session's pty master, or nil for a TabStream's session.
func (s *Session) ptyFile() *os.File {
	f, _ := s.pty.(*os.File) //nolint:errcheck // nil is the answer for a stream
	return f
}
