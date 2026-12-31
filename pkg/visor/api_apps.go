// Package visor pkg/visor/api_apps.go c3-vis-core
// api_apps.go contains app management API methods.
package visor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/router/policy"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// ErrRouterNotAvailable is returned by RPC handlers that need a router before router init
// ends.
var ErrRouterNotAvailable = errors.New("router not available")

// ErrPolicyHookUnavailable means no router.DialHook is installed. It is not reachable now,
// since init_router.go always installs one.
var ErrPolicyHookUnavailable = errors.New("routing-policy hook unavailable")

// Apps implements API.
func (v *Visor) Apps() ([]*appserver.AppState, error) {
	// check app launcher availability
	if v.appL == nil {
		return nil, ErrAppLauncherNotAvailable
	}
	states := v.appL.AppStates()
	for _, st := range states {
		v.annotatePinnedExit(st)
	}
	return states, nil
}

// annotatePinnedExit stamps the boot-time pinned proxy exit on a skysocks-client state.
func (v *Visor) annotatePinnedExit(st *appserver.AppState) {
	if st == nil || st.Name != skyenv.SkysocksClientName {
		return
	}
	st.PinnedExit = v.PinnedProxyExit()
	st.PinnedExitError = v.PinnedProxyExitError()
	// The visor's own pick is not in the config. Report it with the args the
	// client runs with, so `proxy status` and the UI show the live exit.
	if auto := v.ProxyAutoExit(); auto != "" && argValue(st.Args, "--srv") == "" {
		st.AutoExit = auto
		st.Args = append(slices.Clone(st.Args), "--srv", auto)
	}
}

// App implements API.
func (v *Visor) App(appName string) (*appserver.AppState, error) {
	// check app launcher availability
	if v.appL == nil {
		return nil, ErrAppLauncherNotAvailable
	}
	appState, ok := v.appL.AppState(appName)
	if !ok {
		return &appserver.AppState{}, ErrAppProcNotRunning
	}
	v.annotatePinnedExit(appState)
	return appState, nil
}

// StartApp implements API, using the app's LauncherMode or else the visor default.
func (v *Visor) StartApp(appName string) error {
	mode := ""
	if v.conf != nil {
		for _, app := range v.conf.Launcher.Apps {
			if app.Name == appName {
				mode = app.LauncherMode
				break
			}
		}
	}
	return v.StartAppWithMode(appName, mode)
}

// StartAppWithMode implements API with launcher mode override.
// launcherMode can be "internal", "external", or "" for default behavior.
func (v *Visor) StartAppWithMode(appName, launcherMode string) error {
	// check app launcher availability
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	var envs []string
	var err error
	if appName == skyenv.VPNClientName {
		// todo: can we use some kind of app start hook that will be used for both autostart
		// and start? Reason: this is also called in init for autostart

		// check transport manager availability
		if v.tpM == nil {
			return ErrTrpMangerNotAvailable
		}
		ctx, cancel := context.WithTimeout(v.ctx, vpnEnvWait)
		defer cancel()
		maker := vpnEnvMaker(ctx, v.conf, v.dmsgC, v.dmsgDC, v.tpM.TransportRemoteAddrs, v.arUDPAddress)
		envs, err = maker()
		if err != nil {
			return err
		}

		if v.GetVPNClientAddress() == "" {
			return errors.New("VPN server pub key is missing")
		}
	}
	// check process manager availability
	if v.procM != nil {
		return v.appL.StartAppWithMode(appName, nil, envs, launcherMode)
	}
	return ErrProcNotAvailable
}

