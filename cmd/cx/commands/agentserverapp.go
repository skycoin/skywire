//go:build !js && !tinygo

// Package commands cmd/cx/commands/agentserverapp.go c4-app-cx
package commands

import (
	"context"
	"fmt"
	"strings"

	agentserver "github.com/skycoin/skycoin-cx-agents/agentserver-go"

	"github.com/skycoin/skywire/pkg/app"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
)

// AgentServerAppName is the launcher app that runs agent-server, the
// cx-agent server and its web GUI, in the visor. Its args are the flags of
// agent-server.
const AgentServerAppName = "agent-server"

func agentServerAppRegister() {
	launcher.RegisterApp(AgentServerAppName, AgentServerAppRun)
}

// AgentServerAppRun runs agent-server inside the visor until ctx is done.
// Its turns run in-process on the cx built into the visor, its data folder
// is the app's work dir, and its GUI token becomes the app's OTP, which the
// hypervisor apps list shows and links to.
func AgentServerAppRun(ctx context.Context, args []string) error {
	appCl := app.NewClient(nil)
	defer appCl.Close()
	logger := appCl.Log()
	if err := appCl.SetDetailedStatus(string(appserver.AppDetailedStatusRunning)); err != nil {
		logger.WithError(err).Warn("Failed to set status")
	}
	messages := &appLogWriter{logLine: func(parts ...any) {
		line := fmt.Sprint(parts...)
		if before, token, found := strings.Cut(line, "#token="); found {
			appCl.SetOTPOrLog(strings.TrimSpace(token))
			line = before + "#token=<the OTP of this app>"
		}
		logger.Info(line)
	}}
	err := agentserver.ServerRun(ctx, agentServerArgs(args, appCl.Config().ProcWorkDir), messages)
	messages.flush()
	if err != nil {
		if appErr := appCl.SetError(err.Error()); appErr != nil {
			logger.WithError(appErr).Warn("Failed to set error")
		}
	}
	return err
}

// agentServerArgs adds the visor defaults to the agent-server flags of
// args: the data folder workDir and the in-process turn runner, which
// needs no cx binary.
func agentServerArgs(args []string, workDir string) []string {
	defaults := []string{"-data=" + workDir, "-turn-runner=in-process"}
	out := append([]string(nil), args...)
	for _, d := range defaults {
		name, _, _ := strings.Cut(d, "=")
		if !flagSet(args, name) && !flagSet(args, "-"+name) {
			out = append(out, d)
		}
	}
	return out
}
