// Package visorconfig pkg/visor/visorconfig/v1_runtime.go c3-vis-core
//
// Non-WASM half of V1's mutator surface. Every method here takes a
// *launcher.AppLauncher (the running app launcher whose ResetConfig
// gets called after each mutation), which would drag in
// pkg/app/launcher's operational deps (process management, bbolt
// app-state store, james-barrow/golang-ipc) — none of which compile
// under GOOS=js.
//
// This file is build-tag-gated to !js so v1.go (the type
// definitions + pure mutators that callers compose into a V1) can
// compile under WASM for in-browser config-generation tooling (the
// apt-repo install page). The visor binary builds native and
// includes both files; the WASM build sees only v1.go.

package visorconfig

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/routing"
)

// UpdateAppAutostart modifies a single app's autostart value within the config and also the given
//
// The updated config gets flushed to file if there are any changes.
// func (v1 *V1) UpdateAppAutostart(appName string, autoStart bool) error {
func (v1 *V1) UpdateAppAutostart(launch *launcher.AppLauncher, appName string, autoStart bool) error {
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

// UpdateAppArg updates the cli flag of the specified app config and also within the
// The updated config gets flushed to file if there are any changes.
// func (v1 *V1) UpdateAppArg(appName, argName string, value interface{}) error {
func (v1 *V1) UpdateAppArg(launch *launcher.AppLauncher, appName, argName string, value any) error {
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
	launch.ResetConfig(launcher.AppLauncherConfig{
		VisorPK:       v1.PK,
		Apps:          conf.Apps,
		ServerAddr:    conf.ServerAddr,
		DisplayNodeIP: conf.DisplayNodeIP,
	})
	return v1.flush(v1)
}

// UpdateAppArgBatch updates the cli flag of the specified app config and also within the
// The updated config gets flushed to file if there are any changes.
// func (v1 *V1) UpdateAppArg(appName, argName string, value interface{}) error {
func (v1 *V1) UpdateAppArgBatch(launch *launcher.AppLauncher, appName string, args map[string]any) error {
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
	launch.ResetConfig(launcher.AppLauncherConfig{
		VisorPK:       v1.PK,
		Apps:          conf.Apps,
		ServerAddr:    conf.ServerAddr,
		DisplayNodeIP: conf.DisplayNodeIP,
	})
	return v1.flush(v1)
}

// UpdateAppEnv sets, replaces, or deletes a KEY=value entry on the
// named app's Env list. An empty value deletes the entry. The
// updated config gets flushed to file if anything changed and the
// launcher is reset so the new env takes effect on the next start.
func (v1 *V1) UpdateAppEnv(launch *launcher.AppLauncher, appName, key, value string) error {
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
	launch.ResetConfig(launcher.AppLauncherConfig{
		VisorPK:       v1.PK,
		Apps:          conf.Apps,
		ServerAddr:    conf.ServerAddr,
		DisplayNodeIP: conf.DisplayNodeIP,
	})
	return v1.flush(v1)
}

// UpdateAppEnvBatch is the multi-key counterpart to UpdateAppEnv.
// One config flush + one launcher reset for the whole batch. An
// empty map value deletes that key.
func (v1 *V1) UpdateAppEnvBatch(launch *launcher.AppLauncher, appName string, env map[string]string) error {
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
	launch.ResetConfig(launcher.AppLauncherConfig{
		VisorPK:       v1.PK,
		Apps:          conf.Apps,
		ServerAddr:    conf.ServerAddr,
		DisplayNodeIP: conf.DisplayNodeIP,
	})
	return v1.flush(v1)
}

// updateEnvEntry mutates conf.Apps[i].Env in place: replaces the
// entry whose KEY= prefix matches `key`, deletes it if value is
// empty, or appends a new KEY=value entry. Returns true iff the
// app's Env actually changed (so the caller knows whether to flush).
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
func (v1 *V1) UpdateAppPort(launch *launcher.AppLauncher, appName string, port uint16) error {
	v1.mu.Lock()
	defer v1.mu.Unlock()
	requestPort := routing.Port(port)
	conf := v1.Launcher
	busyPorts := map[routing.Port]bool{}
	appExist := false
	for ind, app := range conf.Apps {
		busyPorts[app.Port] = true
		if app.Name == appName {
			appExist = true
			if requestPort == app.Port {
				break
			}
			if _, ok := busyPorts[requestPort]; ok && requestPort != app.Port {
				return fmt.Errorf("requested port is busy")
			}
			conf.Apps[ind].Port = requestPort
		}
	}
	if !appExist {
		return fmt.Errorf("app not available")
	}

	launch.ResetConfig(launcher.AppLauncherConfig{
		VisorPK:       v1.PK,
		Apps:          conf.Apps,
		ServerAddr:    conf.ServerAddr,
		DisplayNodeIP: conf.DisplayNodeIP,
	})
	return v1.flush(v1)
}

// DeleteAppArg Delete entire of args of a custom app
func (v1 *V1) DeleteAppArg(launch *launcher.AppLauncher, appName string) error {
	v1.mu.Lock()
	defer v1.mu.Unlock()

	conf := v1.Launcher

	configChanged := deleteAppArg(conf, appName)

	if !configChanged {
		return nil
	}
	launch.ResetConfig(launcher.AppLauncherConfig{
		VisorPK:       v1.PK,
		Apps:          conf.Apps,
		ServerAddr:    conf.ServerAddr,
		DisplayNodeIP: conf.DisplayNodeIP,
	})
	return v1.flush(v1)
}

// AddAppConfig add new config to apps if name was not same
func (v1 *V1) AddAppConfig(launch *launcher.AppLauncher, appName, binaryName string) error {
	v1.mu.Lock()
	defer v1.mu.Unlock()

	// The binary is exec'd as filepath.Join(bin_path, binary) at
	// launch, so a name that escapes bin_path is arbitrary code
	// execution for anyone who can call the app-add APIs. Security
	// review of mobile 0.0.16, finding 2.
	if !launcher.ValidBinaryName(binaryName) {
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

	conf.Apps = append(conf.Apps, appserver.AppConfig{Name: appName, Binary: binaryName, Port: routing.Port(randomNumber)}) //nolint: gosec

	launch.ResetConfig(launcher.AppLauncherConfig{
		VisorPK:       v1.PK,
		Apps:          conf.Apps,
		ServerAddr:    conf.ServerAddr,
		DisplayNodeIP: conf.DisplayNodeIP,
	})
	return v1.flush(v1)
}

// UpdateAppArgsFull replaces the entire Args slice on the named app.
// Used by the universal app-settings panel where the operator edits
// the args as a shell-string and we parse + replace; per-flag
// UpdateAppArg is for targeted CLI surface, not whole-form save.
func (v1 *V1) UpdateAppArgsFull(launch *launcher.AppLauncher, appName string, args []string) error {
	v1.mu.Lock()
	defer v1.mu.Unlock()

	conf := v1.Launcher
	for i := range conf.Apps {
		if conf.Apps[i].Name != appName {
			continue
		}
		conf.Apps[i].Args = args
		launch.ResetConfig(launcher.AppLauncherConfig{
			VisorPK:       v1.PK,
			Apps:          conf.Apps,
			ServerAddr:    conf.ServerAddr,
			DisplayNodeIP: conf.DisplayNodeIP,
		})
		return v1.flush(v1)
	}
	return fmt.Errorf("app %q not found in launcher config", appName)
}

// UpdateAppEnvFull replaces the entire Env slice on the named app.
// Counterpart to UpdateAppArgsFull for the env list. Per-key
// UpdateAppEnv is still available for targeted mutation; this
// method is for whole-form save where deletion of keys not in the
// new list is the intended semantics.
func (v1 *V1) UpdateAppEnvFull(launch *launcher.AppLauncher, appName string, env []string) error {
	v1.mu.Lock()
	defer v1.mu.Unlock()

	conf := v1.Launcher
	for i := range conf.Apps {
		if conf.Apps[i].Name != appName {
			continue
		}
		conf.Apps[i].Env = env
		launch.ResetConfig(launcher.AppLauncherConfig{
			VisorPK:       v1.PK,
			Apps:          conf.Apps,
			ServerAddr:    conf.ServerAddr,
			DisplayNodeIP: conf.DisplayNodeIP,
		})
		return v1.flush(v1)
	}
	return fmt.Errorf("app %q not found in launcher config", appName)
}

// UpdateAppLauncherMode persists the launcher-mode preference for
// an app entry. Empty string clears the override (visor default).
// Validated values: "", "internal", "external".
func (v1 *V1) UpdateAppLauncherMode(launch *launcher.AppLauncher, appName, mode string) error {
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
		launch.ResetConfig(launcher.AppLauncherConfig{
			VisorPK:       v1.PK,
			Apps:          conf.Apps,
			ServerAddr:    conf.ServerAddr,
			DisplayNodeIP: conf.DisplayNodeIP,
		})
		return v1.flush(v1)
	}
	return fmt.Errorf("app %q not found in launcher config", appName)
}

// DeleteAppConfig removes an app entry from the launcher config and
// flushes the change. The caller is responsible for stopping the
// running proc (if any) before calling this — V1 doesn't own the
// procmanager. Returns an error if the named app isn't in the
// config so accidental no-ops surface to the operator.
func (v1 *V1) DeleteAppConfig(launch *launcher.AppLauncher, appName string) error {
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

	launch.ResetConfig(launcher.AppLauncherConfig{
		VisorPK:       v1.PK,
		Apps:          conf.Apps,
		ServerAddr:    conf.ServerAddr,
		DisplayNodeIP: conf.DisplayNodeIP,
	})
	return v1.flush(v1)
}

// updateStringArg updates the cli non-boolean flag of the specified app config and also within the
// It removes argName from app args if value is an empty string.
// The updated config gets flushed to file if there are any changes.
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

// appArgsSet sets the string flag argName to value in args, where the flag
// first appears, else at the end. Every other form of it goes, so a
// "--srv=old" written elsewhere cannot sit beside the new value. An empty
// value removes the flag.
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
	name = strings.TrimLeft(name, "-")
	value := ""
	for i := 0; i < len(args); i++ {
		n, inline, flag := appArgFlagName(args[i])
		if !flag || n != name {
			continue
		}
		if inline {
			_, value, _ = strings.Cut(args[i], "=")
		} else if i+1 < len(args) {
			value = args[i+1]
			i++
		}
	}
	return value
}

