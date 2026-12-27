//go:build !js && !android

// Package commands cmd/skywire/commands/autoconfig_exec.go c4-vis-cli
//
// Native autoconfig process management with subprocesses and systemctl. The js/wasm twin
// (autoconfig_exec_inproc.go) re-enters the command tree instead.
package commands

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/skycoin/skywire/pkg/androidenv"
	"github.com/skycoin/skywire/pkg/cmdutil"
)

// skywireBin returns the running binary's path, since on Windows the MSI runs autoconfig
// before the install dir is on PATH. Falls back to "skywire".
func skywireBin() string {
	if exe, err := os.Executable(); err == nil && exe != "" {
		return exe
	}
	return "skywire"
}

// selfVersion reports this binary's version the way `skywire -v` prints it.
func selfVersion() ([]byte, error) {
	return exec.Command(skywireBin(), "-v").Output() //nolint:gosec
}

// selfRewardAddress reads the configured reward address via
// `skywire cli reward -r`.
func selfRewardAddress() ([]byte, error) {
	return exec.Command(skywireBin(), "cli", "reward", "-r").Output() //nolint:gosec
}

// extraGenArgs contributes no extra config-gen args on native builds.
func extraGenArgs() []string { return nil }

// execConfigGen runs `cli config gen` as a subprocess, hiding its noisy output. Buffered
// stderr is flushed on failure.
func execConfigGen(r resolvedConfig, args []string) error {
	var stderrBuf bytes.Buffer
	cmd := exec.Command(skywireBin(), args...) //nolint:gosec
	cmd.Stdout = cmdutil.Stdout()
	cmd.Stderr = &stderrBuf
	cmd.Env = cmdutil.Environ()
	if r.skyenvPath != "" {
		cmd.Env = append(cmd.Env, "SKYENV="+r.skyenvPath)
	}
	if r.skydeploy != "" {
		if _, err := os.Stat(r.skydeploy); err == nil {
			cmd.Env = append(cmd.Env, "SKYDEPLOY="+r.skydeploy)
		}
	}
	if err := cmd.Run(); err != nil {
		if stderrBuf.Len() > 0 {
			cmdutil.Eprint(stderrBuf.String())
		}
		return err
	}
	return nil
}

// restartOrPrompt restarts an active unit via systemctl, else prints start instructions.
// It never enables. Windows only prints the manual command.
func restartOrPrompt(r resolvedConfig) {
	if runtime.GOOS == "windows" {
		msg2(fmt.Sprintf("Start skywire on Windows with (admin PowerShell):\n\t%sskywire visor -c %q%s",
			colorRed, r.configPath, colorReset))
		return
	}
	// Android has no systemd, and running a bare "systemctl" there would
	// call faccessat2, which its seccomp policy kills (see pkg/androidenv).
	if androidenv.Detected() {
		msg2(fmt.Sprintf("Start skywire with:\n\t%sskywire visor -c %q%s",
			colorRed, r.configPath, colorReset))
		return
	}

	if runtime.GOOS == "darwin" {
		launchdRestartOrPrompt(r)
		return
	}

	// No restart was requested, for updates over the visor's own dmsgpty, where restarting
	// would kill this process mid-restart.
	if r.noRestart {
		startCmd := "systemctl start --no-block skywire-autoconfig.service"
		if r.useUserUnit {
			startCmd = "systemctl --user start --no-block skywire-autoconfig.service"
		}
		msg2(fmt.Sprintf("Config applied WITHOUT restarting skywire (--no-restart).\n\tApply it as your LAST command (safe over dmsgpty):\n\t%s%s%s",
			colorRed, startCmd, colorReset))
		return
	}

	systemctlArgs := []string{}
	if r.useUserUnit {
		systemctlArgs = append(systemctlArgs, "--user")
	}

	// Restart active companion units so they pick up a new binary. Never start one, and
	// always treat them as system units.
	for _, unit := range companionUnits {
		if exec.Command("systemctl", "is-active", "--quiet", unit).Run() == nil { //nolint:gosec
			msg3("Restarting " + unit + "…")
			systemctlRun("restart", unit)
		}
	}

	checkArgs := append(append([]string{}, systemctlArgs...), "is-active", "--quiet", "skywire")
	if exec.Command("systemctl", checkArgs...).Run() == nil { //nolint:gosec
		restartArgs := append(append([]string{}, systemctlArgs...), "restart", "skywire")
		msg3("Restarting skywire service…")
		systemctlRun(restartArgs...)
		return
	}

	startCmd := "systemctl"
	if r.useUserUnit {
		startCmd += " --user"
	}
	msg2(fmt.Sprintf("Start the skywire service with:\n\t%s%s enable --now skywire%s", colorRed, startCmd, colorReset))
}