// SetAppRoutingPolicy swaps an app's routing policy live, using WASM for .wasm and else
// Starlark, and saves it. "none" runs it without one, "" goes back to the visor-wide one.
func (v *Visor) SetAppRoutingPolicy(appName, path string) error {
	if v.router == nil {
		return ErrRouterNotAvailable
	}
	dh := v.router.DialHook()
	hook, ok := dh.(*policy.Hook)
	if !ok || hook == nil {
		return ErrPolicyHookUnavailable
	}

	logger := func(format string, args ...any) {
		v.log.Infof(format, args...)
	}
	provider := newVisorPolicyProvider(v)

	pe, err := loadAppPolicyEngine(path, provider, logger)
	if err != nil {
		return fmt.Errorf("load policy %q: %w", path, err)
	}

	var newEngine policy.Engine
	if pe != nil {
		if werr := pe.watch(logger); werr != nil {
			v.log.WithError(werr).WithField("app", appName).
				Warn("Per-app routing policy hot-reload watcher failed to start; policy still active but won't auto-reload.")
		}
		newEngine = pe.engine
	}
	prev := hook.RegisterApp(appName, newEngine)
	if prev != nil {
		// Close the old engine to free its wazero runtime or fsnotify watcher.
		if cerr := prev.Close(); cerr != nil {
			v.log.WithError(cerr).WithField("app", appName).
				Warn("Closing displaced routing-policy engine returned an error.")
		}
	}
	if newEngine != nil {
		v.pushCloseStack(pe.tag+".app:"+appName+".runtime", newEngine.Close)
		v.log.WithField("app", appName).WithField("source", newEngine.Source()).
			Info("Per-app routing policy installed at runtime.")
	} else {
		v.log.WithField("app", appName).
			Info("Per-app routing policy cleared at runtime.")
	}
	if v.appL == nil {
		return nil
	}
	if err := v.conf.UpdateAppRoutingPolicy(v.appL, appName, path); err != nil {
		return fmt.Errorf("the policy is active but not saved: %w", err)
	}
	return nil
}

// AddApp implement API.
func (v *Visor) AddApp(appName, binaryName string) error {
	// check process manager and app launcher availability
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	return v.conf.AddAppConfig(v.appL, appName, binaryName)
}

// DeleteApp implements API. It stops the proc, removes the app from the config and flushes
// it.
func (v *Visor) DeleteApp(appName string) error {
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	// Tolerate ErrAppProcNotRunning so stopped entries can still be deleted.
	if err := v.StopApp(appName); err != nil &&
		!errors.Is(err, ErrAppProcNotRunning) {
		v.log.WithField("app", appName).WithError(err).
			Warn("DeleteApp: stop returned an error, continuing with config removal")
	}
	return v.conf.DeleteAppConfig(v.appL, appName)
}

// SetAppArgs replaces the app's whole Args slice. The caller tokenizes.
func (v *Visor) SetAppArgs(appName string, args []string) error {
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	return v.conf.UpdateAppArgsFull(v.appL, appName, args)
}

// SetAppEnvFull replaces the app's whole Env slice.
func (v *Visor) SetAppEnvFull(appName string, env []string) error {
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	return v.conf.UpdateAppEnvFull(v.appL, appName, env)
}

// SetAppLauncherMode persists an app's launcher mode, "internal", "external" or empty to
// clear. It applies on the next start.
func (v *Visor) SetAppLauncherMode(appName, mode string) error {
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	return v.conf.UpdateAppLauncherMode(v.appL, appName, mode)
}

// appHelpCache memoizes --help output by exec path and positional args. It is cleared when
// the skywire binary's mtime changes.
var (
	appHelpCacheMu sync.Mutex
	appHelpCache   = make(map[string]appHelpCacheEntry)
)

type appHelpCacheEntry struct {
	mtime int64
	help  string
}

// AppHelp returns the app's --help output, from the skywire binary for in-process apps and
// subcommands, else BinPath/Binary. It is cached per binary mtime.
func (v *Visor) AppHelp(appName string) (string, error) {
	if v.appL == nil {
		return "", ErrAppLauncherNotAvailable
	}
	var ac *appserver.AppConfig
	for i := range v.conf.Launcher.Apps {
		if v.conf.Launcher.Apps[i].Name == appName {
			ac = &v.conf.Launcher.Apps[i]
			break
		}
	}
	if ac == nil {
		return "", fmt.Errorf("app %q not found", appName)
	}

	execPath, helpArgs, err := resolveAppHelpExec(*ac, v.conf.Launcher.BinPath)
	if err != nil {
		return "", err
	}

	mtime, err := mtimeNanos(execPath)
	if err != nil {
		return "", fmt.Errorf("stat %s: %w", execPath, err)
	}
	cacheKey := execPath + "\x00" + strings.Join(helpArgs, "\x00")

	appHelpCacheMu.Lock()
	if entry, ok := appHelpCache[cacheKey]; ok && entry.mtime == mtime {
		appHelpCacheMu.Unlock()
		return entry.help, nil
	}
	appHelpCacheMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// The exec path and args are operator controlled, not user input.
	cmd := exec.CommandContext(ctx, execPath, helpArgs...) //nolint:gosec
	out, runErr := cmd.CombinedOutput()
	// Many binaries exit non-zero on --help, so error only when nothing was printed.
	if len(out) == 0 && runErr != nil {
		return "", fmt.Errorf("exec %s %s: %w", execPath, strings.Join(helpArgs, " "), runErr)
	}
	help := string(out)
	appHelpCacheMu.Lock()
	appHelpCache[cacheKey] = appHelpCacheEntry{mtime: mtime, help: help}
	appHelpCacheMu.Unlock()
	return help, nil
}

