//go:build js || android

// Package commands cmd/skywire/commands/autoconfig_exec_inproc.go c4-vis-cli
//
// js/wasm half of the autoconfig process-management seam, used on Android too,
// where an app cannot exec its own binary. The browser
// has no subprocesses and no init system, so the native strategy —
// re-invoke this binary for config gen and hand the visor to systemd —
// doesn't translate. Instead:
//
//   - config gen re-enters the command tree IN-PROCESS (same cobra
//     root, fresh args), which behaves identically because the gen
//     command keeps no state autoconfig depends on;
//   - the version and reward-address lookups read their sources
//     directly (same binary, same virtual filesystem);
//   - finishAutoconfig starts the visor in the FOREGROUND as the
//     very last step, after the summary prints. That is the browser
//     equivalent of the systemd restart: the terminal that ran
//     `skywire autoconfig` becomes the visor's terminal, with the
//     same logging an operator would see from `skywire visor -c …`
//     on Linux. A second terminal (fresh wasm instance) reaches it
//     over the virtual loopback with `skywire cli`.
//
// The SKYENV file (/etc/skywire.conf) is honored exactly as on
// Linux: pkg/cmdutil's pure-Go parser sources it from the virtual
// filesystem, and the page seeds it with PKGENV=true the way the
// Linux packages ship it.
package commands

import (
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// selfVersion reports this binary's version. Same process — no need
// to shell out to `skywire -v`.
func selfVersion() ([]byte, error) {
	return []byte("skywire " + buildinfo.Version()), nil
}

// selfRewardAddress reads the reward-address file directly — the same
// file `skywire cli reward -r` prints.
func selfRewardAddress() ([]byte, error) {
	b, err := os.ReadFile(visorconfig.PackageConfig().LocalPath + "/" + skyenv.RewardFile)
	if err != nil {
		return nil, err
	}
	return []byte(strings.TrimSpace(string(b))), nil
}

// extraGenArgs appends --nofetch under js: the services-config URL is
// not reachable cross-origin from a browser page, and the fetch
// failure path lands on the embedded defaults anyway — skip the stall.
func extraGenArgs() []string {
	if runtime.GOOS != "js" {
		return nil
	}
	return []string{"--nofetch"}
}

// execConfigGen re-enters the command tree in-process with the
// assembled `cli config gen` args. The run is given SKYENV so gen
// sources the same env file autoconfig resolved (subprocess parity
// with the native path, which passes it via cmd.Env).
func execConfigGen(r resolvedConfig, args []string) error {
	// There is no environment to set SKYDEPLOY in, and gen and the visor run in
	// this process, so load the deployment here for both.
	if r.skydeploy != "" {
		if _, err := os.Stat(r.skydeploy); err == nil {
			if err := deployment.LoadFile(r.skydeploy); err != nil {
				return fmt.Errorf("SKYDEPLOY: %w", err)
			}
		}
	}
	if code := runInProcess(r, args); code != 0 {
		return fmt.Errorf("skywire %s exited with status %d", strings.Join(args, " "), code)
	}
	return nil
}

// runInProcess runs args on RootCmd through cmdutil.Run, as the shell does.
// Setting RootCmd's args directly races any command another tab is starting.
// The run has the environment autoconfig has, with SKYENV naming its file.
func runInProcess(r resolvedConfig, args []string) int {
	env := cmdutil.Environ()
	if r.skyenvPath != "" {
		env = append(env, "SKYENV="+r.skyenvPath)
	}
	return cmdutil.RunEnv(cmdutil.Context(), env, RootCmd, args, cmdutil.Stdin(), cmdutil.Stdout(), cmdutil.Stderr())
}

// restartOrPrompt under js only explains what happens next — the
// actual start is deferred to finishAutoconfig so the summary
// (public key, hypervisor URL, reward address) prints BEFORE the
// visor takes over the terminal.
func restartOrPrompt(r resolvedConfig) {
	if r.noRestart {
		msg2(fmt.Sprintf("Config applied WITHOUT starting the visor (--no-restart).\n\tStart it with:\n\t%sskywire visor -c %s%s",
			colorRed, r.configPath, colorReset))
		return
	}
	where := "the browser"
	if runtime.GOOS == "android" {
		where = "the Android app"
	}
	msg3("No init system in " + where + ". The visor starts in the foreground after this summary.")
}

// finishAutoconfig starts the visor in the foreground. This call does
// not return until the visor exits (halt or fatal error) — exactly
// like typing `skywire visor -c <path>` as the next command.
func finishAutoconfig(r resolvedConfig) {
	if r.noRestart {
		return
	}
	msg2(fmt.Sprintf("Starting visor in the foreground:\n  %sskywire visor -c %s%s", colorCyan, r.configPath, colorReset))
	if code := runInProcess(r, []string{"visor", "-c", r.configPath}); code != 0 {
		cmdutil.Printf("%s>>> FATAL:%s visor exited with status %d\n", colorRed, colorReset, code)
		cmdutil.Exit(code)
	}
}

// exportDeployment has nothing to do in a browser visor.
func exportDeployment(*resolvedConfig) error { return nil }

// syncDeploymentDropIn has no unit to change in a browser visor.
func syncDeploymentDropIn(string) (bool, error) { return false, nil }
