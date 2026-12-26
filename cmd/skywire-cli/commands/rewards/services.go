//go:build !windows

// Package clirewards cmd/skywire-cli/commands/rewards/services.go c4-vis-cli
package clirewards

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"os/user"
	"syscall"
	"text/template"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/bitfield/script"
	"github.com/spf13/cobra"
)

//go:embed reward.sh
var rewardSH []byte

//go:embed getlogs.sh
var getlogsSH []byte

var (
	getlogsshMinVer string
	rewardshDate    string
)

func init() {
	RootCmd.AddCommand(
		scriptCmd,
	)
	scriptCmd.AddCommand(
		getlogsCmd,
		rewardCmd,
	)

	getlogsCmd.Flags().StringVarP(&getlogsshMinVer, "minv", "m", "", "minimum version")
	rewardCmd.Flags().StringVarP(&rewardshDate, "date", "d", "", "date for which to calculate rewards")

}

var scriptCmd = &cobra.Command{
	Use:   "script",
	Short: "print reward system scripts",
	Long:  `Print the reward system scripts. Pipe to bash to execute.`,
}

var getlogsCmd = &cobra.Command{
	Use:   "getlogs",
	Short: "getlogs.sh - `skywire cli log` wrapper",
	Long:  "getlogs.sh - `skywire cli log` wrapper",
	Run: func(_ *cobra.Command, _ []string) {
		if getlogsshMinVer != "" {
			cmdutil.Println("_minversion=" + getlogsshMinVer)
		}
		cmdutil.Println(string(getlogsSH))
	},
}

var rewardCmd = &cobra.Command{
	Use:   "reward",
	Short: "reward.sh - `skywire cli rewards` wrapper script",
	Long:  "reward.sh - `skywire cli rewards` wrapper script",
	Run: func(_ *cobra.Command, _ []string) {
		if rewardshDate != "" {
			cmdutil.Println("_wdate=" + rewardshDate)
		}
		cmdutil.Println(string(rewardSH))
		cmdutil.Exit(0)
	},
}

var (
	userName   string
	workingDir string
	skyenvConf string
	outputPath string
	outPath    string
	serveUnit  bool
	envFile    string
)

func init() {
	RootCmd.AddCommand(
		systemdServicesCmd,
	)
	// Flag defaults only: the working directory and its owner. Neither may
	// be resolvable — a js/wasm instance under Go's stock wasm_exec.js has no
	// cwd and no filesystem, a container may lack the passwd entry — and this
	// init runs in every instance of the root binary, so it must not be fatal.
	currentDir, err := os.Getwd()
	if err != nil {
		currentDir = "."
	}
	defaultUser := os.Getenv("USER")
	if fileInfo, err := os.Stat(currentDir); err == nil {
		if stat, ok := fileInfo.Sys().(*syscall.Stat_t); ok {
			if owner, err := user.LookupId(fmt.Sprint(stat.Uid)); err == nil {
				defaultUser = owner.Username
			}
		}
	}

	systemdServicesCmd.Flags().StringVarP(&userName, "user", "u", defaultUser, "user to set - should have write permission on path")
	systemdServicesCmd.Flags().StringVarP(&workingDir, "path", "p", "", "reward system data dir path (default: the current directory)")
	systemdServicesCmd.Flags().StringVarP(&skyenvConf, "skyenv", "s", "fr.conf", "env config file path")
	systemdServicesCmd.Flags().StringVarP(&outputPath, "out", "o", "/etc/systemd/system", "path to output systemd services")
	systemdServicesCmd.Flags().BoolVar(&serveUnit, "serve", false, "write one skywire-reward-serve.service running 'rewards serve' instead of the timer, oneshot and ui units")
	systemdServicesCmd.Flags().StringVar(&envFile, "env-file", "/etc/rewardbot.env", "with --serve, optional EnvironmentFile (TG_BOT_TOKEN, TG_CHAT_ID for the bot)")
}

