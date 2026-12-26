// Package visorconfig pkg/visor/visorconfig/values.go c3-vis-core
package visorconfig

import (
	"os"

	"github.com/skycoin/skywire/pkg/buildinfo"
	"github.com/skycoin/skywire/pkg/skyenv"
)

var (
	// DmsgHTTPPort is the dmsghttp logserver port, hardcoded to pkg/dmsg's value so values.go
	// stays wasm-clean.
	DmsgHTTPPort = uint16(80)

	// PublicVisorMaxTransports is the distinct-peer count at which a public visor pauses SD
	// registration. It must stay well above the fleet size, or busy ones flap.
	PublicVisorMaxTransports = 2048
)

// SkywireConfig returns the full path to the package config
func SkywireConfig() string {
	return skyenv.SkywirePath + "/" + skyenv.ConfigJSON
}

// Version returns the install version for the config. The git fallback is in
// values_native.go (!js), so js returns just buildinfo.Version().
func Version() string {
	return resolveVersion(buildinfo.Version())
}

// HomePath gets the current user's home folder
func HomePath() string {
	dir, _ := os.UserHomeDir() //nolint:errcheck
	return dir
}

var (
	// VisorConfigFile will contain the path to the visor's config or `stdin` to denote that the config was read from STDIN
	VisorConfigFile string
)

// PackageConfig returns the package-specific config paths
func PackageConfig() skyenv.PkgConfig {
	return skyenv.PackageConfig()
}

// UpdateCommand returns the commands which are run when the update button is clicked in the ui
func UpdateCommand() []string {
	return []string{`echo "not implemented"`}
}
