//go:build !windows && !(js && wasm)

package pty

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCommandNameResolve(t *testing.T) {
	if got := commandNameResolve("/usr/bin/env"); got != "/usr/bin/env" {
		t.Fatalf("a named command changed to %q", got)
	}
	got := commandNameResolve(DefaultCmd)
	if _, err := os.Stat(got); err != nil {
		t.Fatalf("the default shell resolved to %q, which does not exist: %v", got, err)
	}
}

func TestPtyStartDefaultIsLoginShell(t *testing.T) {
	session := NewPty()
	if err := session.Start(DefaultCmd, nil, nil, []string{"PS1=", "ENV="}); err != nil {
		t.Fatal(err)
	}
	defer session.Stop() //nolint:errcheck
	if _, err := session.Write([]byte("echo shell=$0; exit\n")); err != nil {
		t.Fatal(err)
	}
	want := "shell=-" + filepath.Base(commandNameResolve(DefaultCmd))
	var seen strings.Builder
	deadline := time.Now().Add(20 * time.Second)
	buffer := make([]byte, 4096)
	for time.Now().Before(deadline) && !strings.Contains(seen.String(), want) {
		n, err := session.Read(buffer)
		seen.Write(buffer[:n])
		if err != nil {
			break
		}
	}
	if !strings.Contains(seen.String(), want) {
		t.Fatalf("want %q in the shell output, got %q", want, seen.String())
	}
}
