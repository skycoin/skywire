//go:build !js

// Package commands cmd/cx/commands/agentapp.go c4-app-cx
package commands

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/skycoin/skycoin-cx-agents/cxprogramhost-go"

	"github.com/skycoin/skywire/pkg/app"
	"github.com/skycoin/skywire/pkg/app/appserver"
)

// AgentAppName is the launcher app that runs cx-agent, built into the visor,
// in-process. Its args are cx flags and the ++ arguments of cx-agent.
const AgentAppName = "cx-agent"

// AgentAppRun runs cx-agent inside the visor until it ends or ctx is done.
// It works in the app's work dir, and its output goes to the app log.
func AgentAppRun(ctx context.Context, args []string) error {
	appCl := app.NewClient(nil)
	defer appCl.Close()
	logger := appCl.Log()
	if err := appCl.SetDetailedStatus(string(appserver.AppDetailedStatusRunning)); err != nil {
		logger.WithError(err).Warn("Failed to set status")
	}
	stdout := &appLogWriter{logLine: logger.Info}
	stderr := &appLogWriter{logLine: logger.Warn}
	workDir := appCl.Config().ProcWorkDir
	code := cxprogramhost.Run(agentArgs(args, workDir), cxprogramhost.RunOptions{
		RunOptionsStdoutWriter:     stdout,
		RunOptionsStderrWriter:     stderr,
		RunOptionsHTTPClient:       &http.Client{Transport: http.DefaultTransport},
		RunOptionsStopContext:      ctx,
		RunOptionsBuiltInAgentRoot: workDir,
	})
	stdout.flush()
	stderr.flush()
	if code == 0 || cxprogramhost.RunStopped(code) {
		return nil
	}
	err := fmt.Errorf("cx-agent exited with code %d", code)
	if appErr := appCl.SetError(err.Error()); appErr != nil {
		logger.WithError(appErr).Warn("Failed to set error")
	}
	return err
}

// agentArgs puts the cx flags of args before the built in cx-agent folder
// and its ++ arguments after it. The program reads and writes files in
// workDir and prints each line as it happens, unless args say otherwise.
func agentArgs(args []string, workDir string) []string {
	var cxFlags, agentArguments []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			cxFlags = append(cxFlags, a)
		} else {
			agentArguments = append(agentArguments, a)
		}
	}
	defaults := []string{"--enable=file,net,osproc,clock", "--sandbox=" + workDir}
	for _, d := range defaults {
		name, _, _ := strings.Cut(d, "=")
		if !flagSet(cxFlags, name) {
			cxFlags = append(cxFlags, d)
		}
	}
	cxFlags = programArgsOutputInstant(cxFlags)
	return append(append(cxFlags, cxprogramhost.BuiltInAgentName), agentArguments...)
}

// flagSet reports whether flags hold name, as name or name=value.
func flagSet(flags []string, name string) bool {
	for _, f := range flags {
		if f == name || strings.HasPrefix(f, name+"=") {
			return true
		}
	}
	return false
}