// resolveAppHelpExec returns the exec path and args, ending in "--help", for an AppConfig.
func resolveAppHelpExec(ac appserver.AppConfig, binPath string) (string, []string, error) {
	// The leading non-flag args are the subcommand path, such as ["skycoin", "daemon"].
	var positional []string
	for _, a := range ac.Args {
		if strings.HasPrefix(a, "-") {
			break
		}
		positional = append(positional, a)
	}

	if len(positional) > 0 {
		// Embedded subcommand or in-process app — invoke the running
		// skywire binary with the positional path + --help.
		exe, err := os.Executable()
		if err != nil {
			return "", nil, fmt.Errorf("os.Executable: %w", err)
		}
		return exe, append(positional, "--help"), nil
	}

	// With no positional args it is a registered in-process app (pure flag args) or an external
	// binary at BinPath/Binary.
	registryName := ac.Name
	if ac.Binary != "" {
		registryName = ac.Binary
	}
	if _, found := launcher.GetApp(registryName); found {
		exe, err := os.Executable()
		if err != nil {
			return "", nil, fmt.Errorf("os.Executable: %w", err)
		}
		return exe, []string{"app", registryName, "--help"}, nil
	}

	if ac.Binary == "" {
		return "", nil, fmt.Errorf("app %q has no positional args and no binary; can't resolve help target", ac.Name)
	}
	external := filepath.Join(binPath, ac.Binary)
	return external, []string{"--help"}, nil
}

func mtimeNanos(path string) (int64, error) {
	st, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return st.ModTime().UnixNano(), nil
}

// SetAppEnv implements API. Sets / replaces / deletes a KEY=value
// entry on the named app's environment. Empty value deletes.
func (v *Visor) SetAppEnv(appName, key, value string) error {
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	return v.conf.UpdateAppEnv(v.appL, appName, key, value)
}

// SetAppEnvBatch is the multi-key counterpart to SetAppEnv. Single
// config flush + launcher reset for the whole batch.
func (v *Visor) SetAppEnvBatch(appName string, env map[string]string) error {
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	return v.conf.UpdateAppEnvBatch(v.appL, appName, env)
}

// RegisterApp implements API.
func (v *Visor) RegisterApp(procConf appcommon.ProcConfig) (appcommon.ProcKey, error) {
	// check process manager and app launcher availability
	if v.appL == nil {
		return appcommon.ProcKey{}, ErrAppLauncherNotAvailable
	}
	if v.procM != nil {
		return v.appL.RegisterApp(procConf)
	}
	return appcommon.ProcKey{}, ErrProcNotAvailable
}

// DeregisterApp implements API.
func (v *Visor) DeregisterApp(procKey appcommon.ProcKey) error {
	// check process manager and app launcher availability
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	if v.procM != nil {
		return v.appL.DeregisterApp(procKey)
	}
	return ErrProcNotAvailable
}

// StopApp implements API.
func (v *Visor) StopApp(appName string) error {
	// check process manager and app launcher availability
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	if v.procM != nil {
		_, err := v.appL.StopApp(appName) //nolint:errcheck,gosec
		v.closeAppRouteGroups(appName)
		return err
	}
	return ErrProcNotAvailable
}

// closeAppRouteGroups closes all of appName's route groups, on both ends. A group held by no
// conn keeps refreshing its rules and would outlive the app.
func (v *Visor) closeAppRouteGroups(appName string) {
	if v.router == nil || appName == "" {
		return
	}
	if n := v.router.CloseRouteGroupsForApp(appName); n > 0 {
		v.log.WithField("app_name", appName).
			WithField("route_groups", n).
			Info("Closed the stopped app's route groups.")
	}
}

// KillApp implements API.
func (v *Visor) KillApp(appName string) error {
	// check process manager and app launcher availability
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	if v.procM != nil {
		return v.appL.KillApp(appName)
	}
	return ErrProcNotAvailable
}

