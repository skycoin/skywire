//go:build js

// Package visorconfig pkg/visor/visorconfig/values_js.go c3-vis-core
// js counterpart of the values_{linux,darwin,windows}.go files, so the Survey type compiles
// under GOOS=js.

package visorconfig

import (
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// hypervisorDeskAddrDefault is empty in a browser: a page-hosted visor has no
// command module to serve a desk out of, and it already runs inside one.
const hypervisorDeskAddrDefault = ""

// resolveVersion is the js counterpart of the native helper. No
// git fallback — returns the buildinfo version unchanged.
func resolveVersion(buildVersion string) string {
	return buildVersion
}

// UserConfig returns an empty PkgConfig. Browser WASM has no
// concept of a host install root.
func UserConfig() skyenv.PkgConfig {
	return skyenv.PkgConfig{}
}

// Survey is the hardware survey, limited in the browser to the time and caller-supplied
// identity fields.
type Survey struct {
	Timestamp      time.Time     `json:"timestamp"`
	PubKey         cipher.PubKey `json:"public_key,omitempty"`
	SkycoinAddress string        `json:"skycoin_address,omitempty"`
	GOOS           string        `json:"go_os,omitempty"`
	GOARCH         string        `json:"go_arch,omitempty"`
	SkywireVersion string        `json:"skywire_version,omitempty"`
	ServicesURLs   Services      `json:"services,omitempty"`
	// IPAddr mirrors the native field so IP-enrichment code compiles unsplit. It is set from the
	// dmsg IP lookup.
	IPAddr string `json:"ip_address,omitempty"`
	// IPProof is the dmsg server's signed answer that IPAddr came from.
	IPProof     *dmsg.IPProof `json:"ip_proof,omitempty"`
	DmsgServers []string      `json:"dmsg_servers,omitempty"`
}

// SystemSurvey returns an empty Survey on js — no hardware probes.
func SystemSurvey() (Survey, error) {
	return Survey{Timestamp: time.Now()}, nil
}

// RunningAsRoot returns false on js. The browser doesn't have a uid
// concept that maps to root.
func RunningAsRoot() bool {
	return false
}
