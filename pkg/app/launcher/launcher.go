// Package launcher pkg/app/launcher/launcher.go c2-vis-appsvc
package launcher

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/router"
	"github.com/skycoin/skywire/pkg/util/pathutil"
)

const (
	appsPIDFileName = "apps-pid.txt"
)

// Launcher associated errors.
var (
	ErrAppNotFound   = errors.New("app not found")
	ErrAppNotRunning = errors.New("app not running")
)

// AppLauncher is responsible for launching and keeping track of app states.
type AppLauncher struct {
	conf  AppLauncherConfig
	log   logging.FieldLogger
	r     router.Router
	procM appserver.ProcManager
	apps  map[string]appserver.AppConfig
	mx    sync.Mutex

	// restarts holds the apps that end by themselves, see restart.go.
	restarts map[string]*appRestart
	// extraEnvs is the env each app was last started with besides its config, such as the
	// addresses the VPN has to route around.
	extraEnvs map[string][]string
}

// AppLauncherConfig configures the launcher.
type AppLauncherConfig struct {
	VisorPK       cipher.PubKey
	Apps          []appserver.AppConfig
	ServerAddr    string
	BinPath       string
	LocalPath     string
	DisplayNodeIP bool
}

// ResetConfig resets the launcher config.
func (l *AppLauncher) ResetConfig(conf AppLauncherConfig) {
	l.mx.Lock()
	defer l.mx.Unlock()

	apps := make(map[string]appserver.AppConfig, len(conf.Apps))
	for _, ac := range conf.Apps {
		apps[ac.Name] = ac
	}
	// The visor adds internal apps such as pty and skymail outside the
	// config's list. A config change must not drop them.
	for name, ac := range l.apps {
		if _, ok := apps[name]; !ok && ac.LauncherMode == string(appcommon.RunModeInternal) {
			apps[name] = ac
		}
	}
	l.apps = apps

	// Update individual fields only, because changing app directories causes trouble.
	l.conf.VisorPK = conf.VisorPK
	l.conf.Apps = conf.Apps
	l.conf.ServerAddr = conf.ServerAddr
}

// SetAppAutoStart changes one app's autostart in place, so the apps the visor
// adds at runtime stay listed. It reports whether the launcher has the app.
func (l *AppLauncher) SetAppAutoStart(name string, autoStart bool) bool {
	l.mx.Lock()
	defer l.mx.Unlock()
	ac, ok := l.apps[name]
	if !ok {
		return false
	}
	ac.AutoStart = autoStart
	l.apps[name] = ac
	return true
}

// NewLauncher creates a new launcher.
func NewLauncher(log logging.FieldLogger, conf AppLauncherConfig, dmsgC *dmsg.Client, r router.Router, procM appserver.ProcManager) (*AppLauncher, error) {
	launcher := &AppLauncher{
		conf:  conf,
		log:   log,
		r:     r,
		procM: procM,
		mx:    sync.Mutex{},
	}

	// Ensure the existence of directories.
	if err := ensureDir(&launcher.conf.BinPath); err != nil {
		return nil, err
	}
	if err := ensureDir(&launcher.conf.LocalPath); err != nil {
		return nil, err
	}

	// Prepare networks.
	skyN := appnet.NewSkywireNetworker(log.WithField("_", appnet.TypeSkynet), r)
	if err := appnet.AddNetworker(appnet.TypeSkynet, skyN); err != nil {
		return nil, err
	}
	dmsgN := appnet.NewDMSGNetworker(dmsgC)
	if err := appnet.AddNetworker(appnet.TypeDmsg, dmsgN); err != nil {
		return nil, err
	}

	// Kill old processes.
	if err := launcher.killHangingProcesses(); err != nil {
		return nil, err
	}

	// Prepare apps (autostart if necessary).
	apps := make(map[string]appserver.AppConfig, len(conf.Apps))
	for _, ac := range conf.Apps {
		apps[ac.Name] = ac
	}
	launcher.apps = apps

	return launcher, nil
}

