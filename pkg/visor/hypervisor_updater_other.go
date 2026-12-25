//go:build tinygo || !(windows || darwin || (linux && !android))

// Package visor pkg/visor/hypervisor_updater_other.go c3-vis-core
package visor

// hostUpdaterNew returns nil: there is no update box on this system.
func (hv *Hypervisor) hostUpdaterNew() hostUpdater { return nil }
