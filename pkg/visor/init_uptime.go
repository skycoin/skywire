// Package visor pkg/visor/init_uptime.go c3-vis-core
// Connects the service uptime recorder to the visor after NewVisor succeeds. run() creates
// it, so a panic in NewVisor still leaves a session row.
package visor

import (
	"github.com/skycoin/skywire/pkg/serviceuptime"
)

// SetUptimeRecorder attaches the recorder and exposes it on the logserver /uptime routes.
// The first writer wins and the caller owns the keepalive lifecycle.
func (v *Visor) SetUptimeRecorder(r *serviceuptime.Recorder) {
	if r == nil {
		return
	}
	v.initLock.Lock()
	if v.uptimeRecorder != nil {
		v.initLock.Unlock()
		return
	}
	v.uptimeRecorder = r
	v.initLock.Unlock()

	// initDmsg builds two logservers (.api on dmsg and .localAPI on localhost), and the recorder
	// must be set on both.
	v.initLock.RLock()
	lsAPI := v.logServer.api
	lsLocal := v.logServer.localAPI
	v.initLock.RUnlock()
	if lsAPI != nil {
		lsAPI.SetUptimeRecorder(r)
	}
	if lsLocal != nil {
		lsLocal.SetUptimeRecorder(r)
	}
}

// UptimeRecorder returns the recorder, or nil if none was set, so callers must check.
func (v *Visor) UptimeRecorder() *serviceuptime.Recorder {
	v.initLock.RLock()
	defer v.initLock.RUnlock()
	return v.uptimeRecorder
}
