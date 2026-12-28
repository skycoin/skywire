//go:build windows && !tinygo

// Package commands cmd/skywire/commands/service_windows.go c4-vis-cli
package commands

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/hostservice"
	"github.com/skycoin/skywire/pkg/skywireconfig/skyenvfile"
)

// serviceInstallerCmdAdd adds the commands that skywire-autoconfig.bat and the MSI run.
func serviceInstallerCmdAdd(parent *cobra.Command) {
	installerCmd := &cobra.Command{Use: "installer", Short: "Steps of the Windows installer", Hidden: true}
	for _, c := range []struct {
		use, short string
		run        func() error
	}{
		{"register", "Register the service and close its folders for normal users", hostservice.Install},
		{"unregister", "Stop and remove the service", hostservice.Uninstall},
		{"pause", "Stop a running service for an update", hostservice.Pause},
		{"resume", "Start the service that pause stopped", hostservice.Resume},
	} {
		installerCmd.AddCommand(&cobra.Command{
			Use:   c.use,
			Short: c.short,
			Args:  cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error {
				err := c.run()
				installerLog(c.use, err)
				return err
			},
		})
	}
	parent.AddCommand(installerCmd)
}

// installerLog notes the step in the log of the config step. The MSI shows no output.
func installerLog(step string, err error) {
	result := "done"
	if err != nil {
		result = err.Error()
	}
	path := filepath.Join(filepath.Dir(skyenvfile.DefaultPath()), "autoconfig-install.log")
	file, openErr := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644) //nolint:gosec
	if openErr != nil {
		cmdutil.Eprintln(openErr)
		return
	}
	_, writeErr := fmt.Fprintf(file, "service %s: %s\r\n", step, result)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		cmdutil.Eprintln(err)
	}
}

// serviceRestartOrPrompt restarts the Windows service if it runs, and says how to start
// skywire otherwise.
func serviceRestartOrPrompt(r resolvedConfig) {
	hint := func(text, command string) { msg2(text + ":\n\t" + colorRed + command + colorReset) }
	status, err := hostservice.Service{}.Status()
	switch {
	case err != nil || r.useUserUnit:
		hint("Start skywire on Windows with (admin PowerShell)", fmt.Sprintf("skywire visor -c %q", r.configPath))
	case !status.Running:
		hint("Start the skywire service with (admin PowerShell)", "skywire service enable; skywire service start")
	case r.noRestart:
		hint("Config applied WITHOUT restarting skywire (--no-restart). Restart it as your LAST command", "skywire service restart")
	default:
		msg3("Restarting skywire service…")
		if err := (hostservice.Service{}).Restart(); err != nil {
			msg2("The restart failed: " + err.Error())
		}
	}
}
