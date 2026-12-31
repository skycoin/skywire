// Package visorconfig pkg/visor/visorconfig/v1_runtime.go c3-vis-core
//
// The changes of the V1 config that the running app launcher must see too.

package visorconfig

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"

	"github.com/skycoin/skywire/pkg/app/appserver/spec"
	"github.com/skycoin/skywire/pkg/routing"
)

// AppLauncher is the part of the app launcher that a config change updates.
type AppLauncher interface {
	ResetConfig(conf spec.AppLauncherConfig)
	SetAppAutoStart(name string, autoStart bool) bool
}

// UpdateAppAutostart sets an app's autostart and flushes the config if changed.
func (v1 *V1) UpdateAppAutostart(launch AppLauncher, appName string, autoStart bool) error {
	v1.mu.Lock()
	defer v1.mu.Unlock()
	conf := v1.Launcher
	changed := false
	for i := range conf.Apps {
		if conf.Apps[i].Name == appName {
			conf.Apps[i].AutoStart = autoStart
			changed = true
			break
		}
	}
	// In place: a reset to the config's list would drop the apps the visor
	// adds at runtime, such as skymail.
	launch.SetAppAutoStart(appName, autoStart)
	if !changed {
		return nil
	}
	return v1.flush(v1)
}

// UpdateAppArg updates an app's CLI flag and flushes the config if changed.
func (v1 *V1) UpdateAppArg(launch AppLauncher, appName, argName string, value any) error {
	v1.mu.Lock()
	defer v1.mu.Unlock()

	conf := v1.Launcher

	var configChanged bool
	switch val := value.(type) {
	case string:
		configChanged = updateStringArg(conf, appName, argName, val)
	case bool:
		configChanged = updateBoolArg(conf, appName, argName, val)
	default:
		return fmt.Errorf("invalid arg type %T", value)
	}

	if !configChanged {
		return nil
	}
	launch.ResetConfig(spec.AppLauncherConfig{
		VisorPK:       v1.PK,
		Apps:          conf.Apps,
		ServerAddr:    conf.ServerAddr,
		DisplayNodeIP: conf.DisplayNodeIP,
	})
	return v1.flush(v1)
}

// UpdateAppArgBatch updates several CLI flags of an app and flushes the config if changed.
func (v1 *V1) UpdateAppArgBatch(launch AppLauncher, appName string, args map[string]any) error {
	v1.mu.Lock()
	defer v1.mu.Unlock()

	conf := v1.Launcher

	configChanged, err := applyBatchArgs(conf, appName, args)
	if err != nil {
		return err
	}
	if !configChanged {
		return nil
	}
	launch.ResetConfig(spec.AppLauncherConfig{
		VisorPK:       v1.PK,
		Apps:          conf.Apps,
		ServerAddr:    conf.ServerAddr,
		DisplayNodeIP: conf.DisplayNodeIP,
	})
	return v1.flush(v1)
}

// UpdateAppEnv sets or deletes (empty value) a KEY=value in an app's Env, flushing and
// resetting the launcher so it applies at the next start.
func (v1 *V1) UpdateAppEnv(launch AppLauncher, appName, key, value string) error {
	v1.mu.Lock()
	defer v1.mu.Unlock()

	if key == "" {
		return fmt.Errorf("env key must not be empty")
	}

	conf := v1.Launcher
	configChanged := updateEnvEntry(conf, appName, key, value)
	if !configChanged {
		return nil
	}
	launch.ResetConfig(spec.AppLauncherConfig{
		VisorPK:       v1.PK,
		Apps:          conf.Apps,
		ServerAddr:    conf.ServerAddr,
		DisplayNodeIP: conf.DisplayNodeIP,
	})
	return v1.flush(v1)
}

// UpdateAppEnvBatch is UpdateAppEnv for many keys, with one flush and launcher reset. An
// empty value deletes its key.
func (v1 *V1) UpdateAppEnvBatch(launch AppLauncher, appName string, env map[string]string) error {
	v1.mu.Lock()
	defer v1.mu.Unlock()

	conf := v1.Launcher
	configChanged := false
	for key, value := range env {
		if key == "" {
			return fmt.Errorf("env key must not be empty")
		}
		if updateEnvEntry(conf, appName, key, value) {
			configChanged = true
		}
	}
	if !configChanged {
		return nil
	}
	launch.ResetConfig(spec.AppLauncherConfig{
		VisorPK:       v1.PK,
		Apps:          conf.Apps,
		ServerAddr:    conf.ServerAddr,
		DisplayNodeIP: conf.DisplayNodeIP,
	})
	return v1.flush(v1)
}

