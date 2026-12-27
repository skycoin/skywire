//go:build js || android

// Package commands cmd/skywire/commands/autoconfig_exec_inproc.go c4-vis-cli
//
// js/wasm and Android process management with no subprocesses or init system. It runs
// config gen in-process and then the visor in the foreground.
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

// extraGenArgs adds --nofetch under js, since the services-config URL is unreachable
// cross-origin and the embedded defaults are used anyway.
func extraGenArgs() []string {
	if runtime.GOOS != "js" {
		return nil
	}
	return []string{"--nofetch"}
}

// execConfigGen runs `cli config gen` in-process with SKYENV set to the resolved env
// file, as the native path does with cmd.Env.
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

// runInProcess runs args on RootCmd via cmdutil.Run, since setting RootCmd's args races
// commands other tabs start. SKYENV names autoconfig's file.
func runInProcess(r resolvedConfig, args []string) int {
	env := cmdutil.Environ()
	if r.skyenvPath != "" {
		env = append(env, "SKYENV="+r.skyenvPath)
	}
	return cmdutil.RunEnv(cmdutil.Context(), env, RootCmd, args, cmdutil.Stdin(), cmdutil.Stdout(), cmdutil.Stderr())
}

// restartOrPrompt under js only explains the next step. The visor starts in
// finishAutoconfig, after the summary prints.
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

// finishAutoconfig starts the visor in the foreground and returns only when it exits.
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