// vpnEnvWait is how long a start by hand waits for a dmsg server.
const vpnEnvWait = 30 * time.Second

// StartVPNClient implements API.
func (v *Visor) StartVPNClient(pk cipher.PubKey) error {
	return v.StartVPNClientWithMode(pk, "")
}

// StartVPNClientWithMode implements API with launcher mode override.
func (v *Visor) StartVPNClientWithMode(pk cipher.PubKey, launcherMode string) error {
	var envs []string
	var err error
	if v.tpM == nil {
		return ErrTrpMangerNotAvailable
	}
	// check app launcher availability
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	if len(v.conf.Launcher.Apps) == 0 {
		return errors.New("no vpn app configuration found")
	}

	for index, app := range v.conf.Launcher.Apps {
		if app.Name == skyenv.VPNClientName {
			// Only the server key changes. New args would drop the killswitch, and the next config
			// write would save that.
			if len(app.Args) == 0 {
				v.conf.Launcher.Apps[index].Args = []string{"app", skyenv.VPNClientName}
			}
			if err := v.SetAppPK(skyenv.VPNClientName, pk); err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(v.ctx, vpnEnvWait)
			defer cancel()
			maker := vpnEnvMaker(ctx, v.conf, v.dmsgC, v.dmsgDC, v.tpM.TransportRemoteAddrs, v.arUDPAddress)
			envs, err = maker()
			if err != nil {
				return err
			}

			if v.GetVPNClientAddress() == "" {
				return errors.New("VPN server pub key is missing")
			}

			// check process manager availability
			if v.procM != nil {
				return v.appL.StartAppWithMode(skyenv.VPNClientName, v.conf.Launcher.Apps[index].Args, envs, launcherMode)
			}
			return ErrProcNotAvailable
		}
	}
	return errors.New("no vpn app configuration found")
}

// StopVPNClient implements API.
func (v *Visor) StopVPNClient(appName string) error {
	// check process manager and app launcher availability
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	if v.procM != nil {
		_, err := v.appL.StopApp(appName) //nolint:errcheck,gosec
		v.closeAppRouteGroups(appName)
		return err
	}
	return ErrProcNotAvailable
}

// StartSkysocksClient implements API.
func (v *Visor) StartSkysocksClient(serverKey string) error {
	var envs []string
	if v.tpM == nil {
		return ErrTrpMangerNotAvailable
	}
	// check app launcher availability
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	if len(v.conf.Launcher.Apps) == 0 {
		return errors.New("no skysocks-client app configuration found")
	}

	for index, app := range v.conf.Launcher.Apps {
		if app.Name == skyenv.SkysocksClientName {
			if v.GetSkysocksClientAddress() == "" && serverKey == "" {
				return errors.New("skysocks server pub key is missing")
			}

			// Only rewrite the exit key. Replacing all args would drop the operator's other flags and
			// persist that loss.
			if serverKey != "" {
				var pk cipher.PubKey
				if err := pk.Set(serverKey); err != nil {
					return err
				}
				if err := v.SetAppPK(skyenv.SkysocksClientName, pk); err != nil {
					return err
				}
			}
			// Only an entry with no args gets the canonical form, including the subcommand path.
			if len(v.conf.Launcher.Apps[index].Args) == 0 {
				v.conf.Launcher.Apps[index].Args = []string{"app", "skysocks-client", "--srv", v.GetSkysocksClientAddress(), "--addr", skyenv.SkysocksClientAddr}
			} else if !argsContain(v.conf.Launcher.Apps[index].Args, "--addr") {
				if err := v.conf.UpdateAppArg(v.appL, skyenv.SkysocksClientName, "--addr", skyenv.SkysocksClientAddr); err != nil {
					return err
				}
			}

			// check process manager availability
			if v.procM != nil {
				// Unlike StartApp, which passes nil, this passes the configured args.
				return v.appL.StartApp(skyenv.SkysocksClientName, v.conf.Launcher.Apps[index].Args, envs)
			}
			return ErrProcNotAvailable
		}
	}
	return errors.New("no skysocks-client app configuration found")
}

// StopSkysocksClients implements API.
func (v *Visor) StopSkysocksClients() error {
	// check process manager and app launcher availability
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	if v.procM != nil {
		for _, app := range v.conf.Launcher.Apps {
			if !skysocksClientApp(app.Name, app.Args) {
				continue
			}
			if _, err := v.appL.StopApp(app.Name); err != nil { //nolint:errcheck,gosec
				v.log.WithError(err).Warnf("Failed to stop app %s", app.Name)
			}
			v.closeAppRouteGroups(app.Name)
		}
		return nil
	}
	return ErrProcNotAvailable
}

