//go:build js

package networkbatch

// netVnetSideName is one side of a vnet connection as vnet.js names it.
// js.ValueOf takes only a plain string, so a call passes string(side).
type netVnetSideName string

// The sides of a vnet connection.
const (
	netVnetSideDialer   netVnetSideName = "a"
	netVnetSideAccepter netVnetSideName = "b"
)
