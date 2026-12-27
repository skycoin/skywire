// Package appdisc pkg/app/appdisc/factory_native.go c2-vis-appsvc
//
// The Factory's updater constructors, native only because they use net/http.
// factory_tinygo.go has the TinyGo stubs.
package appdisc

import (
	"net/http"
	"time"

	"github.com/skycoin/skywire/pkg/app/appcommon"
	"github.com/skycoin/skywire/pkg/geo"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// httpClient recovers the *http.Client stored in the `any`-typed Factory.Client
// (nil if unset — servicedisc.NewClient tolerates a nil client).
func (f *Factory) httpClient() *http.Client {
	c, _ := f.Client.(*http.Client)
	return c
}

// geoData recovers the *geo.LocationData stored in the `any`-typed Factory.Geo.
func (f *Factory) geoData() *geo.LocationData {
	g, _ := f.Geo.(*geo.LocationData)
	return g
}

// geoFunc returns the live geolocation getter in Factory.GeoFunc, or nil. Heartbeats use
// it to pick up the country once the async geoip lookup completes.
func (f *Factory) geoFunc() func() *geo.LocationData {
	fn, _ := f.GeoFunc.(func() *geo.LocationData)
	return fn
}

// entrySink returns Factory.EntrySink, or nil. Every client gets it, so the CXO feed
// holds the entries of all the visor's apps.
func (f *Factory) entrySink() servicedisc.EntrySink {
	s, _ := f.EntrySink.(servicedisc.EntrySink)
	return s
}

// VisorUpdater obtains a visor updater.
func (f *Factory) VisorUpdater(port uint16) Updater {
	// Always return empty updater if keys are not set.
	if f.setDefaults(); f.PK.Null() || f.SK.Null() {
		return &emptyUpdater{}
	}

	conf := servicedisc.Config{
		Type:          servicedisc.ServiceTypeVisor,
		PK:            f.PK,
		SK:            f.SK,
		Port:          port,
		DiscAddr:      f.ServiceDisc,
		DisplayNodeIP: f.DisplayNodeIP,
		Geo:           f.geoData(),
		GeoFunc:       f.geoFunc(),
		PublicIPFunc:  f.PublicIPFunc,
		Sink:          f.entrySink(),
	}

	return newServiceUpdater(
		f.Log,
		servicedisc.NewClient(f.Log, f.MLog, conf, f.httpClient(), f.ClientPublicIP),
		f.HeartbeatInterval,
	)
}

// PublicVisorUpdater returns a service updater that watches external STCPR connections
// and the transport count to decide if the visor stays registered.
func (f *Factory) PublicVisorUpdater(
	port uint16,
	registrationTimeout time.Duration,
	maxTransports int,
	getTransportCount func() int,
) *PublicVisorUpdater {
	// Always return nil if keys are not set.
	if f.setDefaults(); f.PK.Null() || f.SK.Null() {
		return nil
	}

	conf := servicedisc.Config{
		Type:          servicedisc.ServiceTypeVisor,
		PK:            f.PK,
		SK:            f.SK,
		Port:          port,
		DiscAddr:      f.ServiceDisc,
		DisplayNodeIP: f.DisplayNodeIP,
		Geo:           f.geoData(),
		GeoFunc:       f.geoFunc(),
		PublicIPFunc:  f.PublicIPFunc,
		Sink:          f.entrySink(),
	}

	inner := newServiceUpdater(
		f.Log,
		servicedisc.NewClient(f.Log, f.MLog, conf, f.httpClient(), f.ClientPublicIP),
		f.HeartbeatInterval,
	)

	return NewPublicVisorUpdater(
		f.Log,
		inner,
		registrationTimeout,
		maxTransports,
		getTransportCount,
	)
}

// AppUpdater obtains an app updater based on the app name and configuration.
func (f *Factory) AppUpdater(conf appcommon.ProcConfig) (Updater, bool) {
	// Always return empty updater if keys are not set.
	if f.setDefaults(); f.PK.Null() || f.SK.Null() {
		return &emptyUpdater{}, false
	}

	log := f.Log.WithField("appName", conf.AppName)

	// Do not update in service discovery if passcode-protected or whitelist-protected.
	if conf.ContainsFlag("passcode") && conf.ArgVal("passcode") != "" {
		return &emptyUpdater{}, false
	}
	if conf.ContainsFlag("whitelist") && conf.ArgVal("whitelist") != "" {
		return &emptyUpdater{}, false
	}

	getServiceDiscConf := func(conf appcommon.ProcConfig, sType string) servicedisc.Config {
		return servicedisc.Config{
			Type:         sType,
			PK:           f.PK,
			SK:           f.SK,
			Port:         uint16(conf.RoutingPort),
			DiscAddr:     f.ServiceDisc,
			Geo:          f.geoData(),
			GeoFunc:      f.geoFunc(),
			PublicIPFunc: f.PublicIPFunc,
			Sink:         f.entrySink(),
		}
	}

	switch conf.AppName {
	case skyenv.VPNServerName:
		if !canAdvertiseExit {
			return &emptyUpdater{}, false
		}
		return newServiceUpdater(
			log,
			servicedisc.NewClient(log, f.MLog, getServiceDiscConf(conf, servicedisc.ServiceTypeVPN), f.httpClient(), f.ClientPublicIP),
			f.HeartbeatInterval,
		), true
	case skyenv.SkysocksName:
		// A build that cannot give clearnet egress (see canAdvertiseExit) must not register as
		// an exit.
		if !canAdvertiseExit {
			return &emptyUpdater{}, false
		}
		return newServiceUpdater(
			log,
			servicedisc.NewClient(log, f.MLog, getServiceDiscConf(conf, servicedisc.ServiceTypeSkysocks), f.httpClient(), f.ClientPublicIP),
			f.HeartbeatInterval,
		), true
	default:
		return &emptyUpdater{}, false
	}
}
