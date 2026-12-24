// Copyright 2026 The Libc Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build linux && (amd64 || arm64 || loong64 || ppc64le || s390x || riscv64 || 386 || arm)

package libc // import "modernc.org/libc"

// The hooks of musl's exit functions for SetExitUnwind, see exit_unwind.go.

// ___exit_unwind is called first by _Exit, see
// internal/overlay/musl/src/exit/_Exit.c.
func ___exit_unwind(tls *TLS, code int32) {
	if tls != nil && tls.exitUnwind {
		panic(ExitError{Status: code})
	}
}

// ___quick_exit_unwind is called first by quick_exit, see
// internal/overlay/musl/src/exit/quick_exit.c.
func ___quick_exit_unwind(tls *TLS, code int32) {
	if tls != nil && tls.exitUnwind {
		tls.runExitHandlers(&tls.atQuickExit)
		panic(ExitError{Status: code})
	}
}

// ___at_quick_exit_unwind is called first by at_quick_exit, see
// internal/overlay/musl/src/exit/at_quick_exit.c.
func ___at_quick_exit_unwind(tls *TLS, f uintptr) int32 {
	if tls != nil && tls.exitUnwind {
		tls.atQuickExit = append(tls.atQuickExit, f)
		return 1
	}

	return 0
}