// updateEnvEntry replaces, deletes (empty value) or appends a KEY=value in an app's Env. It
// returns true if Env changed, so the caller knows to flush.
func updateEnvEntry(conf *Launcher, appName, key, value string) bool {
	prefix := key + "="
	desired := key + "=" + value
	for i := range conf.Apps {
		if conf.Apps[i].Name != appName {
			continue
		}
		// Look for an existing entry with this key.
		for j := range conf.Apps[i].Env {
			if !strings.HasPrefix(conf.Apps[i].Env[j], prefix) {
				continue
			}
			if value == "" {
				conf.Apps[i].Env = append(conf.Apps[i].Env[:j], conf.Apps[i].Env[j+1:]...)
				return true
			}
			if conf.Apps[i].Env[j] == desired {
				return false
			}
			conf.Apps[i].Env[j] = desired
			return true
		}
		// No existing entry; nothing to delete.
		if value == "" {
			return false
		}
		conf.Apps[i].Env = append(conf.Apps[i].Env, desired)
		return true
	}
	// App not found — silently no-op, mirrors UpdateAppArg's behavior
	// (it iterates and just doesn't match).
	return false
}

// UpdateAppPort update app port for communicat with visor
func (v1 *V1) UpdateAppPort(launch AppLauncher, appName string, port uint16) error {
	v1.mu.Lock()
	defer v1.mu.Unlock()
	requestPort := routing.Port(port)
	conf := v1.Launcher
	appExist := false
	for _, app := range conf.Apps {
		if app.Name == appName {
			appExist = true
		} else if app.Port == requestPort {
			return fmt.Errorf("requested port is busy")
		}
	}
	for i := range conf.Apps {
		if conf.Apps[i].Name == appName {
			conf.Apps[i].Port = requestPort
		}
	}
	if !appExist {
		return fmt.Errorf("app not available")
	}

	launch.ResetConfig(spec.AppLauncherConfig{
		VisorPK:       v1.PK,
		Apps:          conf.Apps,
		ServerAddr:    conf.ServerAddr,
		DisplayNodeIP: conf.DisplayNodeIP,
	})
	return v1.flush(v1)
}

// DeleteAppArg Delete entire of args of a custom app
func (v1 *V1) DeleteAppArg(launch AppLauncher, appName string) error {
	v1.mu.Lock()
	defer v1.mu.Unlock()

	conf := v1.Launcher

	configChanged := deleteAppArg(conf, appName)

	if !configChanged {
		return nil
	}
	launch.ResetConfig(spec.AppLauncherConfig{
		VisorPK:       v1.PK,
		Apps:          conf.Apps,
		ServerAddr:    conf.ServerAddr,
		DisplayNodeIP: conf.DisplayNodeIP,
	})
	return v1.flush(v1)
}

// AddAppConfig add new config to apps if name was not same
func (v1 *V1) AddAppConfig(launch AppLauncher, appName, binaryName string) error {
	v1.mu.Lock()
	defer v1.mu.Unlock()

	// The binary is exec'd from bin_path, so a name escaping it would be arbitrary code
	// execution through the app-add APIs.
	if !spec.ValidBinaryName(binaryName) {
		return fmt.Errorf("invalid app binary name %q: must be a relative path inside bin_path without \"..\"", binaryName)
	}

	conf := v1.Launcher
	busyPorts := map[routing.Port]bool{}
	for _, app := range conf.Apps {
		busyPorts[app.Port] = true
		if app.Name == appName {
			return fmt.Errorf("the app exist")
		}
	}
	var randomNumber int
	for {
		minn := 10
		maxx := 99
		randomNumber = rand.IntN(maxx-minn+1) + minn             //nolint: gosec
		if _, ok := busyPorts[routing.Port(randomNumber)]; !ok { //nolint: gosec
			break
		}
	}

	conf.Apps = append(conf.Apps, spec.AppConfig{Name: appName, Binary: binaryName, Port: routing.Port(randomNumber)}) //nolint: gosec

	launch.ResetConfig(spec.AppLauncherConfig{
		VisorPK:       v1.PK,
		Apps:          conf.Apps,
		ServerAddr:    conf.ServerAddr,
		DisplayNodeIP: conf.DisplayNodeIP,
	})
	return v1.flush(v1)
}

// UpdateAppRoutingPolicy saves an app's routing policy, "" for the visor-wide one. An app that
// is not in the config, such as a one-time forward, has nothing to save.
func (v1 *V1) UpdateAppRoutingPolicy(launch AppLauncher, appName, routingPolicy string) error {
	v1.mu.Lock()
	defer v1.mu.Unlock()

	conf := v1.Launcher
	for i := range conf.Apps {
		if conf.Apps[i].Name != appName {
			continue
		}
		if conf.Apps[i].RoutingPolicy == routingPolicy {
			return nil
		}
		conf.Apps[i].RoutingPolicy = routingPolicy
		launch.ResetConfig(spec.AppLauncherConfig{
			VisorPK:       v1.PK,
			Apps:          conf.Apps,
			ServerAddr:    conf.ServerAddr,
			DisplayNodeIP: conf.DisplayNodeIP,
		})
		return v1.flush(v1)
	}
	return nil
}

