// Package commands cmd/skywire-visor/commands/root.go c4-vis-cli
//
// Package commands is the skywire visor command: its flags, which config file
// to read, and how the visor is started (alone, with a system tray, or as a
// tray for a visor running elsewhere).
package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/bitfield/script"
	"github.com/spf13/cobra"

	cliptyfs "github.com/skycoin/skywire/cmd/skywire-cli/commands/ptyfs"
	"github.com/skycoin/skywire/pkg/androidenv"
	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/hostservice"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

var (
	pkgconfigexists  bool
	userconfigexists bool
	//	isAutoPeer           bool
	//	autoPeerIP           string
	launchBrowser        bool
	logLvl               string
	pprofMode            string
	pprofAddr            string
	confPath             string
	stdin                bool
	confArg              string
	hypervisorUI         bool
	noHypervisorUI       bool
	remoteHypervisorPKs  string
	disableHypervisorPKs bool
	completion           string
	logTag               string
	hiddenflags          []string
	all                  bool
	useCsrf              bool
	pkg                  bool
	usr                  bool
	runAsSystray         bool
	runSystrayOnly       bool
	systrayRPCAddr       string
	// root indicates process is run with root permissions
	root bool // nolint:unused
	// visorBuildInfo holds information about the build
	visorBuildInfo        *buildinfo.Info
	mLog                  = logging.NewMasterLogger()
	dmsgServer            string
	dmsgServerAddr        string // populated from --dmsg-server when given as pk@host:port; empty means "use discovery"
	dmsgServerMaxAttempts int
	storeLog              bool
	logJSON               bool
	forceColor            bool
	useRouteFinder        bool // override local route calculation to use route finder
)

