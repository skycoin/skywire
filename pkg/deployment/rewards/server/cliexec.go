// Package rewardsserver pkg/deployment/rewards/server/cliexec.go c3-app-rewards
package rewardsserver

import (
	"os"
	"os/exec"
	"path/filepath"

	"github.com/bitfield/script"
)

// skycoinCLI is a pipe with RPC_ADDR set only for its commands. Setting it on the process
// would affect everything in an embedding visor.
func skycoinCLI() *script.Pipe {
	return script.NewPipe().WithEnv(skycoinCLIEnv())
}

// skycoinCLIEnv is the environment of those commands, nil to inherit it.
func skycoinCLIEnv() []string {
	if skycoinNode == "" {
		return nil
	}
	return append(os.Environ(), "RPC_ADDR="+skycoinNode)
}

// logBackupsDir is the survey directory of the work dir, absolute so a
// command finds it whatever the working directory of the process.
func logBackupsDir() string {
	dir := filepath.Join(wd, "log_backups")
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return dir
}

// runSkywireCLI runs `skywire cli <args>` and returns its stdout and stderr.
// A variable so a test can see the arguments.
var runSkywireCLI = func(args ...string) ([]byte, error) {
	return exec.Command("skywire", append([]string{"cli"}, args...)...).CombinedOutput() //nolint:gosec
}
