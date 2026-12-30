// Package visor pkg/visor/options.go c3-vis-core
package visor

import (
	"sync/atomic"

	"github.com/skycoin/skywire/pkg/ptyfsdocuments"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// Options are startup settings outside the config file. The zero value runs the config as is.
type Options struct {
	// LoadConfig reads the config again for Visor.Reload. When nil the visor
	// cannot reload, because it was handed a config it has no source for.
	LoadConfig func() (*visorconfig.V1, error)

	// LogLevel overrides the config's log level when set.
	LogLevel string
	// PprofMode is one of cpu, mem, mutex, block, trace or http; empty is off.
	PprofMode string
	// PprofAddr is where the http pprof mode listens.
	PprofAddr string

	// Hypervisors are public keys added to the config's remote hypervisors.
	Hypervisors []string
	// NoHypervisors drops the config's remote hypervisors.
	NoHypervisors bool
	// LaunchBrowser opens the hypervisor UI once the visor is up.
	LaunchBrowser bool
	// NoCSRF stops the hypervisor UI from requiring a CSRF token on
	// requests that change state.
	NoCSRF bool

	// DmsgServer pins the visor to one dmsg server public key.
	DmsgServer string
	// DmsgServerAddr dials DmsgServer at this host:port instead of asking
	// discovery for it.
	DmsgServerAddr string
	// DmsgServerMaxAttempts is how many failed connects to the pinned server
	// end startup. Zero means 5.
	DmsgServerMaxAttempts int

	// StoreLog also writes the log to <local_path>/log/skywire.log.
	StoreLog bool
	// LogJSON also writes structured JSON lines next to it (needs StoreLog).
	LogJSON bool
	// ForceColor colors the log even when it is not a terminal.
	ForceColor bool

	// PtyFsMountRun mounts each entry of pty_fs_mounts. When nil nothing is
	// mounted, and entries can only be removed.
	PtyFsMountRun PtyFsMountRun

	// PtyFsMountClear unmounts a pty fs mount left at dir after its mount
	// was stopped. May be nil.
	PtyFsMountClear func(dir string) error

	// PtyFsDocuments is the document provider PtyFsMountRun serves mounts
	// from, on Android. The local API serves it to the app when set.
	PtyFsDocuments *ptyfsdocuments.Provider

	// reloadConfigs carries the config Reload read to the run that owns the
	// visor, which then ends this visor and starts the next one with it.
	reloadConfigs chan *visorconfig.V1

	// meterReport is the last report on the network, for the next visor after a
	// Reload. The app sends one only when the network changes.
	meterReport *atomic.Pointer[visorapi.NetworkEvent]
}