// nolint: gocyclo
//
//gocyclo:ignore
func init() {
	root = visorconfig.RunningAsRoot()
	RootCmd.Flags().SortFlags = false
	//the default is not set to fix the aesthetic of the help command
	RootCmd.Flags().StringVarP(&confPath, "config", "c", "", "config file to use (default): "+skyenv.ConfigName)
	RootCmd.Flags().StringVarP(&confArg, "confarg", "C", "", "supply config as argument")
	hiddenflags = append(hiddenflags, "confarg")
	RootCmd.Flags().BoolVarP(&stdin, "stdin", "n", false, "read config from stdin")
	hiddenflags = append(hiddenflags, "stdin")
	if ((skyenv.OS == "linux") && !root) || ((skyenv.OS == "mac") && !root) || (skyenv.OS == "win") {
		RootCmd.Flags().BoolVarP(&launchBrowser, "browser", "b", false, "open hypervisor ui in default web browser")
		hiddenflags = append(hiddenflags, "browser")
	}
	RootCmd.Flags().StringVar(&dmsgServer, "dmsg-server", "", "use specified dmsg server public key")
	hiddenflags = append(hiddenflags, "dmsg-server")
	RootCmd.Flags().IntVar(&dmsgServerMaxAttempts, "dmsg-server-max-attempts", 5,
		"max failed connect attempts before shutdown (only with --dmsg-server)")
	hiddenflags = append(hiddenflags, "dmsg-server-max-attempts")
	//only show flags for configs which exist

	if _, err := os.Stat(skyenv.SkywirePath + "/" + skyenv.ConfigJSON); err == nil {
		pkgconfigexists = true
	}
	if _, err := os.Stat(visorconfig.HomePath() + "/" + skyenv.ConfigName); err == nil {
		userconfigexists = true
	}
	if root && pkgconfigexists {
		RootCmd.Flags().BoolVarP(&pkg, "pkg", "p", false, "use package config "+skyenv.SkywirePath+"/"+skyenv.ConfigJSON)
	}
	if !root && userconfigexists {
		RootCmd.Flags().BoolVarP(&usr, "user", "u", false, "use config at: $HOME/"+skyenv.ConfigName)
	}
	var reason string
	if RootCmd.Flags().Lookup("user") == nil {
		if !userconfigexists {
			reason = "does not exist"
		} else {
			if root {
				reason = "unusable with current permissions"
			}
		}
		RootCmd.Flags().BoolVarP(&usr, "user", "u", false, "u̶s̶e̶r̶s̶p̶a̶c̶e̶ ̶c̶o̶n̶f̶i̶g̶ "+reason)
	}
	if RootCmd.Flags().Lookup("pkg") == nil {
		if !pkgconfigexists {
			reason = "does not exist"
		} else {
			if !root {
				reason = "requires root permissions"
			}
		}
		RootCmd.Flags().BoolVarP(&pkg, "pkg", "p", false, "p̶a̶c̶k̶a̶g̶e̶ ̶c̶o̶n̶f̶i̶g̶ "+reason)
	}
	hiddenflags = append(hiddenflags, "pkg")
	hiddenflags = append(hiddenflags, "user")
	RootCmd.Flags().BoolVar(&runAsSystray, "systray", false, "run the visor WITH the systray in one process (coupled; needs a desktop session)")
	// --systray-only runs ONLY the systray, controlling a visor that runs as a
	// SEPARATE background service (systemd/launchd/Windows service) over its
	// local RPC (cli_addr). Launch it in the user's desktop session — the visor
	// itself stays a headless always-on service. The tray's buttons already talk
	// to the visor purely over RPC, so nothing about how the visor is started
	// changes. This is the decoupled model (Linux); --systray stays the coupled
	// model used on macOS/Windows.
	RootCmd.Flags().BoolVar(&runSystrayOnly, "systray-only", false, "run ONLY the systray, controlling a separately-running visor over RPC")
	// The --systray-only tray connects to the visor by RPC ADDRESS, not by reading
	// the visor's config file — that file holds the visor's secret key and should
	// be root-only (0640). Default is the conventional cli_addr; override if the
	// visor serves RPC elsewhere.
	RootCmd.Flags().StringVar(&systrayRPCAddr, "rpc", skyenv.RPCAddr, "visor RPC address the --systray-only tray connects to")
	// Note: -i/--hvui flag removed. Use `skywire cli visor hv enable -w` for runtime toggle.
	// The hypervisor is now configured via the config file's hypervisor.enable field.
	RootCmd.Flags().BoolVarP(&noHypervisorUI, "nohvui", "x", false, "disable hypervisor \u001b[0m*")
	hiddenflags = append(hiddenflags, "nohvui")
	RootCmd.Flags().StringVarP(&remoteHypervisorPKs, "hv", "j", "", "add remote hypervisor \u001b[0m*")
	hiddenflags = append(hiddenflags, "hv")
	RootCmd.Flags().BoolVarP(&disableHypervisorPKs, "xhv", "k", false, "disable remote hypervisors \u001b[0m*")
	hiddenflags = append(hiddenflags, "xhv")
	RootCmd.Flags().StringVarP(&logLvl, "loglvl", "l", "", "[ trace | debug | info | warn | error | fatal | panic | none ] \u001b[0m*")
	hiddenflags = append(hiddenflags, "loglvl")
	RootCmd.Flags().StringVarP(&pprofMode, "pprofmode", "q", "", "[ cpu | mem | mutex | block | trace | http ]")
	hiddenflags = append(hiddenflags, "pprofmode")
	RootCmd.Flags().StringVarP(&pprofAddr, "pprofaddr", "r", "localhost:6060", "pprof http port")
	hiddenflags = append(hiddenflags, "pprofaddr")
	RootCmd.Flags().StringVarP(&logTag, "logtag", "t", "skywire", "logging tag")
	hiddenflags = append(hiddenflags, "logtag")
	RootCmd.Flags().StringVarP(&completion, "completion", "z", "", "[ bash | zsh | fish | powershell ]")
	hiddenflags = append(hiddenflags, "completion")
	RootCmd.Flags().BoolVarP(&storeLog, "storelog", "s", false, "store all logs to file")
	hiddenflags = append(hiddenflags, "storelog")
	RootCmd.Flags().BoolVar(&logJSON, "log-json", false, "also write structured JSON lines to <local_path>/log/skywire.jsonl (needs --storelog)")
	hiddenflags = append(hiddenflags, "log-json")
	RootCmd.Flags().BoolVar(&forceColor, "forcecolor", false, "force color logging when out is not STDOUT")
	hiddenflags = append(hiddenflags, "forcecolor")
	RootCmd.Flags().BoolVar(&useCsrf, "csrf", true, "Request a CSRF token for sensitive hypervisor API requests")
	RootCmd.Flags().BoolVar(&useRouteFinder, "use-rf", false, "force use of route finder (disable local route calculation)")
	hiddenflags = append(hiddenflags, "use-rf")
	RootCmd.Flags().BoolVar(&all, "all", false, "show all flags") //newline here is important
	hiddenflags = append(hiddenflags, "csrf")
	for _, j := range hiddenflags {
		RootCmd.Flags().MarkHidden(j) //nolint:errcheck,gosec
	}
}

