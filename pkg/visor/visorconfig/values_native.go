//go:build !js

// Package visorconfig pkg/visor/visorconfig/values_native.go c3-vis-core
//
// Native helpers that shell out or touch the host filesystem. values_js.go has no-op stubs.

package visorconfig

import (
	"os"
	"strings"

	"github.com/bitfield/script"

	"github.com/skycoin/skywire/pkg/androidenv"
)

// hypervisorDeskAddrDefault is loopback only, like the dashboard. Not :8002,
// which is the default port of skycoin-web and of the tab's vnet desk.
const hypervisorDeskAddrDefault = "127.0.0.1:8010"

// resolveVersion runs `git describe --always` when the version is "unknown" in a source
// checkout, else returns the input.
func resolveVersion(buildVersion string) string {
	if buildVersion != "unknown" {
		return buildVersion
	}
	// Check for .git folder for versioning.
	if _, err := os.Stat(".git"); err != nil {
		return buildVersion
	}
	gitPath, err := androidenv.LookPath("git")
	if err != nil {
		return buildVersion
	}
	v, err := script.Exec(gitPath + ` describe --always`).String()
	if err != nil {
		return buildVersion
	}
	return strings.TrimSpace(v)
}
