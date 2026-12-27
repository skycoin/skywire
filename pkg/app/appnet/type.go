// Package appnet pkg/app/appnet/type.go c2-vis-appsvc
package appnet

// Type represents the network type.
type Type string

const (
	// TypeDmsg is a network type for dmsg communication.
	TypeDmsg Type = "dmsg"
	// TypeSkynet is a network type for skywire communication.
	TypeSkynet Type = "skynet"
	// TypeTCPDirect is noise-XK over raw TCP between known endpoints, with no dmsg-disc or
	// routing. See pkg/dmsg/tcpnoise and #2706.
	TypeTCPDirect Type = "tcp-direct"
)

// IsValid checks whether the network contains valid value for the type.
func (n Type) IsValid() bool {
	_, ok := validNetworks[n]
	return ok
}

// nolint: gochecknoglobals
var (
	validNetworks = map[Type]struct{}{
		TypeDmsg:      {},
		TypeSkynet:    {},
		TypeTCPDirect: {},
	}
)