// EnvMaker makes a list of environment variables with their values set
// It is used to let other code to decide how environment variables should be built
type EnvMaker func() ([]string, error)

// EnvMap is a mapping from application name to environment maker function
type EnvMap map[string]EnvMaker

// AutoStart starts the marked apps. Those in envMap start in the background, as their env may
// have to wait for the network, which must not hold up the others.
func (l *AppLauncher) AutoStart(envMap EnvMap) {
	log := l.log.WithField("func", "AutoStart")
	start := func(name string, args []string, makeEnvs EnvMaker) {
		var envs []string
		var err error
		if makeEnvs != nil {
			envs, err = makeEnvs()
		}
		if err == nil {
			err = l.StartApp(name, args, envs)
		}
		if err != nil {
			log.WithError(err).
				WithField("app_name", name).
				WithField("args", args).
				WithField("envs", envs).
				Warn("Failed to start app.")
		}
	}

	l.mx.Lock()
	marked := make([]appserver.AppConfig, 0, len(l.apps))
	for _, ac := range l.apps {
		if ac.AutoStart {
			marked = append(marked, ac)
		}
	}
	l.mx.Unlock()

	for _, ac := range marked {
		if makeEnvs, ok := envMap[ac.Name]; ok {
			go start(ac.Name, ac.Args, makeEnvs)
			continue
		}
		start(ac.Name, ac.Args, nil)
	}
}

// AppState returns a single app state of given name.
func (l *AppLauncher) AppState(name string) (*appserver.AppState, bool) {
	l.mx.Lock()
	defer l.mx.Unlock()

	ac, ok := l.apps[name]
	if !ok {
		return nil, false
	}
	state := &appserver.AppState{AppConfig: ac, Status: appserver.AppStatusStopped}
	// Check for stored error first (persists after proc cleanup)
	var savedError string
	if err, ok := l.procM.ErrorByName(ac.Name); ok && err != "" {
		savedError = err
		state.DetailedStatus = err
		state.Status = appserver.AppStatusErrored
	}
	if proc, ok := l.procM.ProcByName(ac.Name); ok {
		procStatus := proc.DetailedStatus()
		connSummary := proc.ConnectionsSummary()
		// Runtime only. An operator reads the OTP from the hypervisor app list to log in to the
		// app's UI.
		state.OTP = proc.OTP()
		for network, peers := range proc.ConnectionPeers() {
			if state.ConnectionNetworks == nil {
				state.ConnectionNetworks = make(map[string]int)
			}
			state.ConnectionNetworks[network] = len(peers)
		}
		if connSummary != nil {
			state.Status = appserver.AppStatusRunning
			state.DetailedStatus = procStatus
		} else if proc.Running() && procStatus == appserver.AppDetailedStatusRunning {
			// App is running but doesn't use connections (e.g. skynet server)
			state.Status = appserver.AppStatusRunning
			state.DetailedStatus = procStatus
		} else if proc.Running() && isRawProcessApp(ac) {
			// Raw external apps (skycoin-daemon, skycoin-web) never report "Running" or a
			// ConnectionsSummary, so trust IsRunning, like systemd's Type=simple.
			state.Status = appserver.AppStatusRunning
			state.DetailedStatus = appserver.AppDetailedStatusRunning
		} else if savedError != "" {
			// Proc exists but not running — preserve the saved error
			state.DetailedStatus = savedError
			state.Status = appserver.AppStatusErrored
		} else {
			state.DetailedStatus = procStatus
		}
		switch procStatus {
		case appserver.AppDetailedStatusVPNConnecting, appserver.AppDetailedStatusStarting, appserver.AppDetailedStatusReconnecting:
			// Do not downgrade raw-process apps promoted to Running above, since they never call
			// SetDetailedStatus.
			if !(proc.Running() && isRawProcessApp(ac)) {
				state.Status = appserver.AppStatusStarting
				state.DetailedStatus = procStatus
			}
		}
	}
	return state, true
}

