// Package appdisc pkg/app/appdisc/factory.go c2-vis-appsvc
package appdisc

import (
	"time"

	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// Note: HeartbeatInterval default is skyenv.ServiceDiscUpdateInterval (90 seconds)

// Factory creates appdisc.Updater instances by app name. Client is typed `any` so this
// shared struct stays free of net/http.
type Factory struct {
	Log            logging.FieldLogger
	MLog           *logging.MasterLogger
	PK             cipher.PubKey
	SK             cipher.SecKey
	ServiceDisc    string // Address of service-discovery
	DisplayNodeIP  bool
	Client         any // *http.Client on native builds
	ClientPublicIP string
	// PublicIPFunc, when set, returns the visor's current public IP, so the
	// service entries follow the visor to a new network.
	PublicIPFunc      func() string
	HeartbeatInterval time.Duration // Interval for service discovery heartbeats
	Geo               any           // *geo.LocationData on native builds; visor geolocation in service entries
	// GeoFunc, when set, is a `func() *geo.LocationData`. It is preferred over Geo, which
	// can be nil if captured before the async geo lookup finished.
	GeoFunc any
	// EntrySink, when set, is a `servicedisc.EntrySink` for every SD client, so registration
	// over CXO sees the accepted entries. It is `any` to keep net/http out.
	EntrySink any
}

func (f *Factory) setDefaults() {
	if f.Log == nil {
		f.Log = logging.MustGetLogger("appdisc")
	}
	if f.ServiceDisc == "" {
		f.ServiceDisc = deployment.Prod.ServiceDiscovery
	}
	if f.HeartbeatInterval <= 0 {
		f.HeartbeatInterval = skyenv.ServiceDiscUpdateInterval
	}
}