// RestartApp implements API.
func (v *Visor) RestartApp(appName string) error {
	// check app launcher availability
	if v.appL == nil {
		v.log.Warn("app launcher not ready yet")
		return ErrAppLauncherNotAvailable
	}
	if _, ok := v.procM.ProcByName(appName); ok { //nolint:errcheck,gosec
		v.log.Infof("Updated %v password, restarting it", appName)
		// The in-process vpn-client has no exec.Cmd env to carry over, so
		// start it again the way StartApp does, with a fresh vpnEnvMaker env.
		if appName == skyenv.VPNClientName {
			if err := v.StopApp(appName); err != nil {
				return fmt.Errorf("failed to stop %s: %w", appName, err)
			}
			return v.StartApp(appName)
		}
		return v.appL.RestartApp(appName, appName)
	}

	return nil
}

// SetAutoStart implements API.
func (v *Visor) SetAutoStart(appName string, autoStart bool) error {
	// check app launcher availability
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}

	if _, ok := v.appL.AppState(appName); !ok {
		return ErrAppProcNotRunning
	}

	v.log.Infof("Saving auto start = %v for app %v to config", autoStart, appName)
	if err := v.conf.UpdateAppAutostart(v.appL, appName, autoStart); err != nil {
		return err
	}
	// The mailbox starts from its own enable in settings.json, not the config.
	if appName == skymailApp {
		return v.MailSetSettings(visorapi.MailSettingsUpdate{Enable: &autoStart})
	}
	if v.setResolverEnable(appName, autoStart) {
		return v.conf.Flush()
	}
	return nil
}

// setResolverEnable sets the config enable a resolving proxy autostarts from,
// since those apps are added at runtime and have no launcher config row.
func (v *Visor) setResolverEnable(appName string, enable bool) bool {
	switch appName {
	case "dmsgweb":
		if v.conf.DmsgWeb == nil {
			v.conf.DmsgWeb = &visorconfig.DmsgWebConfig{}
		}
		v.conf.DmsgWeb.Enable = enable
		return true
	case "skynetweb":
		if v.conf.SkynetWeb == nil {
			v.conf.SkynetWeb = &visorconfig.SkynetWebConfig{}
		}
		v.conf.SkynetWeb.Enable = enable
		return true
	}
	for i := range v.conf.Resolvers {
		if v.conf.Resolvers[i].AppName() == appName {
			v.conf.Resolvers[i].Enable = enable
			return true
		}
	}
	return false
}

// SetAppWhitelist implements API. It sets the comma-separated PK whitelist for skysocks and
// vpn-server, where empty means all authenticated peers.
func (v *Visor) SetAppWhitelist(appName, whitelist string) error {
	// check app launcher availability
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	allowed := map[string]struct{}{
		skyenv.SkysocksName:  {},
		skyenv.VPNServerName: {},
	}
	if _, ok := allowed[appName]; !ok {
		return fmt.Errorf("app %s does not support a connection whitelist", appName)
	}

	v.log.Infof("Updating %s whitelist (%d chars)", appName, len(whitelist))

	const whitelistArgName = "--whitelist"
	if err := v.conf.UpdateAppArg(v.appL, appName, whitelistArgName, whitelist); err != nil {
		return err
	}

	v.log.Infof("Updated %v whitelist", appName)
	return nil
}

// SetAppNetworkInterface implements API.
func (v *Visor) SetAppNetworkInterface(appName, netifc string) error {
	// check app launcher availability
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}

	if skyenv.VPNServerName != appName {
		return fmt.Errorf("app %s is not allowed to set network interface", appName)
	}

	v.log.Infof("Changing %s network interface to %v", appName, netifc)

	const (
		netifcArgName = "--netifc"
	)
	if err := v.conf.UpdateAppArg(v.appL, appName, netifcArgName, netifc); err != nil {
		return err
	}

	v.log.Infof("Updated %v network interface", appName)

	return nil
}