// UpdateAppArgsFull replaces an app's whole Args, for the app-settings panel's shell-string
// editing.
func (v1 *V1) UpdateAppArgsFull(launch AppLauncher, appName string, args []string) error {
	v1.mu.Lock()
	defer v1.mu.Unlock()

	conf := v1.Launcher
	for i := range conf.Apps {
		if conf.Apps[i].Name != appName {
			continue
		}
		conf.Apps[i].Args = args
		launch.ResetConfig(spec.AppLauncherConfig{
			VisorPK:       v1.PK,
			Apps:          conf.Apps,
			ServerAddr:    conf.ServerAddr,
			DisplayNodeIP: conf.DisplayNodeIP,
		})
		return v1.flush(v1)
	}
	return fmt.Errorf("app %q not found in launcher config", appName)
}

// UpdateAppEnvFull replaces an app's whole Env, so keys missing from the new list are
// deleted.
func (v1 *V1) UpdateAppEnvFull(launch AppLauncher, appName string, env []string) error {
	v1.mu.Lock()
	defer v1.mu.Unlock()

	conf := v1.Launcher
	for i := range conf.Apps {
		if conf.Apps[i].Name != appName {
			continue
		}
		conf.Apps[i].Env = env
		launch.ResetConfig(spec.AppLauncherConfig{
			VisorPK:       v1.PK,
			Apps:          conf.Apps,
			ServerAddr:    conf.ServerAddr,
			DisplayNodeIP: conf.DisplayNodeIP,
		})
		return v1.flush(v1)
	}
	return fmt.Errorf("app %q not found in launcher config", appName)
}

// UpdateAppLauncherMode persists an app's launcher mode, "" (visor default), "internal" or
// "external".
func (v1 *V1) UpdateAppLauncherMode(launch AppLauncher, appName, mode string) error {
	switch mode {
	case "", "internal", "external":
	default:
		return fmt.Errorf("invalid launcher mode %q (must be empty, 'internal', or 'external')", mode)
	}
	v1.mu.Lock()
	defer v1.mu.Unlock()

	conf := v1.Launcher
	for i := range conf.Apps {
		if conf.Apps[i].Name != appName {
			continue
		}
		conf.Apps[i].LauncherMode = mode
		launch.ResetConfig(spec.AppLauncherConfig{
			VisorPK:       v1.PK,
			Apps:          conf.Apps,
			ServerAddr:    conf.ServerAddr,
			DisplayNodeIP: conf.DisplayNodeIP,
		})
		return v1.flush(v1)
	}
	return fmt.Errorf("app %q not found in launcher config", appName)
}

