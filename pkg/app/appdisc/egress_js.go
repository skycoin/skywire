//go:build js

// Package appdisc pkg/app/appdisc/egress_js.go c2-vis-appsvc
package appdisc

// canAdvertiseExit is false on js/wasm, which cannot open arbitrary TCP/UDP, so a
// registered exit would fail every clearnet request.
const canAdvertiseExit = false
