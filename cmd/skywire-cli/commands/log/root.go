// Package clilog cmd/skywire-cli/commands/log/root.go c4-vis-cli
package clilog

import (
	"strings"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
)

// dmsgDiscArgs splits --dmsg-disc into HTTP and dmsg URLs. Empty, the Prod HTTP default
// and dmsg:// go over dmsg. Any other HTTP URL is a custom endpoint and uses HTTP.
func dmsgDiscArgs(val string) (httpURL, dmsgURL string) {
	if val == "" || val == deployment.Prod.DmsgDiscovery {
		return "", deployment.Prod.DmsgDiscoveryDmsg
	}
	if strings.HasPrefix(val, "dmsg://") {
		return "", val
	}
	return val, ""
}

var (
	dmsgDiscURL = deployment.Prod.DmsgDiscovery
	// The standalone uptime tracker is decommissioned. Uptime now comes from the
	// TPD-integrated /uptimes endpoint, which has the same response shape.
	utURL          = deployment.Prod.TransportDiscovery
	pubKey         string
	duration       int
	minv           string
	allVisors      bool
	batchSize      int
	maxFileSize    int64
	utAddr         string
	sk             cipher.SecKey
	dmsgDisc       string
	logOnly        bool
	surveyOnly     bool
	deleteOnErrors bool
	incVer         string
	fetchFile      string
	fetchFrom      string
	writeDir       string
	lcDir          string
	hideErr        bool
	showUT         bool
	pubKeys        []cipher.PubKey
	runCleanup     bool
	noFetch        bool
	backupDir      string
	maxAgeDays     int
	pruneBelowVer  string
	proxyAddr      string
)

// RootCmd is logCmd
var RootCmd = logCmd

// VisorUptimeResponse represents visor uptime data.
type VisorUptimeResponse struct {
	PubKey     string  `json:"pk"`
	Uptime     float64 `json:"up"`
	Downtime   float64 `json:"down"`
	Percentage float64 `json:"pct"`
	Online     bool    `json:"on"`
	Version    string  `json:"version"`
}
