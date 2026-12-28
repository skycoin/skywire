// Package autoconfigcmd pkg/skywireconfig/autoconfigcmd/skyenv.go c3-vis-core
package autoconfigcmd

// SkyenvState is the visor's /etc/skywire.conf as a settings form needs it.
type SkyenvState struct {
	// Path is the file the visor resolved (SKYENV, else the OS default).
	Path string `json:"path"`
	// Exists is false before the first `skywire autoconfig` run creates it.
	Exists bool `json:"exists"`
	// Writable is whether this visor can edit the file. If not, a form should show the
	// `sudo skywire autoconfig --<flag>` command instead.
	Writable bool `json:"writable"`
	// Values holds the ACTIVE assignments only; a commented line means the
	// variable is at its default and is absent here.
	Values map[string]string `json:"values"`
	// Flags describes every autoconfig flag and the variable it writes.
	Flags []Flag `json:"flags"`
}

// SkyenvRedacted is what Skyenv reports in place of a secret's value, and
// what SetSkyenv ignores when a form sends it back unchanged.
const SkyenvRedacted = "(set)"

// SkyenvSecret reports variables whose value never leaves the visor: Skyenv
// reports only that they are set.
func SkyenvSecret(key string) bool {
	switch key {
	case "SK", "DMSGWEBSK", "VPNROUTERPASSPHRASE":
		return true
	}
	return false
}

// SkyenvEdits is one SetSkyenv request, addressed by autoconfig flag name.
type SkyenvEdits struct {
	// Set maps a flag name (e.g. "ishv", "hvpks") to its value as the flag
	// would take it: "true"/"false", a number, or a comma-separated list.
	Set map[string]string `json:"set,omitempty"`
	// Unset lists flag names whose variable returns to its default.
	Unset []string `json:"unset,omitempty"`
}