var systemdServicesCmd = &cobra.Command{
	Use:   "systemd",
	Short: "set up systemd services for reward system",
	Long: `set up systemd services for reward system
must be run with sufficient permissions to write to output path`,
	Run: func(_ *cobra.Command, _ []string) {
		// Get the current user

		if workingDir == "" {
			workingDir, _ = os.Getwd() //nolint:errcheck
		}
		// Prepare the data for the template
		serviceConfig := svcConfig{
			User:    userName,
			Dir:     workingDir,
			Conf:    skyenvConf,
			EnvFile: envFile,
		}
		if serveUnit {
			writeUnit(skywireRewardServeSvcTpl, serviceConfig, "skywire-reward-serve.service")
			return
		}

		// Create a new template and parse the service file template into it
		tmpl, err := template.New("").Parse(skywireRewardSvcTpl)
		if err != nil {
			log.Fatal(err)
		}

		var renderedServiceFile bytes.Buffer
		var renderedServiceFile1 bytes.Buffer
		err = tmpl.Execute(&renderedServiceFile, serviceConfig)
		if err != nil {
			log.Fatal(err)
		}

		outPath = outputPath

		if outputPath != "/dev/stdout" {
			outPath = outputPath + "/skywire-reward.service"
		}

		_, err = script.Echo(renderedServiceFile.String()).Tee().WriteFile(outPath)
		if err != nil {
			log.Fatal(err)
		}
		cmdutil.Println("Wrote to: " + outPath)

		// Create a new template and parse the service file template into it
		tmpl1, err := template.New("").Parse(fiberRewardSvcTpl)
		if err != nil {
			log.Fatal(err)
		}

		// Execute the template with the data and output the result to stdout
		err = tmpl1.Execute(&renderedServiceFile1, serviceConfig)
		if err != nil {
			log.Fatal(err)
		}

		outPath = outputPath

		if outputPath != "/dev/stdout" {
			outPath = outputPath + "/fiberreward.service"
		}

		_, err = script.Echo(renderedServiceFile1.String()).Tee().WriteFile(outPath)
		if err != nil {
			log.Fatal(err)
		}
		cmdutil.Println("Wrote to: " + outPath)

		outPath = outputPath

		if outputPath != "/dev/stdout" {
			outPath = outputPath + "/skywire-reward.timer"
		}
		_, err = script.Echo(skywireRewardTimerTpl).Tee().WriteFile(outPath)
		if err != nil {
			log.Fatal(err)
		}
		cmdutil.Println("Wrote to: " + outPath)

	},
}

// Timer for log collection & reward calculation

const skywireRewardTimerTpl = `[Unit]
Description=skywire reward timer
After=network.target

[Timer]
OnUnitActiveSec=1h
Unit=skywire-reward.service

[Install]
WantedBy=multi-user.target
`

// Reward calculation. `cli rewards run` cleans the pushed surveys, runs
// bw-collect, fetches the UT, calculates and writes the outputs in-process.
const skywireRewardSvcTpl = `
[Unit]
Description=skywire reward service
After=network.target

[Service]
Type=oneshot
User={{.User}}
WorkingDirectory={{.Dir}}/rewards
ExecStart=/usr/bin/skywire cli rewards run

[Install]
WantedBy=multi-user.target
`

// UI / Frontend
const fiberRewardSvcTpl = `
[Unit]
Description=skywire cli rewards ui
After=network.target

[Service]
Type=simple
User={{.User}}
WorkingDirectory={{.Dir}}
Environment='SKYENV={{.Conf}}'
ExecStart=/usr/bin/bash -c 'skywire cli rewards ui'
Restart=always
RestartSec=20
TimeoutSec=30

[Install]
WantedBy=multi-user.target
`

type svcConfig struct {
	User    string
	Dir     string
	Conf    string
	EnvFile string
}

// One unit for the UI server and the hourly cycle. Dir holds hist/ and
// log_backups/. Only one of this and the timer may run.
const skywireRewardServeSvcTpl = `[Unit]
Description=skywire reward system (UI and hourly reward cycle)
Wants=network-online.target
After=network-online.target

[Service]
Type=simple
User={{.User}}
WorkingDirectory={{.Dir}}
Environment=TZ=UTC
Environment='SKYENV={{.Conf}}'
{{- if .EnvFile}}
EnvironmentFile=-{{.EnvFile}}
{{- end}}
ExecStart=/usr/bin/skywire cli rewards serve -W {{.Dir}}
Restart=always
RestartSec=20
TimeoutStopSec=30

[Install]
WantedBy=multi-user.target
`

// writeUnit renders tpl with c to name under the output path.
func writeUnit(tpl string, c svcConfig, name string) {
	t, err := template.New(name).Parse(tpl)
	if err != nil {
		log.Fatal(err)
	}
	var b bytes.Buffer
	if err := t.Execute(&b, c); err != nil {
		log.Fatal(err)
	}
	out := outputPath
	if outputPath != "/dev/stdout" {
		out = outputPath + "/" + name
	}
	if _, err := script.Echo(b.String()).Tee().WriteFile(out); err != nil {
		log.Fatal(err)
	}
	cmdutil.Println("Wrote to: " + out)
}