// RootCmd contains the help command & invocation flags
var RootCmd = &cobra.Command{
	Use: func() string {
		return strings.Split(filepath.Base(strings.ReplaceAll(strings.ReplaceAll(fmt.Sprintf("%v", os.Args), "[", ""), "]", "")), " ")[0]
	}(),
	Short: "Skywire Visor",
	Long: `
	┌─┐┬┌─┬ ┬┬ ┬┬┬─┐┌─┐
	└─┐├┴┐└┬┘││││├┬┘├┤
	└─┘┴ ┴ ┴ └┴┘┴┴└─└─┘`,
	PreRun: func(cmd *cobra.Command, _ []string) {
		if err := hostservice.Prepare(); err != nil {
			mLog.PackageLogger("pre-run").WithError(err).Fatal("Failed to prepare the service.")
		}
		// --all unhide flags and print help menu
		if all {
			for _, j := range hiddenflags {
				f := cmd.Flags().Lookup(j)
				f.Hidden = false
			}
			//cmd.Flags().MarkHidden("all")  //nolint:errcheck,gosec
			cmd.Flags().MarkHidden("help") //nolint:errcheck,gosec
			if err := cmd.Help(); err != nil {
				cmdutil.Eprintf("Failed to print help: %v\n", err)
			}
			cmdutil.Println("\033[F                            * \u001b[94moverrides config file\u001b[0m")
			cmdutil.Exit(0)
		}
		// The tray alone uses the RPC of the visor and may not read the config.
		if runSystrayOnly {
			return
		}
		// -z --completion
		genCompletion(cmd)
		//log for initial checks
		log := mLog.PackageLogger("pre-run")

		if confArg != "" {
			confPath = "arg"
		} else {
			if stdin {
				confPath = visorconfig.Stdin
			} else {

				//enforce conditions for pkg and user flags
				if pkg {
					if !root {
						log.Fatal("root permissions required to use the specified config")
					}
					if !pkgconfigexists {
						log.Fatal("config not found")
					}
				}
				if usr {
					if root {
						log.Fatal("cannot use specified config as root")
					}
					if !userconfigexists {
						log.Fatal("config not found")
					}
				}

				//error on multiple configs from flags
				if (pkg && usr) || ((pkg || usr) && (confPath != "")) {
					log.Fatal("Error: multiple configs specified")
				}
				//use package config /opt/skywire/skywire.json
				if pkg {
					confPath = skyenv.SkywirePath + "/" + skyenv.ConfigJSON
				}
				//userspace config in $HOME/.skywire/skywire-config.json
				if usr {
					confPath = visorconfig.HomePath() + "/" + skyenv.ConfigName
				}
				if confPath == "" {
					//default config in current dir ./skywire-config.json
					confPath = skyenv.ConfigName
				}
				//enforce .json extension
				if !strings.HasSuffix(confPath, ".json") {
					confPath = confPath + ".json"
				}
				//check for the config file
				if _, err := os.Stat(confPath); err != nil {
					//fail here on no config
					log.WithError(err).Fatal("config file not found")
				}
			}
		}
		// Parse --dmsg-server. Two accepted forms:
		//   <pk>               — let dmsg discovery resolve the address (existing behavior)
		//   <pk>@<host:port>   — skip discovery entirely and dial host:port directly
		// The "@" form is for bootstrapping a visor that can't reach
		// dmsg-discovery yet (fresh install, sealed network, etc.) and
		// for pinning a specific server address regardless of what
		// discovery says. The pinned-failure cap from
		// --dmsg-server-max-attempts still applies — TCP dial failures
		// count as attempts.
		if dmsgServer != "" {
			if i := strings.Index(dmsgServer, "@"); i >= 0 {
				pkPart := dmsgServer[:i]
				addrPart := dmsgServer[i+1:]
				if pkPart == "" || addrPart == "" {
					log.Fatalf("--dmsg-server: invalid pk@host:port form (need both pk and address): %q", dmsgServer)
				}
				var pk cipher.PubKey
				if err := pk.Set(pkPart); err != nil {
					log.WithError(err).Fatalf("--dmsg-server: invalid public key %q", pkPart)
				}
				dmsgServer = pkPart
				dmsgServerAddr = addrPart
			} else {
				var pk cipher.PubKey
				if err := pk.Set(dmsgServer); err != nil {
					log.WithError(err).Fatalf("--dmsg-server: invalid public key %q", dmsgServer)
				}
			}
		}
		logBuildInfo(mLog)
		if launchBrowser {
			hypervisorUI = true
		}
		//warn about creating files & directories as root in non root-owned dir
		if skyenv.OS == "linux" && !androidenv.Detected() {
			//`stat` command on linux will give file ownership whereas os.Stat() does not
			if _, err := exec.LookPath("stat"); err == nil {
				c, _ := filepath.Split(confPath)
				if c == "" {
					c = "./"
				}
				owner, err := script.Exec(`stat -c '%U' ` + c).String()
				if err != nil {
					log.Error("cannot stat: " + c)
				}
				rootOwner, err := script.Exec(`stat -c '%U' /root`).String()
				if err != nil {
					log.Error("cannot stat: /root")
				}
				if (owner != rootOwner) && root {
					log.Warn("writing as root to directory not owned by root")
				}
				if !root && (owner == rootOwner) {
					log.Fatal("Insufficient permissions to write to the specified path")
				}
			}
		}
		if runAsSystray {
			if skyenv.OS == "linux" {
				if root {
					log.Warn("Systray cannot start in userspace when visor is run as root")
				}
			}
		}

	},
	Run: func(cmd *cobra.Command, _ []string) {
		if runSystrayOnly {
			visor.RunTrayOnly(systrayRPCAddr)
			return
		}
		conf, err := loadConfig()
		if err != nil {
			mLog.PackageLogger("visor:config").WithError(err).Fatal("Failed to load config.")
		}
		if hostservice.Started() {
			err := hostservice.Run(conf.CLIAddr, func(ctx context.Context) error { return visor.Run(ctx, conf, options()) })
			if err != nil {
				mLog.WithError(err).Fatal("The service failed.")
			}
			return
		}
		if runAsSystray {
			visor.RunSystray(conf, options())
			return
		}
		// In a shell tab the run's context ends on Ctrl+C or when the tab closes,
		// and the visor's lines stay in that tab, not another, while it stops.
		if w, ok := cmdutil.StderrOfRun(); ok {
			conf.MasterLogger().SetOutput(w)
		}
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		if err := visor.Run(ctx, conf, options()); err != nil {
			mLog.WithError(err).Fatal("a fatal error occurred")
		}
	},
	Version: buildinfo.Version(),
}

