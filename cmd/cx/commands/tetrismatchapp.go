//go:build !js

// Package commands cmd/cx/commands/tetrismatchapp.go c4-app-cx
package commands

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"

	cxtetrismatch "github.com/skycoin/skycoin-cx-agents/cxtetrismatch-go"

	"github.com/skycoin/skywire/pkg/app"
	"github.com/skycoin/skywire/pkg/app/appserver"
)

// TetrisMatchAppName is the launcher app that plays a two player CX Tetris
// match with the same app of another visor. Its args are the ++ arguments of
// the program and ++screen-port.
const TetrisMatchAppName = "cx-tetris"

// tetrisMatchScreenPortDefault is the loopback port of the game's screen.
const tetrisMatchScreenPortDefault = "9201"

// TetrisMatchAppRun plays inside the visor until ctx is done. The result of
// each match goes to the app log.
func TetrisMatchAppRun(ctx context.Context, args []string) error {
	appCl := app.NewClient(nil)
	defer appCl.Close()
	logger := appCl.Log()
	if err := appCl.SetDetailedStatus(string(appserver.AppDetailedStatusRunning)); err != nil {
		logger.WithError(err).Warn("Failed to set status")
	}
	stdout := &appLogWriter{logLine: logger.Info}
	stderr := &appLogWriter{logLine: logger.Warn}
	err := tetrisMatchRun(ctx, args, appCl.Config().ProcWorkDir, stdout, stderr)
	stdout.flush()
	stderr.flush()
	if err != nil {
		if appErr := appCl.SetError(err.Error()); appErr != nil {
			logger.WithError(appErr).Warn("Failed to set error")
		}
	}
	return err
}

// tetrisMatchRun plays matches until ctx is done, on a screen served on
// ++screen-port of loopback. A player who leaves ends the match and the view.
// The CX sources are in a folder below workDir while it runs.
func tetrisMatchRun(ctx context.Context, args []string, workDir string, stdout, stderr io.Writer) error {
	screenPort := tetrisMatchScreenPortDefault
	var matchArgs []string
	for _, a := range args {
		if port, found := strings.CutPrefix(a, "++screen-port="); found {
			screenPort = port
			continue
		}
		matchArgs = append(matchArgs, a)
	}
	screen, err := appScreenListen(net.JoinHostPort("127.0.0.1", screenPort))
	if err != nil {
		return fmt.Errorf("the screen of %s: %w", TetrisMatchAppName, err)
	}
	defer screen.Close()
	fmt.Fprintf(stdout, "play with: skywire cli util nc --raw 127.0.0.1 %s\n", screenPort) //nolint:errcheck
	for {
		code, err := cxtetrismatch.Run(matchArgs, cxtetrismatch.RunOptions{
			RunOptionsStdoutWriter: stdout,
			RunOptionsStderrWriter: stderr,
			RunOptionsScreen:       screen,
			RunOptionsStopContext:  ctx,
			RunOptionsSourceRoot:   workDir,
		})
		if err == nil && code != 0 {
			err = fmt.Errorf("%s exited with code %d", TetrisMatchAppName, code)
		}
		if err != nil || ctx.Err() != nil {
			return err
		}
		// The player left with Esc. The next one finds the game waiting.
		screen.viewerClose()
	}
}
