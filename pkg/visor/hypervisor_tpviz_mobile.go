//go:build mobile

// Package visor pkg/visor/hypervisor_tpviz_mobile.go c3-vis-core
package visor

// tpvizEnabled is false on mobile, which has no hvui to use tpviz and would only pay its
// fetches and tickers. See hypervisor.go.
func tpvizEnabled() bool { return false }