// AppStates returns list of AppStates for all registered apps.
func (l *AppLauncher) AppStates() []*appserver.AppState {
	// Collect app names under lock to avoid race on l.apps map
	l.mx.Lock()
	names := make([]string, 0, len(l.apps))
	for _, app := range l.apps {
		names = append(names, app.Name)
	}
	l.mx.Unlock()

	// l.apps is a map, so sort by name to keep the order stable for the UI and the CLI.
	slices.Sort(names)

	var states []*appserver.AppState
	for _, name := range names {
		state, _ := l.AppState(name)
		states = append(states, state)
	}
	return states
}

// StartApp starts cmd with given args and env.
// If 'args' is nil, default args will be used.
func (l *AppLauncher) StartApp(cmd string, args, envs []string) error {
	return l.StartAppWithMode(cmd, args, envs, "")
}

// StartAppWithMode starts cmd with given args, env, and launcher mode override.
// launcherMode can be "internal", "external", or "" for default behavior.
func (l *AppLauncher) StartAppWithMode(cmd string, args, envs []string, launcherMode string) error {
	l.mx.Lock()
	defer l.mx.Unlock()

	l.restartCancel(cmd)
	return l.startAppWithMode(cmd, args, envs, launcherMode)
}

// RegisterApp registers a proc for an external app to use.
func (l *AppLauncher) RegisterApp(procConf appcommon.ProcConfig) (appcommon.ProcKey, error) {
	l.mx.Lock()
	defer l.mx.Unlock()

	return l.procM.Register(procConf)
}

// DeregisterApp de registers the proc used by an external.
func (l *AppLauncher) DeregisterApp(procKey appcommon.ProcKey) error {
	l.mx.Lock()
	defer l.mx.Unlock()

	return l.procM.Deregister(procKey)
}

func (l *AppLauncher) startAppWithMode(cmd string, args, envs []string, launcherMode string) error {
	log := l.log.WithField("func", "StartApp").WithField("cmd", cmd)

	// Obtain associated app config.
	ac, ok := l.apps[cmd]
	if !ok {
		return ErrAppNotFound
	}

	if args != nil {
		ac.Args = args
	}

	// launcherMode overrides the app's saved preference. Without it the preference applies,
	// so autostart honors the operator's choice.
	if launcherMode == "" {
		launcherMode = ac.LauncherMode
	}
	forceExternal := false
	if launcherMode != "" {
		acCopy := ac
		switch appcommon.RunMode(launcherMode) {
		case appcommon.RunModeInternal:
			// Force internal: clear binary
			acCopy.Binary = ""
		case appcommon.RunModeExternal:
			forceExternal = true
			// Force external: ensure binary is set
			if ac.Binary == "" {
				// Use default binary name (app name)
				acCopy.Binary = cmd
			}
		}
		ac = acCopy
	}

	// Make proc config.
	procConf, err := makeProcConfig(l.conf, ac, envs)
	if err != nil {
		return err
	}
	// An app built into this binary still resolves to its in-process func. To
	// run it as its own process, exec this binary as "skywire app <name>".
	if forceExternal && procConf.RunFunc != nil {
		if err := externalize(&procConf, ac.Binary); err != nil {
			return err
		}
	}
	// Start proc and persist pid.
	pid, err := l.procM.Start(procConf)
	if err != nil {
		return err
	}
	if l.extraEnvs == nil {
		l.extraEnvs = make(map[string][]string)
	}
	l.extraEnvs[cmd] = envs
	if err := l.persistPID(cmd, pid); err != nil {
		log.WithError(err).Warn("Failed to persist pid.")
	}

	// Watch for exit and restart if the policy is not Never, at one goroutine per running
	// app.
	if rp := appcommon.RestartPolicy(ac.RestartPolicy); rp != appcommon.RestartNever {
		proc, _ := l.procM.ProcByName(cmd)
		go l.watchAndRestart(cmd, proc, args, envs, launcherMode, rp)
	}

	return nil
}

