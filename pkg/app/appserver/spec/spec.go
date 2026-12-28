// Package spec pkg/app/appserver/spec/spec.go c2-vis-appsvc
//
// Holds AppConfig apart from appserver, so visorconfig.V1 builds for GOOS=js without
// golang-ipc and bbolt. appserver re-exports it.
package spec

import (
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
)

// AppConfig defines app startup parameters. User, Group, WorkDir and Env only apply to
// external processes, and the visor warns if set on an internal app.
type AppConfig struct {
	Name      string       `json:"name"`
	Binary    string       `json:"binary,omitempty"`
	Args      []string     `json:"args,omitempty"`
	AutoStart bool         `json:"auto_start"`
	Port      routing.Port `json:"port"`
	// User sets the UID of the spawned process, which needs root or CAP_SETUID. Empty
	// inherits the visor's UID.
	User string `json:"user,omitempty"`
	// Group overrides the GID. Empty = inherit visor GID, or the
	// primary group of User when User is set.
	Group string `json:"group,omitempty"`
	// WorkDir overrides the proc's working directory. Empty =
	// launcher's per-app default (lc.LocalPath/<app-name>).
	WorkDir string `json:"work_dir,omitempty"`
	// Env adds key=value pairs to the spawned process's
	// environment. Useful for HOME=/home/<user> when User is set.
	Env []string `json:"env,omitempty"`
	// LauncherMode is "internal" or "external". Empty means external when Binary is set.
	// StartAppWithMode still overrides it per call.
	LauncherMode string `json:"launcher_mode,omitempty"`
	// RestartPolicy is "" (never), "on-failure" or "always", which restarts even after an
	// operator stop. To disable that, remove the entry and restart.
	RestartPolicy string `json:"restart_policy,omitempty"`
	// RoutingPolicy overrides the visor routing policy for this app, as "@/path.star",
	// "@/path.wasm" or inline Starlark (docs/routing_policy_rfc.md).
	RoutingPolicy string `json:"routing_policy,omitempty"`
}

// AppLauncherConfig configures the launcher.
type AppLauncherConfig struct {
	VisorPK       cipher.PubKey
	Apps          []AppConfig
	ServerAddr    string
	BinPath       string
	LocalPath     string
	DisplayNodeIP bool
}
