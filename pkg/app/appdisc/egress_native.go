//go:build !js

// Package appdisc pkg/app/appdisc/egress_native.go c2-vis-appsvc
package appdisc

// canAdvertiseExit reports whether this build can be a clearnet exit, as the skysocks
// and VPN service registrations promise.
const canAdvertiseExit = true
