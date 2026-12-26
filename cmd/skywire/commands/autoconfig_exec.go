//go:build !js && !android

// Package commands cmd/skywire/commands/autoconfig_exec.go c4-vis-cli
//
// Native half of the autoconfig process-management seam. On a real OS
// autoconfig delegates to subprocesses (this same binary re-invoked
// for config gen / reward / -v) and to systemctl for the service
// lifecycle. The js/wasm twin (autoconfig_exec_inproc.go) has neither
// subprocesses nor an init system: it re-enters the command tree
// in-process and starts the visor in the foreground.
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

// skywireBin returns the absolute path to the running skywire binary so the
// sub-invocations below (config gen, reward, -v) target THIS binary rather than
// a bare "skywire" looked up on PATH. That matters on Windows: the MSI runs
// autoconfig as a deferred CustomAction at install time, when the install dir is
// not yet on PATH, so a bare "skywire" would not resolve. Falls back to "skywire"
// only if os.Executable() fails (e.g. an exotic platform), preserving old behavior.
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

// execConfigGen runs `skywire cli config gen` as a subprocess with the
// assembled args.
//
// Suppress the subprocess's stdout/stderr by default. The DMSG
// fetch chatter ([INFO]/[DEBUG] lines) and -w's hidden JSON dump
// both go through here and are noise on the happy path. Buffer
// stderr; on failure flush it so the operator can see what
// broke (missing service-config.json, bad SK, write permission
// denied, etc.). If the operator wants the verbose path, the
// printableArgs shown by generateConfig are the same command
// without -w to paste into a terminal.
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

// restartOrPrompt branches on the resolved mode to pick the right
// service-manager invocation. Linux: systemctl. Windows: defer to
// Phase 2 — for now we just tell the operator the manual command
// they need (`skywire visor -c <path>`) until the Windows Service
// registration ships.
//
// Active unit → restart; inactive → print the start instructions.
// Never tries to auto-enable: respects operator intent.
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

	// pty-safe path: the operator asked us NOT to restart. This is for
	// updating over the visor's own dmsgpty, where a `systemctl restart
	// skywire` would tear down the pty session (and this very process)
	// mid-restart. Config is already written; the operator applies it
	// out-of-band, decoupled from the session, as the LAST step.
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

	// The packaged units that run the skywire binary beside the visor keep the
	// old binary after an update until they restart. Restart the ones already
	// active, never start one, always as system units.
	for _, unit := range companionUnits {
		if exec.Command("systemctl", "is-active", "--quiet", unit).Run() == nil { //nolint:gosec
			msg3("Restarting " + unit + "…")
			_ = exec.Command("systemctl", "restart", unit).Run() //nolint:errcheck,gosec
		}
	}

	checkArgs := append(append([]string{}, systemctlArgs...), "is-active", "--quiet", "skywire")
	if exec.Command("systemctl", checkArgs...).Run() == nil { //nolint:gosec
		restartArgs := append(append([]string{}, systemctlArgs...), "restart", "skywire")
		msg3("Restarting skywire service…")
		_ = exec.Command("systemctl", restartArgs...).Run() //nolint:errcheck,gosec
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

// exportDeployment writes the services-config of the deployment the visor
// runs beside its config, and makes it the visor's SKYDEPLOY so nothing it
// leaves unset falls back to prod.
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
