//go:build !mobile

// Package visor pkg/visor/hypervisor_tpviz.go c3-vis-core
package visor

// tpvizEnabled reports whether this build serves the network-visualizer backend. Desktop
// always does, to keep /tp-viz/ from returning 404.
func tpvizEnabled() bool { return true }
