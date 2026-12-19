//go:build linux

package pty

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// The default command runs ShellInProcess on the pty's terminal, a typed
// Ctrl+C reaches it as a signal, and a named command still runs the program.
func TestShellInProcess(t *testing.T) {
	started := make(chan []string, 1)
	ShellInProcess = func(tty *os.File, sig <-chan os.Signal, env []string) int {
		started <- env
		fmt.Fprint(tty, "in-process ready\n") //nolint:errcheck
		line, err := bufio.NewReader(tty).ReadString('\n')
		if err != nil {
			return 1
		}
		fmt.Fprintf(tty, "got %s", line) //nolint:errcheck
		select {
		case s := <-sig:
			fmt.Fprintf(tty, "signal %v\n", s) //nolint:errcheck
		case <-time.After(5 * time.Second):
		}
		return 0
	}
	defer func() { ShellInProcess = nil }()

	session := NewPty()
	if err := session.Start(DefaultCmd, nil, &WinSize{Cols: 80, Rows: 24}, []string{"TERM=dumb"}); err != nil {
		t.Fatal(err)
	}
	defer session.Stop() //nolint:errcheck
	if env := <-started; len(env) != 1 || env[0] != "TERM=dumb" {
		t.Fatalf("the shell got env %q", env)
	}
	if _, err := session.Write([]byte("hello\r")); err != nil {
		t.Fatal(err)
	}
	readUntil(t, session, "got hello")
	if _, err := session.Write([]byte{3}); err != nil {
		t.Fatal(err)
	}
	readUntil(t, session, "signal interrupt")

	named := NewPty()
	if err := named.Start("/bin/sh", []string{"-c", "echo named-ran"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	defer named.Stop() //nolint:errcheck
	readUntil(t, named, "named-ran")
}

func readUntil(t *testing.T, s *Pty, want string) string {
	t.Helper()
	var out strings.Builder
	buf := make([]byte, 1024)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		n, err := s.Read(buf)
		out.Write(buf[:n])
		if strings.Contains(out.String(), want) {
			return out.String()
		}
		if err != nil {
			break
		}
	}
	t.Fatalf("no %q in %q", want, out.String())
	return ""
}
