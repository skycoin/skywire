//go:build !windows && !(js && wasm)

package pty

import (
	"os"
	"testing"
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