// options turns the flags into the visor's start options.
func options() visor.Options {
	var hvs []string
	if remoteHypervisorPKs != "" {
		hvs = strings.Split(remoteHypervisorPKs, ",")
	}
	return visor.Options{
		LoadConfig:            reloadConfig,
		LogLevel:              logLvl,
		PprofMode:             pprofMode,
		PprofAddr:             pprofAddr,
		Hypervisors:           hvs,
		NoHypervisors:         disableHypervisorPKs,
		LaunchBrowser:         launchBrowser,
		NoCSRF:                !useCsrf,
		DmsgServer:            dmsgServer,
		DmsgServerAddr:        dmsgServerAddr,
		DmsgServerMaxAttempts: dmsgServerMaxAttempts,
		StoreLog:              storeLog,
		LogJSON:               logJSON,
		ForceColor:            forceColor,
		PtyFsMountRun:         cliptyfs.MountRun,
		PtyFsMountClear:       cliptyfs.MountClear,
		PtyFsDocuments:        cliptyfs.Documents,
	}
}

// reloadConfig reads the config again for Visor.Reload.
func reloadConfig() (*visorconfig.V1, error) {
	if confPath == visorconfig.Stdin {
		return nil, errors.New("the config was piped via stdin")
	}
	return loadConfig()
}

// loadConfig reads the config the flags point at.
func loadConfig() (*visorconfig.V1, error) {
	log := mLog.PackageLogger("visor:config")

	var r io.Reader

	switch confPath {
	case visorconfig.Stdin:
		log.Info("Reading config from STDIN.")
		r = cmdutil.Stdin()
	case "arg":
		log.Info("Reading config from supplied argument.")
		confPath = visorconfig.Stdin
		r = strings.NewReader(confArg)
	case "":
		fallthrough
	default:
		log.WithField("filepath", confPath).Info()
		f, err := os.ReadFile(filepath.Clean(confPath))
		if err != nil {
			return nil, fmt.Errorf("failed to read config file: %w", err)
		}
		confPath = filepath.Clean(confPath)
		r = bytes.NewReader(f)
	}

	conf, compat, err := visorconfig.Parse(log, r, confPath, visorBuildInfo)
	if err != nil {
		return nil, fmt.Errorf("failed to read in config: %w", err)
	}
	if !compat {
		return nil, errors.New("config version is incompatible")
	}
	if hypervisorUI && conf.Hypervisor == nil {
		config := visorconfig.GenerateWorkDirConfig()
		conf.Hypervisor = &config
	}
	if noHypervisorUI {
		conf.Hypervisor = nil
	}

	// Override local route calculation if --use-rf flag is set
	if useRouteFinder {
		conf.Routing.CalculateRoutes = false
		log.Info("Local route calculation disabled by --use-rf flag, using route finder")
	}

	visorconfig.VisorConfigFile = confPath
	return conf, nil
}

// Execute executes root CLI command.
func Execute() {
	if err := RootCmd.Execute(); err != nil {
		log := mLog.PackageLogger("pre-run")
		log.Fatal("Failed to execute command: ", err)
	}
}