// DeleteAppConfig removes an app and flushes, erroring if absent. The caller must stop a
// running proc first.
func (v1 *V1) DeleteAppConfig(launch AppLauncher, appName string) error {
	v1.mu.Lock()
	defer v1.mu.Unlock()

	conf := v1.Launcher
	idx := -1
	for i, app := range conf.Apps {
		if app.Name == appName {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("app %q not found in launcher config", appName)
	}
	conf.Apps = append(conf.Apps[:idx], conf.Apps[idx+1:]...)

	launch.ResetConfig(spec.AppLauncherConfig{
		VisorPK:       v1.PK,
		Apps:          conf.Apps,
		ServerAddr:    conf.ServerAddr,
		DisplayNodeIP: conf.DisplayNodeIP,
	})
	return v1.flush(v1)
}

// updateStringArg sets an app's non-boolean flag, removing it when value is empty, and
// flushes if changed.
func updateStringArg(conf *Launcher, appName, argName, value string) bool {
	for i := range conf.Apps {
		if conf.Apps[i].Name != appName {
			continue
		}
		conf.Apps[i].Args = appArgsSet(conf.Apps[i].Args, argName, value)
		return true
	}
	return false
}

// appArgsSet sets argName where it first appears, else at the end, removing other forms of
// it. An empty value removes the flag.
func appArgsSet(args []string, argName, value string) []string {
	name := strings.TrimLeft(argName, "-")
	out := make([]string, 0, len(args))
	placed := false
	for i := 0; i < len(args); i++ {
		n, inline, flag := appArgFlagName(args[i])
		if !flag || n != name {
			out = append(out, args[i])
			continue
		}
		if !inline {
			i++ // its value
		}
		if !placed && value != "" {
			out = append(out, argName, value)
		}
		placed = true
	}
	if !placed && value == "" {
		return args
	}
	if !placed {
		out = append(out, argName, value)
	}
	return out
}

// appArgFlagName returns the flag name of arg ("srv" for "--srv=x" or "-srv"),
// whether arg carries its value after "=", and false when arg is no flag.
func appArgFlagName(arg string) (name string, inline, flag bool) {
	if !strings.HasPrefix(arg, "-") {
		return "", false, false
	}
	name, _, inline = strings.Cut(strings.TrimLeft(arg, "-"), "=")
	return name, inline, true
}

// AppArgValue returns the value of the string flag name in an app's args, in
// any form. A repeated flag gives its last value, as the app's flag parser does.
func AppArgValue(args []string, name string) string {
	values := AppArgValues(args, name)
	if len(values) == 0 {
		return ""
	}
	return values[len(values)-1]
}

// AppArgValues returns every value given to the flag name, in order.
func AppArgValues(args []string, name string) []string {
	name = strings.TrimLeft(name, "-")
	var values []string
	for i := 0; i < len(args); i++ {
		n, inline, flag := appArgFlagName(args[i])
		if !flag || n != name {
			continue
		}
		if inline {
			_, value, _ := strings.Cut(args[i], "=")
			values = append(values, value)
		} else if i+1 < len(args) {
			i++
			values = append(values, args[i])
		}
	}
	return values
}

// AppArgBool returns the value of the boolean flag name in an app's args, or its default when
// it is absent. The last one wins, as in the app's flag parser.
func AppArgBool(args []string, name string) bool {
	name = strings.TrimLeft(name, "-")
	value := appArgDefaultTrue[name]
	for _, arg := range args {
		n, inline, flag := appArgFlagName(arg)
		if !flag || n != name {
			continue
		}
		value = true
		if inline {
			_, text, _ := strings.Cut(arg, "=")
			value, _ = strconv.ParseBool(text) //nolint:errcheck // the app refuses it too
		}
	}
	return value
}

// AppArgsSet returns args with the flag name set to value, a string or a bool, in place of
// every form it had. An empty string removes the flag.
func AppArgsSet(args []string, name string, value any) ([]string, error) {
	switch val := value.(type) {
	case string:
		return appArgsSet(args, name, val), nil
	case bool:
		return appArgsBoolSet(args, name, val), nil
	default:
		return nil, fmt.Errorf("invalid arg type %T", value)
	}
}

// updateBoolArg sets a boolean flag of an app, see appArgsBoolSet.
func updateBoolArg(conf *Launcher, appName, argName string, value bool) bool {
	for i := range conf.Apps {
		if conf.Apps[i].Name == appName {
			conf.Apps[i].Args = appArgsBoolSet(conf.Apps[i].Args, argName, value)
			return true
		}
	}
	return false
}

// appArgDefaultTrue names the flags an app reads as true when they are absent, so false has
// to be written out.
var appArgDefaultTrue = map[string]bool{"secure": true}

// appArgsBoolSet sets a bare "--flag", or removes it when false. A boolean flag never takes
// the next argument as its value, so "--flag false" would mean true.
func appArgsBoolSet(args []string, argName string, value bool) []string {
	name := strings.TrimLeft(argName, "-") // e.g. "reconnect"
	out := make([]string, 0, len(args)+1)
	for i := 0; i < len(args); i++ {
		if n, _, flag := appArgFlagName(args[i]); !flag || n != name {
			out = append(out, args[i])
			continue
		}
		if i+1 < len(args) && (args[i+1] == "true" || args[i+1] == "false") {
			i++ // the stray word of an old config
		}
	}
	switch {
	case value:
		out = append(out, "--"+name)
	case appArgDefaultTrue[name]:
		out = append(out, "--"+name+"=false")
	}
	return out
}

// deleteAppArg delete all args of an app by its name
func deleteAppArg(conf *Launcher, appName string) bool {
	var configChanged bool
	for i := range conf.Apps {
		if conf.Apps[i].Name != appName {
			continue
		}

		conf.Apps[i].Args = []string{}
		configChanged = true
		break
	}
	return configChanged
}

// applyBatchArgs sets each of args on appName in a fixed order. Map order is
// random, and the leading "app <name>" pair has to stay first.
func applyBatchArgs(conf *Launcher, appName string, args map[string]any) (bool, error) {
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if (keys[i] == "app") != (keys[j] == "app") {
			return keys[i] == "app"
		}
		return keys[i] < keys[j]
	})
	var changed bool
	for _, arg := range keys {
		switch val := args[arg].(type) {
		case string:
			changed = updateStringArg(conf, appName, arg, val)
		case bool:
			changed = updateBoolArg(conf, appName, arg, val)
		default:
			return false, fmt.Errorf("invalid arg type %T", args[arg])
		}
	}
	return changed, nil
}
