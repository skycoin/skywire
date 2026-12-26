//go:build !mobile

// Package visor pkg/visor/init_embedded_services_register.go c3-vis-core
package visor

// The mobile build leaves out the embeddable services and their redis client.
import (
	_ "github.com/skycoin/skywire/pkg/services/ar"    // address resolver
	_ "github.com/skycoin/skywire/pkg/services/geoip" // GeoIP lookup API
	_ "github.com/skycoin/skywire/pkg/services/rf"    // route finder
	_ "github.com/skycoin/skywire/pkg/services/sd"    // service discovery
	_ "github.com/skycoin/skywire/pkg/services/tpd"   // transport discovery
)
