//go:build !windows || tinygo

// Package visor pkg/visor/hypervisor_updater_other.go c3-vis-core
package visor

// hostUpdaterNew returns nil: only the Windows install updates itself.
func (hv *Hypervisor) hostUpdaterNew() hostUpdater { return nil }
