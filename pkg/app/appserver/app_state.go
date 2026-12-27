// Package appserver pkg/app/appserver/app_state.go c2-vis-appsvc
package appserver

import (
	"github.com/skycoin/skywire/pkg/app/appserver/spec"
)

// AppStatus defines running status of an App.
type AppStatus int

const (
	// AppStatusStopped represents status of a stopped App.
	AppStatusStopped AppStatus = iota

	// AppStatusRunning represents status of a running App.
	AppStatusRunning

	// AppStatusErrored represents status of an errored App.
	AppStatusErrored

	// AppStatusStarting represents status of an app starting.
	AppStatusStarting
)

// String returns a string representation of the AppStatus.
func (s AppStatus) String() string {
	switch s {
	case AppStatusStopped:
		return "stopped"
	case AppStatusRunning:
		return "running"
	case AppStatusErrored:
		return "errored"
	case AppStatusStarting:
		return "starting"
	default:
		return "unknown"
	}
}

// AppConfig is the wire format of an app's launcher entry, defined in the WASM-clean
// spec package. User, Group, WorkDir and Env only apply to external processes.
type AppConfig = spec.AppConfig

// AppState defines state parameters for a registered App.
type AppState struct {
	AppConfig
	Status         AppStatus `json:"status"`
	DetailedStatus string    `json:"detailed_status"`
	// OTP is an app-published one-time code for the app's own UI. It is on AppState so it is
	// never persisted, and only shows behind hypervisor auth.
	OTP string `json:"otp,omitempty"`
	// PinnedExit is the --srv key the config had at boot for skysocks-client. Runtime only,
	// it tells the configured exit from the current one.
	PinnedExit string `json:"pinned_exit,omitempty"`
	// PinnedExitError says why the pinned exit is not relaying. Runtime-only.
	PinnedExitError string `json:"pinned_exit_error,omitempty"`
	// AutoExit is the exit the visor chose for skysocks-client at random. It is
	// never persisted. Runtime-only.
	AutoExit string `json:"auto_exit,omitempty"`
	// ConnectionNetworks counts the app's open connections by network, such as
	// skynet and dmsg, so an operator sees which path they took. Runtime-only.
	ConnectionNetworks map[string]int `json:"connection_networks,omitempty"`
}

// AppDetailedStatus is a app's detailed status.
type AppDetailedStatus string

const (
	// AppDetailedStatusStarting is set during app initialization process.
	AppDetailedStatusStarting = "Starting"

	// AppDetailedStatusRunning is set when the app is running.
	AppDetailedStatusRunning = "Running"

	// AppDetailedStatusVPNConnecting is set during VPN-client session establishment (including handshake).
	AppDetailedStatusVPNConnecting = "Connecting"

	// AppDetailedStatusReconnecting is set after connection failure, during reconnection.
	AppDetailedStatusReconnecting = "Connection failed, reconnecting"

	// AppDetailedStatusShuttingDown is set during shutdown.
	AppDetailedStatusShuttingDown = "Shutting down"

	// AppDetailedStatusStopped is set after shutdown.
	AppDetailedStatusStopped = "Stopped"
)
