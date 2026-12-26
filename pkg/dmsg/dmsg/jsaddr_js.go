//go:build js && wasm

// Package dmsg pkg/dmsg/dmsg/jsaddr_js.go c1-net-dmsg
//
// Shared by the browser WebSocket and WebTransport adapters. It is js&&wasm so that std Go
// builds, which also dial WT natively, get it too.
package dmsg

// wsAddr is the net.Addr for a browser WebSocket / WebTransport connection.
type wsAddr string

func (wsAddr) Network() string  { return "ws" }
func (a wsAddr) String() string { return string(a) }

// wsTimeoutError is the net.Error returned when a read deadline elapses.
type wsTimeoutError struct{}

func (wsTimeoutError) Error() string   { return "ws: i/o timeout" }
func (wsTimeoutError) Timeout() bool   { return true }
func (wsTimeoutError) Temporary() bool { return true }