// StopApp stops a running app. A RestartPolicy=Always app is restarted at once, so a
// stray stop cannot lock an operator out. To disable it, remove it and restart.
func (l *AppLauncher) StopApp(name string) (*appserver.Proc, error) {
	log := l.log.WithField("func", "StopApp").WithField("app_name", name)

	l.mx.Lock()
	pending := l.restartCancel(name)
	l.mx.Unlock()

	proc, ok := l.procM.ProcByName(name)
	if !ok {
		if pending {
			// It had ended and was about to start again.
			return nil, nil //nolint:nilnil
		}
		return nil, ErrAppNotRunning
	}

	// Capture the AppConfig before the stop, to re-Start with the same args, envs and mode.
	l.mx.Lock()
	ac, configured := l.apps[name]
	envs := l.extraEnvs[name]
	l.mx.Unlock()

	if err := l.procM.Stop(name); err != nil {
		log.WithError(err).Warn("Failed to stop app.")
		return proc, err
	}

	if configured && appcommon.RestartPolicy(ac.RestartPolicy) == appcommon.RestartAlways {
		log.Info("RestartPolicy=Always: auto-restarting after operator stop (lockout safety)")
		// Restart in a goroutine so StopApp returns promptly. The 1s backoff matches
		// watchAndRestart.
		go func() {
			time.Sleep(restartBackoff)
			if err := l.StartApp(name, ac.Args, envs); err != nil {
				log.WithError(err).Error("Always-policy auto-restart failed")
			}
		}()
	}

	return proc, nil
}

// KillApp ends an app, also one that hangs while it starts. An app that does not run is no
// error.
func (l *AppLauncher) KillApp(name string) error {
	_, err := l.StopApp(name) //nolint:errcheck // checked below
	if errors.Is(err, ErrAppNotRunning) || errors.Is(err, appserver.ErrNoSuchApp) {
		return nil
	}
	return err
}

// RestartApp restarts a running app.
func (l *AppLauncher) RestartApp(name, binary string) error {
	l.log.WithField("func", "RestartApp").WithField("app_name", name).
		Info("Restarting app...")

	l.mx.Lock()
	envs := l.extraEnvs[name]
	l.mx.Unlock()

	if _, err := l.StopApp(name); err != nil { //nolint:errcheck // checked here
		return fmt.Errorf("failed to stop %s: %w", name, err)
	}

	if err := l.StartApp(binary, nil, envs); err != nil {
		return fmt.Errorf("failed to start %s: %w", name, err)
	}

	return nil
}