// The service of the macOS package, see scripts/mac_installer/package.
const (
	launchdService = "system/com.skycoin.skywire"
	launchdPlist   = "/Library/LaunchDaemons/com.skycoin.skywire.plist"
)

// launchdRestartOrPrompt restarts the macOS service if it is loaded, and says how
// to start skywire otherwise.
func launchdRestartOrPrompt(r resolvedConfig) {
	hint := func(text, command string) { msg2(text + ":\n\t" + colorRed + command + colorReset) }
	restart := "sudo launchctl kickstart -k " + launchdService
	if _, err := os.Stat(launchdPlist); err != nil || r.useUserUnit {
		hint("Start skywire with", fmt.Sprintf("skywire visor -c %q", r.configPath))
		return
	}
	if exec.Command("launchctl", "print", launchdService).Run() != nil {
		hint("Start the skywire service with", "sudo launchctl enable "+launchdService+
			" && sudo launchctl bootstrap system "+launchdPlist)
		return
	}
	if r.noRestart {
		hint("Config applied WITHOUT restarting skywire (--no-restart). Restart it as your LAST command", restart)
		return
	}
	msg3("Restarting skywire service…")
	if err := exec.Command("launchctl", "kickstart", "-k", launchdService).Run(); err != nil {
		hint("The restart failed. Restart skywire with", restart)
	}
}

// finishAutoconfig is a no-op on native builds — the service restart
// already happened (asynchronously) in restartOrPrompt.
func finishAutoconfig(_ resolvedConfig) {}

// exportDeployment writes the deployment's services-config beside the visor config and
// sets it as SKYDEPLOY, so unset values do not fall back to prod.
func exportDeployment(r *resolvedConfig) error {
	if r.deployment == "" {
		return nil
	}
	path := r.skydeploy
	if path == "" {
		path = filepath.Join(filepath.Dir(r.configPath), "deployment-services.json")
	}
	out, err := exec.Command(skywireBin(), "cli", "config", "deployment", "-i", r.configPath).Output() //nolint:gosec
	if err != nil {
		return fmt.Errorf("export the deployment's services-config: %w", err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil { //nolint:gosec
		return err
	}
	r.skydeploy = path
	msg3(fmt.Sprintf("Wrote the deployment's services-config to %s; other visors join with it", path))
	return nil
}

// syncDeploymentDropIn sets SKYDEPLOY on the visor unit, or removes the
// setting when path is empty, and reports whether anything changed.
func syncDeploymentDropIn(path string) (bool, error) {
	if path == "" {
		err := os.Remove(deploymentDropIn)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return err == nil, err
	}
	// The visor stops at start on a SKYDEPLOY it cannot read.
	if _, err := os.Stat(path); err != nil {
		return false, fmt.Errorf("SKYDEPLOY: %w", err)
	}
	content := fmt.Sprintf("# Managed by `skywire autoconfig`. Edits will be overwritten.\n[Service]\nEnvironment=SKYDEPLOY=%s\n", path)
	if old, err := os.ReadFile(deploymentDropIn); err == nil && string(old) == content {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(deploymentDropIn), 0o755); err != nil { //nolint:gosec
		return false, err
	}
	return true, os.WriteFile(deploymentDropIn, []byte(content), 0o644) //nolint:gosec
}

// companionUnits are the packaged units that run the skywire binary beside the
// visor, which autoconfig restarts when they are active (init/).
var companionUnits = []string{
	"skywire-wasm-visor-serve.service",
	"skywire-skycoin.service",
	"skywire-skycoin-explorer.service",
}