// SetAppPK implements API.
func (v *Visor) SetAppPK(appName string, pk cipher.PubKey) error {
	allowedToChangePK := func(appName string) bool {
		allowedApps := map[string]struct{}{
			skyenv.SkysocksClientName: {},
			skyenv.VPNClientName:      {},
		}

		_, ok := allowedApps[appName]
		return ok
	}

	if !allowedToChangePK(appName) {
		return fmt.Errorf("app %s is not allowed to change PK", appName)
	}

	v.log.Infof("Changing %s PK to %q", appName, pk)

	const (
		pkArgName = "--srv"
	)
	if err := v.conf.UpdateAppArg(v.appL, appName, pkArgName, pk.String()); err != nil {
		return err
	}

	v.log.Infof("Updated %v PK", appName)

	return nil
}

// SetAppKillswitch implements API.
func (v *Visor) SetAppKillswitch(appName string, killswitch bool) error {
	// check app launcher availability
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}

	if appName != skyenv.VPNClientName {
		return fmt.Errorf("app %s is not allowed to set killswitch", appName)
	}

	v.log.Infof("Setting %s killswitch to %v", appName, killswitch)

	const (
		killSwitchArg = "--killswitch"
	)
	if err := v.conf.UpdateAppArg(v.appL, appName, killSwitchArg, killswitch); err != nil {
		return err
	}

	v.log.Infof("Updated %v killswitch state", appName)

	return nil
}

// SetAppSecure implements API.
func (v *Visor) SetAppSecure(appName string, secure bool) error {
	if appName != skyenv.VPNServerName {
		return fmt.Errorf("app %s is not allowed to change 'secure' parameter", appName)
	}

	v.log.Infof("Setting %s secure to %v", appName, secure)

	const (
		secureArgName = "--secure"
	)
	if err := v.conf.UpdateAppArg(v.appL, appName, secureArgName, secure); err != nil {
		return err
	}
	v.log.Infof("Updated %v secure state", appName)

	return nil
}

// validateAppAddress accepts ":PORT", "*:PORT" and "HOST:PORT", the form config-gen writes.
// Hosts must be IPs or "localhost" since a name may resolve differently later.
func validateAppAddress(address string) error {
	portStr := ""
	switch {
	case strings.HasPrefix(address, "*:"):
		portStr = address[2:]
	case strings.HasPrefix(address, ":"):
		portStr = address[1:]
	default:
		host, port, err := net.SplitHostPort(address)
		if err != nil || host == "" || (net.ParseIP(host) == nil && host != "localhost") {
			return fmt.Errorf("invalid addr value: %s", address)
		}
		portStr = port
	}

	portNumber, err := strconv.Atoi(portStr)
	if err != nil || portNumber < 1025 || portNumber > 65536 {
		return fmt.Errorf("invalid port number: %s", portStr)
	}
	return nil
}

// SetAppAddress implements API.
func (v *Visor) SetAppAddress(appName string, address string) error {
	// check app launcher availability
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}

	if appName != skyenv.SkychatName {
		return fmt.Errorf("app %s is not allowed to set addr", appName)
	}

	if err := validateAppAddress(address); err != nil {
		return err
	}

	v.log.Infof("Setting %s addr to %v", appName, address)

	const (
		addrArg = "--addr"
	)
	if err := v.conf.UpdateAppArg(v.appL, appName, addrArg, address); err != nil {
		return err
	}

	v.log.Infof("Updated %v addr state", appName)

	return nil
}

// SetAppDNS implements API.
func (v *Visor) SetAppDNS(appName string, dnsAddr string) error {
	allowedToChangePK := func(appName string) bool {
		allowedApps := map[string]struct{}{
			skyenv.VPNClientName: {},
		}

		_, ok := allowedApps[appName]
		return ok
	}

	if !allowedToChangePK(appName) {
		return fmt.Errorf("app %s is not allowed to change DNS Address", appName)
	}

	v.log.Infof("Changing %s DNS Address to %q", appName, dnsAddr)

	const (
		pkArgName = "--dns"
	)

	if err := v.conf.UpdateAppArg(v.appL, appName, pkArgName, dnsAddr); err != nil {
		return err
	}

	v.log.Infof("Updated %v DNS Address", appName)

	return nil
}

