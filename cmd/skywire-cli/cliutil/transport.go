// Package cliutil cmd/skywire-cli/cliutil/transport.go c4-vis-cli
//
// Transport names shared by the remote-access commands, and flag versus target scheme
// precedence. Each command supports only some transports, and this file does not dial.
package cliutil

import (
	"fmt"
	"strings"
)

// Transport names. auto is each command's default, dmsg and skynet go through the visor, and
// tcp is direct noise-TCP and needs a host:port target.
const (
	TransportAuto   = "auto"
	TransportDmsg   = "dmsg"
	TransportSkynet = "skynet"
	TransportTCP    = "tcp"
)

// targetSchemes are the `<scheme>://` prefixes a target may have. auto is flag-only and is
// never written on a target.
var targetSchemes = []string{TransportDmsg, TransportSkynet, TransportTCP}

// SplitTargetScheme splits off a leading dmsg://, skynet:// or tcp://. Any other target is
// returned unchanged with an empty scheme.
func SplitTargetScheme(target string) (scheme, rest string) {
	for _, s := range targetSchemes {
		pfx := s + "://"
		if strings.HasPrefix(target, pfx) {
			return s, target[len(pfx):]
		}
	}
	return "", target
}

// ResolveTransport picks between --transport and the target's scheme. A target scheme wins
// over an unset or auto flag, and an explicit flag that conflicts with it is an error.
func ResolveTransport(flagVal string, flagChanged bool, targetScheme string) (string, error) {
	if flagVal == "" {
		flagVal = TransportAuto
	}
	if targetScheme == "" {
		return flagVal, nil
	}
	if flagChanged && flagVal != TransportAuto && flagVal != targetScheme {
		return "", fmt.Errorf("target scheme %s:// conflicts with --transport %s; specify one", targetScheme, flagVal)
	}
	return targetScheme, nil
}
