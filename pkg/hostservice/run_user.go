//go:build (windows && !tinygo) || darwin

// Package hostservice pkg/hostservice/run_user.go c2-vis-service
package hostservice

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skywireconfig/skyenvfile"
)

// userRestartDelay is RestartSec of the user unit of the Linux packages.
const userRestartDelay = 20 * time.Second

// UserRun is the service of the current user. It updates the config of the user as each
// start with the icon does, and keeps a visor running until the service is stopped.
func UserRun() error {
	ctx, done, err := userStopContext()
	if err != nil {
		return err
	}
	defer done()
	folder, err := userFolder()
	if err != nil {
		return err
	}
	if err := logOpen(filepath.Join(folder, "visor.log")); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	// The config names the data folder relative to the home, as in a user unit of systemd.
	if err := os.Chdir(home); err != nil {
		return err
	}
	conf := filepath.Join(folder, "skywire.conf")
	if err := os.Setenv(skyenvfile.SKYENVVar, conf); err != nil {
		return err
	}
	configure := []string{"autoconfig", "--no-restart"}
	if _, err := os.Stat(conf); errors.Is(err, fs.ErrNotExist) {
		// The defaults of a new install, see skywire-autoconfig.bat.
		configure = append(configure, "--ishv", "--no-vpnserver")
	}
	otherVisorWait(ctx, skyenv.RPCAddr)
	if err := userCommand(exe, configure...).Run(); err != nil {
		fmt.Fprintln(os.Stderr, "autoconfig:", err) //nolint:errcheck
	}
	for ctx.Err() == nil {
		visor := userCommand(exe, "visor", "-c", filepath.Join(home, skyenv.ConfigName))
		visor.SysProcAttr = visorProcess()
		err := visorRun(ctx, visor)
		if ctx.Err() != nil {
			return nil
		}
		fmt.Fprintln(os.Stderr, "the visor ended by itself:", err) //nolint:errcheck
		select {
		case <-ctx.Done():
		case <-time.After(userRestartDelay):
		}
		otherVisorWait(ctx, skyenv.RPCAddr)
	}
	return nil
}

func userCommand(exe string, args ...string) *exec.Cmd {
	cmd := exec.Command(exe, args...) //nolint:gosec
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd
}

// visorRun runs visor until it ends, or asks it to stop when ctx does.
func visorRun(ctx context.Context, visor *exec.Cmd) error {
	if err := visor.Start(); err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- visor.Wait() }()
	select {
	case err := <-ended:
		return err
	case <-ctx.Done():
	}
	if err := visorStop(visor.Process); err != nil {
		fmt.Fprintln(os.Stderr, "cannot ask the visor to stop:", err) //nolint:errcheck
	}
	select {
	case err := <-ended:
		return err
	case <-time.After(stopTimeout):
		return errors.Join(visor.Process.Kill(), <-ended)
	}
}