// DoCustomSetting implents API.
func (v *Visor) DoCustomSetting(appName string, customSetting map[string]any) error {
	v.log.Infof("Changing %s Settings to %v", appName, customSetting)
	if v.appL == nil {
		return ErrAppLauncherNotAvailable
	}
	if err := v.conf.DeleteAppArg(v.appL, appName); err != nil {
		v.log.Warn("An error occurs deleting old arguments.")
		return err
	}

	if value, ok := customSetting["appPort"]; ok && value != 0 {
		if err := v.conf.UpdateAppPort(v.appL, appName, customSetting["appPort"].(uint16)); err != nil {
			return err
		}
		delete(customSetting, "appPort")
	}

	if err := v.conf.UpdateAppArgBatch(v.appL, appName, customSetting); err != nil {
		return err
	}

	v.log.Info("Updated Settings.")

	return nil
}

// SetAppDetailedStatus implements API.
func (v *Visor) SetAppDetailedStatus(appName, status string) error {
	proc, ok := v.procM.ProcByName(appName)
	if !ok {
		return ErrAppProcNotRunning
	}

	proc.SetDetailedStatus(status)

	return nil
}

// SetAppError implements API.
func (v *Visor) SetAppError(appName, appErr string) error {
	proc, ok := v.procM.ProcByName(appName)
	if !ok {
		return ErrAppProcNotRunning
	}

	v.log.Infof("Setting error %v for app %v", appErr, appName)
	proc.SetError(appErr)

	return nil
}

// LogsSince implements API.
func (v *Visor) LogsSince(timestamp time.Time, appName string) ([]string, error) {
	proc, ok := v.procM.ProcByName(appName)
	if !ok {
		return v.logsSinceStopped(timestamp, appName)
	}

	res, err := proc.Logs().LogsSince(timestamp)
	if err != nil {
		return nil, err
	}

	return res, nil
}

// logsSinceStopped reads the log file a configured app left when it stopped,
// so the output of an app that ran and exited can still be read.
func (v *Visor) logsSinceStopped(timestamp time.Time, appName string) ([]string, error) {
	configured := false
	if v.conf != nil {
		for _, app := range v.conf.Launcher.Apps {
			if app.Name == appName {
				configured = true
				break
			}
		}
	}
	if !configured {
		return nil, fmt.Errorf("proc of app name '%s' is not found", appName)
	}
	store, err := appcommon.LogStoreFileOpen(filepath.Join(v.conf.LocalPath, appName+"_log.db"), appName)
	if err != nil {
		return nil, fmt.Errorf("app %s is not running and has no saved logs: %w", appName, err)
	}
	return store.LogsSince(timestamp)
}

// RecentAppLog implements API. It returns appName's recent events and log lines in time
// order at or above level, which defaults to "debug".
func (v *Visor) RecentAppLog(appName, level string) ([]string, error) {
	minLevel, err := logging.LevelFromString(level)
	if err != nil {
		minLevel = logging.DebugLevel
	}
	recs := v.RecentAppLogMerged(appName, minLevel)
	out := make([]string, 0, len(recs))
	for _, r := range recs {
		out = append(out, r.Format())
	}
	return out, nil
}

// GetAppStats implements API.
func (v *Visor) GetAppStats(appName string) (appserver.AppStats, error) {
	stats, err := v.procM.Stats(appName)
	if err != nil {
		return appserver.AppStats{}, err
	}

	return stats, nil
}

// GetAppError implements API.
func (v *Visor) GetAppError(appName string) (string, error) {
	appErr, _ := v.procM.ErrorByName(appName)
	return appErr, nil
}

// GetAppConnectionsSummary implements API.
func (v *Visor) GetAppConnectionsSummary(appName string) ([]appserver.ConnectionSummary, error) {
	// check process manager availability
	if v.procM != nil {
		cSummary, err := v.procM.ConnectionsSummary(appName)
		if err != nil {
			return nil, err
		}
		return cSummary, nil
	}
	return nil, ErrProcNotAvailable
}

// GetVPNClientAddress get PK address of server set on vpn-client
func (v *Visor) GetVPNClientAddress() string {
	return v.appArgValue(skyenv.VPNClientName, "srv")
}

// GetSkysocksClientAddress get PK address of server set on skysocks-client
func (v *Visor) GetSkysocksClientAddress() string {
	return v.appArgValue(skyenv.SkysocksClientName, "srv")
}

// appArgValue returns the value of a string flag in the config args of appName.
func (v *Visor) appArgValue(appName, flag string) string {
	for _, a := range v.conf.Launcher.Apps {
		if a.Name == appName {
			return visorconfig.AppArgValue(a.Args, flag)
		}
	}
	return ""
}
