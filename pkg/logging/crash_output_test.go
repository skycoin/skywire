package logging

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

const crashOutputChildEnv = "SKYWIRE_CRASH_OUTPUT_CHILD"

// TestCrashOutputToKeepsGoroutineTrace runs a child that panics on a goroutine
// under GOTRACEBACK=none, the value the runtime forces on a binary with file
// capabilities. Plain SetCrashOutput records two lines; CrashOutputTo records
// the panicking goroutine's stack.
func TestCrashOutputToKeepsGoroutineTrace(t *testing.T) {
	for _, tc := range []struct {
		mode      string
		wantTrace bool
	}{
		{mode: "plain", wantTrace: false},
		{mode: "fixed", wantTrace: true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			crashPath := filepath.Join(t.TempDir(), "crash.log")
			cmd := exec.Command(os.Args[0], "-test.run=^TestCrashOutputChild$") //nolint:gosec
			cmd.Env = append(os.Environ(), "GOTRACEBACK=none", crashOutputChildEnv+"="+tc.mode+":"+crashPath)
			if err := cmd.Run(); err == nil {
				t.Fatal("child exited cleanly, want a crash")
			}
			out, err := os.ReadFile(crashPath) //nolint:gosec
			if err != nil {
				t.Fatal(err)
			}
			text := string(out)
			if !strings.Contains(text, "panic: crash output test") {
				t.Fatalf("crash file lacks the panic line:\n%s", text)
			}
			gotTrace := strings.Contains(text, "goroutine ") && strings.Contains(text, "crashOutputPanicOnGoroutine")
			if gotTrace != tc.wantTrace {
				t.Fatalf("goroutine trace present = %v, want %v:\n%s", gotTrace, tc.wantTrace, text)
			}
		})
	}
}

// TestCrashOutputChild is the crashing child of TestCrashOutputToKeepsGoroutineTrace.
func TestCrashOutputChild(t *testing.T) {
	spec := os.Getenv(crashOutputChildEnv)
	if spec == "" {
		t.Skip("run only as the child of TestCrashOutputToKeepsGoroutineTrace")
	}
	mode, crashPath, _ := strings.Cut(spec, ":")
	if strings.HasPrefix(mode, "stderr-") {
		crashPath = filepath.Join(crashPath, "crash.log")
	}
	f, err := os.Create(crashPath) //nolint:gosec
	if err != nil {
		t.Fatal(err)
	}
	switch mode {
	case "fixed":
		err = CrashOutputTo(f)
	case "stderr-and-file", "stderr-only":
		var stderr *os.File
		if stderr, err = os.Create(filepath.Join(filepath.Dir(crashPath), "stderr.log")); err != nil { //nolint:gosec
			t.Fatal(err)
		}
		if mode == "stderr-and-file" {
			if err = CrashOutputTo(f); err != nil {
				t.Fatal(err)
			}
		}
		err = CrashOutputStderr(stderr)
	default:
		err = debug.SetCrashOutput(f, debug.CrashOptions{})
	}
	if err != nil {
		t.Fatal(err)
	}
	block := make(chan struct{})
	go crashOutputPanicOnGoroutine()
	<-block
}

func crashOutputPanicOnGoroutine() {
	panic("crash output test")
}

// TestCrashOutputStderrNotTerminal checks which file keeps a crash while fd 2
// is captured and the process's own stderr is not a terminal: the crash file
// when one is set, else that stderr.
func TestCrashOutputStderrNotTerminal(t *testing.T) {
	for _, mode := range []string{"stderr-and-file", "stderr-only"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			cmd := exec.Command(os.Args[0], "-test.run=^TestCrashOutputChild$") //nolint:gosec
			cmd.Env = append(os.Environ(), crashOutputChildEnv+"="+mode+":"+dir)
			if err := cmd.Run(); err == nil {
				t.Fatal("child exited cleanly, want a crash")
			}
			want, other := "crash.log", "stderr.log"
			if mode == "stderr-only" {
				want, other = other, want
			}
			if out, _ := os.ReadFile(filepath.Join(dir, want)); !strings.Contains(string(out), "panic: crash output test") { //nolint:errcheck,gosec
				t.Fatalf("%s lacks the panic:\n%s", want, out)
			}
			if out, _ := os.ReadFile(filepath.Join(dir, other)); strings.Contains(string(out), "panic: crash output test") { //nolint:errcheck,gosec
				t.Fatalf("%s got the panic too", other)
			}
		})
	}
}
