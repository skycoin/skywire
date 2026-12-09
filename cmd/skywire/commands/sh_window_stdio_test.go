//go:build unix && !ios && !tinygo && !(android && !cgo)

package commands

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// stdioCaptureTestStderr puts a file on fd 2 for the test, as the terminal
// that started the window, and returns a reader of what reaches it.
func stdioCaptureTestStderr(t *testing.T) func() string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stderr")
	f, err := os.Create(path) //nolint:gosec
	if err != nil {
		t.Fatal(err)
	}
	saved, err := unix.Dup(2)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Dup2(int(f.Fd()), 2); err != nil { //nolint:gosec
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = unix.Dup2(saved, 2) //nolint:errcheck
		_ = unix.Close(saved)   //nolint:errcheck
		_ = f.Close()           //nolint:errcheck
	})
	return func() string {
		b, _ := os.ReadFile(path) //nolint:errcheck,gosec
		return string(b)
	}
}

func stdioCaptureTestReadUntil(t *testing.T, r io.Reader, want string) string {
	t.Helper()
	var got bytes.Buffer
	deadline := time.Now().Add(5 * time.Second)
	buf := make([]byte, 4096)
	for !strings.Contains(got.String(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("tab got %q, want %q in it", got.String(), want)
		}
		n, err := r.Read(buf)
		got.Write(buf[:n])
		if err != nil {
			t.Fatalf("tab read: %v after %q", err, got.String())
		}
	}
	return got.String()
}

func TestStdioCaptureToTabThenStderr(t *testing.T) {
	stderrRead := stdioCaptureTestStderr(t)
	c, err := stdioCaptureStart()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.stop)
	tabR, tabW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer tabR.Close() //nolint:errcheck
	c.tabAdd(tabW, true)

	go func() { _, _ = unix.Write(2, []byte("fd 2 from a goroutine\n")) }() //nolint:errcheck
	got := stdioCaptureTestReadUntil(t, tabR, "fd 2 from a goroutine\r\n")
	go func() { _, _ = os.Stdout.WriteString("os.Stdout line\n") }() //nolint:errcheck
	got += stdioCaptureTestReadUntil(t, tabR, "os.Stdout line\r\n")
	if strings.Contains(stderrRead(), "goroutine") {
		t.Fatalf("the starting terminal got tab output: %q", stderrRead())
	}

	// A closed tab sends output to the process's own stderr.
	_ = tabW.Close()                                       //nolint:errcheck
	_, _ = unix.Write(2, []byte("after the tab closed\n")) //nolint:errcheck
	c.stop()
	if !strings.Contains(stderrRead(), "after the tab closed\n") {
		t.Fatalf("stderr got %q, tab got %q", stderrRead(), got)
	}
	if _, err := unix.Write(2, []byte("restored\n")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderrRead(), "restored\n") {
		t.Fatalf("fd 2 not restored: %q", stderrRead())
	}
}

// TestStdioCaptureSlowTab writes far more than a pipe holds to a tab that is
// never read: the writers must not block.
func TestStdioCaptureSlowTab(t *testing.T) {
	stdioCaptureTestStderr(t)
	c, err := stdioCaptureStart()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.stop)
	tabR, tabW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	c.tabAdd(tabW, true)
	line := []byte(strings.Repeat("x", 1023) + "\n")
	written := make(chan struct{})
	go func() {
		defer close(written)
		for range 64 << 10 { // 64 MiB
			_, _ = unix.Write(2, line) //nolint:errcheck
		}
	}()
	select {
	case <-written:
	case <-time.After(30 * time.Second):
		t.Fatal("writes to fd 2 blocked behind a tab nobody reads")
	}
	c.tabRemove(tabW)
	_ = tabR.Close() //nolint:errcheck // unblocks the writer's write to the tab
	_ = tabW.Close() //nolint:errcheck
	c.stop()
}

const stdioCaptureCrashChildEnv = "SKYWIRE_STDIO_CAPTURE_CRASH_CHILD"

// TestStdioCaptureCrash crashes a child whose fd 2 is captured, with a
// traceback larger than a pipe holds. It must exit, and its traceback must
// reach the stderr it started with.
func TestStdioCaptureCrash(t *testing.T) {
	var stderr bytes.Buffer
	cmd := exec.Command(os.Args[0], "-test.run=^TestStdioCaptureCrashChild$") //nolint:gosec
	cmd.Env = append(os.Environ(), stdioCaptureCrashChildEnv+"=1", "GOTRACEBACK=all")
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case err := <-exited:
		if err == nil {
			t.Fatal("child exited cleanly, want a crash")
		}
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill() //nolint:errcheck
		t.Fatal("crashing child hung writing its traceback to the captured fd 2")
	}
	if !strings.Contains(stderr.String(), "panic: stdio capture crash test") || strings.Count(stderr.String(), "stdioCaptureCrashParked") < 1000 {
		t.Fatalf("original stderr lacks the full traceback (%d bytes)", stderr.Len())
	}
}

// TestStdioCaptureCrashChild is the crashing child of TestStdioCaptureCrash.
func TestStdioCaptureCrashChild(t *testing.T) {
	if os.Getenv(stdioCaptureCrashChildEnv) == "" {
		t.Skip("run only as the child of TestStdioCaptureCrash")
	}
	if _, err := stdioCaptureStart(); err != nil {
		t.Fatal(err)
	}
	block := make(chan struct{})
	for range 2000 {
		go stdioCaptureCrashParked(block)
	}
	time.Sleep(100 * time.Millisecond)
	go func() { panic("stdio capture crash test") }()
	<-block
}

func stdioCaptureCrashParked(block chan struct{}) { <-block }