func makeProcConfig(lc AppLauncherConfig, ac appserver.AppConfig, envs []string) (appcommon.ProcConfig, error) {

	// Honor AppConfig WorkDir override; fall back to per-app default.
	workDir := ac.WorkDir
	if workDir == "" {
		workDir = filepath.Join(lc.LocalPath, ac.Name)
	}

	// The proc's HOME is the pinned User's home, else the visor's. It expands ~ in args and
	// env, as exec runs no shell, and is injected as HOME.
	procHome := ""
	if ac.User != "" {
		if u, err := user.Lookup(ac.User); err == nil {
			procHome = u.HomeDir
		}
	}
	if procHome == "" {
		procHome = os.Getenv("HOME")
	}

	expandedArgs := expandHomeAll(ac.Args, procHome)

	// Merge per-app env on top of the launcher's base env. Per-app
	// values land later so they win on duplicate keys.
	mergedEnvs := append([]string(nil), envs...)
	mergedEnvs = append(mergedEnvs, ac.Env...)
	mergedEnvs = expandHomeAllEnv(mergedEnvs, procHome)
	// Inject HOME unless the operator set it, or a proc under another UID writes to the
	// visor's home.
	if procHome != "" && !envHasKey(mergedEnvs, "HOME") {
		mergedEnvs = append(mergedEnvs, "HOME="+procHome)
	}

	procConf := appcommon.ProcConfig{
		AppName:     ac.Name,
		AppSrvAddr:  lc.ServerAddr,
		ProcKey:     appcommon.RandProcKey(),
		ProcArgs:    expandedArgs,
		ProcEnvs:    mergedEnvs,
		ProcWorkDir: workDir,
		VisorPK:     lc.VisorPK,
		RoutingPort: ac.Port,
		BinaryLoc:   filepath.Join(lc.BinPath, ac.Binary),
		LogDBLoc:    filepath.Join(lc.LocalPath, ac.Name+"_log.db"),
		ProcUser:    ac.User,
		ProcGroup:   ac.Group,
	}

	// Look up the in-process func by Binary, or by Name if Binary is empty, so instances like
	// skynet-3435 share one.
	if ac.Binary == "" {
		if runFunc, found := GetApp(ac.Name); found {
			procConf.RunFunc = runFunc
		}
	} else {
		// Binary is set - try to find internal app by binary name first
		if runFunc, found := GetApp(ac.Binary); found {
			procConf.RunFunc = runFunc
			// Clear BinaryLoc since we're using internal function
			procConf.BinaryLoc = ""
		}
	}

	// Record the dispatch mode explicitly so consumers need not derive it from RunFunc.
	if procConf.RunFunc != nil {
		procConf.RunMode = appcommon.RunModeInternal
		// Strip the "app <name>" prefix for in-process apps. pflag treats it as positionals and
		// stops honoring later bare bool flags.
		if a := procConf.ProcArgs; len(a) >= 2 && a[0] == "app" {
			procConf.ProcArgs = a[2:]
		}
	} else {
		procConf.RunMode = appcommon.RunModeExternal
	}

	// Carry the restart policy to the proc, which watchAndRestart reads after exit.
	procConf.Restart = appcommon.RestartPolicy(ac.RestartPolicy)

	err := ensureDir(&procConf.ProcWorkDir)
	return procConf, err
}

// expandHome replaces a leading "~/" or bare "~" with home. "~user/..." is left alone,
// and s is unchanged if home is empty.
func expandHome(s, home string) string {
	if home == "" {
		return s
	}
	if s == "~" {
		return home
	}
	if strings.HasPrefix(s, "~/") {
		return home + s[1:]
	}
	return s
}

// expandHomeAll runs expandHome on every arg in a slice; returns a
// fresh slice so the input AppConfig isn't mutated in place.
func expandHomeAll(args []string, home string) []string {
	if home == "" || len(args) == 0 {
		return args
	}
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = expandHome(a, home)
	}
	return out
}

// expandHomeAllEnv runs expandHome on the value of each KEY=VALUE entry.
func expandHomeAllEnv(env []string, home string) []string {
	if home == "" || len(env) == 0 {
		return env
	}
	out := make([]string, len(env))
	for i, kv := range env {
		before, after, ok := strings.Cut(kv, "=")
		if !ok {
			out[i] = kv
			continue
		}
		key, value := before, after
		out[i] = key + "=" + expandHome(value, home)
	}
	return out
}

// envHasKey reports whether env has KEY=, so an operator's explicit HOME is not
// overwritten.
func envHasKey(env []string, key string) bool {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return true
		}
	}
	return false
}

// isRawProcessApp reports whether the app speaks no appserver IPC, such as
// 'skywire skycoin daemon'. In-process and 'skywire app <name>' apps do speak it.
func isRawProcessApp(ac appserver.AppConfig) bool {
	// In-process registry hit by name → not raw.
	if _, found := GetApp(ac.Name); found {
		return false
	}
	// Multi-instance: registry hit by binary → not raw
	// (skysocks-client-2 → "skysocks-client" func).
	if ac.Binary != "" {
		if _, found := GetApp(ac.Binary); found {
			return false
		}
	}
	// 'skywire app <name>' wrapper — also speaks IPC.
	if len(ac.Args) > 0 && ac.Args[0] == "app" {
		return false
	}
	// Anything else (cobra subcommand, third-party binary) is raw.
	return true
}