// updateBoolArg updates the cli boolean flag of the specified app config and also within the
// All flag names and values are formatted as "-name=value" to allow arbitrary values with respect to different
// possible default values.
// The updated config gets flushed to file if there are any changes.
// updateBoolArg sets or clears a boolean flag in the app's Args. A bool flag in
// pflag is a bare "--flag" token (presence = true); a false value means the flag
// must be ABSENT. The previous implementation stored "-flag=value" (single dash,
// value-suffixed), which pflag parses as an unknown shorthand cluster and errors
// on — making the launched app exit immediately on startup. This normalizes to a
// proper double-dash bare flag and strips any prior (incl. malformed) form.
func updateBoolArg(conf *Launcher, appName, argName string, value bool) bool {
	name := strings.TrimLeft(argName, "-") // e.g. "reconnect"
	flag := "--" + name

	configChanged := false
	for i := range conf.Apps {
		if conf.Apps[i].Name != appName {
			continue
		}
		configChanged = true

		// Strip every prior occurrence in any form: bare ("--reconnect" /
		// "-reconnect" / "reconnect"), value-suffixed ("--reconnect=true"), or a
		// "<flag> true/false" pair from older configs.
		out := conf.Apps[i].Args[:0]
		for j := 0; j < len(conf.Apps[i].Args); j++ {
			a := conf.Apps[i].Args[j]
			bare := strings.TrimLeft(a, "-")
			if bare == name || strings.HasPrefix(bare, name+"=") {
				if j+1 < len(conf.Apps[i].Args) {
					if n := conf.Apps[i].Args[j+1]; n == "true" || n == "false" {
						j++ // also drop the stray bool literal
					}
				}
				continue
			}
			out = append(out, a)
		}
		conf.Apps[i].Args = out

		// Re-add as a bare double-dash flag only when true.
		if value {
			conf.Apps[i].Args = append(conf.Apps[i].Args, flag)
		}
		break
	}

	return configChanged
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
