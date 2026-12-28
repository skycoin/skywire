//go:build darwin

// Package hostservice pkg/hostservice/user_darwin.go c2-vis-service
package hostservice

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// userFolder holds the skywire.conf and the log of the service of the current user.
func userFolder() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	folder := filepath.Join(base, "Skywire")
	return folder, os.MkdirAll(folder, 0o700)
}

// userStopContext returns a context that ends when launchd stops the service.
func userStopContext() (context.Context, func(), error) {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	return ctx, cancel, nil
}

func visorProcess() *syscall.SysProcAttr { return nil }

func visorStop(visor *os.Process) error { return visor.Signal(syscall.SIGTERM) }

func stdRedirect(file *os.File) error {
	if err := unix.Dup2(int(file.Fd()), 1); err != nil { //nolint:gosec
		return err
	}
	return unix.Dup2(int(file.Fd()), 2) //nolint:gosec
}