func ensureDir(path *string) error {
	var err error
	if *path, err = filepath.Abs(*path); err != nil {
		return fmt.Errorf("failed to expand path: %s", err)
	}
	if _, err := os.Stat(*path); !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err := os.MkdirAll(*path, 0750); err != nil {
		return fmt.Errorf("failed to create dir: %s", err)
	}
	return nil
}

// <<< PID management >>>

func (l *AppLauncher) pidFile() (*os.File, error) {
	return os.OpenFile(filepath.Join(l.conf.LocalPath, appsPIDFileName), os.O_RDWR|os.O_CREATE, 0600) //nolint:gosec
}

func (l *AppLauncher) persistPID(appName string, pid appcommon.ProcID) error {
	if pid <= 0 {
		// An app run in-process has no process of its own to kill later.
		return nil
	}
	log := l.log.
		WithField("func", "persistPID").
		WithField("app_name", appName).
		WithField("pid", pid)

	pidF, err := l.pidFile()
	if err != nil {
		return err
	}
	pidFName := pidF.Name()
	log = log.WithField("pid_file", pidFName)

	if err := pidF.Close(); err != nil {
		log.WithError(err).Warn("Failed to close PID file.")
	}

	data := fmt.Sprintf("%s %d %s\n", appName, pid, procStartMark(int(pid)))
	if err := pathutil.AtomicAppendToFile(pidFName, []byte(data)); err != nil {
		log.WithError(err).Warn("Failed to save PID to file.")
	}

	return nil
}

func (l *AppLauncher) killHangingProcesses() error {
	log := l.log.WithField("func", "killHangingProcesses")

	pidF, err := l.pidFile()
	if err != nil {
		return err
	}
	filename := pidF.Name()
	log = log.WithField("pid_file", filename)

	scan := bufio.NewScanner(pidF)
	for scan.Scan() {
		// The name may hold spaces, the pid and the start mark do not.
		line := strings.Fields(scan.Text())
		if len(line) < 3 {
			// Files of older versions have no start mark, and their pid may be cut short.
			continue
		}
		pid, err := strconv.Atoi(line[len(line)-2])
		if err != nil {
			log.WithError(err).Warnf("skipping malformed pid-file line: %q", scan.Text())
			continue
		}
		l.killHangingProc(strings.Join(line[:len(line)-2], " "), pid, line[len(line)-1])
	}
	if err = pidF.Close(); err != nil {
		log.WithError(err).Error("Failed to close file")
	}

	// empty file
	if err = pathutil.AtomicWriteFile(filename, []byte{}); err != nil {
		log.WithError(err).Error("Failed to empty pid file.")
	}

	return nil
}

// killHangingProc kills the process an earlier run of the visor started, unless its pid belongs
// to another process by now.
func (l *AppLauncher) killHangingProc(appName string, pid int, startMark string) {
	// os.FindProcess(0) checks pidfd first, which kills the whole app before Android 12.
	if pid <= 0 || procStartMark(pid) != startMark {
		return
	}
	log := l.log.WithField("app_name", appName).WithField("pid", pid)

	p, err := os.FindProcess(pid)
	if err != nil {
		if runtime.GOOS != "windows" {
			log.Info("Process not found.")
		}
		return
	}

	err = p.Signal(syscall.SIGKILL)
	if err != nil {
		return
	}
	log.Info("Killed hanging child process that ran previously with this visor.")
}

// externalize makes an in-process app's config run "<exe> app <name> <args>" as its own
// process, for example to pick up the binary's file capabilities.
func externalize(pc *appcommon.ProcConfig, name string) error {
	// "skywire app skysocks" and "skywire app skynet" only group the server and the client.
	switch name {
	case "skysocks", "skynet":
		name += "-srv"
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("run %s as its own process: %w", name, err)
	}
	pc.RunFunc = nil
	pc.BinaryLoc = exe
	pc.ProcArgs = append([]string{"app", name}, pc.ProcArgs...)
	pc.RunMode = appcommon.RunModeExternal
	return nil
}
