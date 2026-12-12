// Package clidmsg cmd/skywire-cli/commands/dmsg/pty_remote_user.go c4-vis-cli
package clidmsg

import (
	"fmt"
	"net"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/pty"
)

// ptyRemoteUserUsage is the help text of --remote-user.
const ptyRemoteUserUsage = "run as this user on the remote; the remote allows it only if its pty.key_access lists that user for your key"

// ptyRemoteUserCheck refuses a --remote-user value that is not a user name.
func ptyRemoteUserCheck(name string) error {
	if name != "" && !pty.RemoteUserNameValid(name) {
		return fmt.Errorf("--remote-user %q is not a valid user name", name)
	}
	return nil
}

// ptyBridgeDial opens a stream to rPK's pty port through the local visor, so
// the CLI does the pty handshake itself and can ask for a remote user. Auto
// tries skynet, then dmsg.
func ptyBridgeDial(transport string, rPK cipher.PubKey, port uint16) (net.Conn, error) {
	switch transport {
	case internal.TransportDmsg:
		return clirpc.BridgeConn(clirpc.BridgeSchemeDmsg, rPK, port)
	case internal.TransportSkynet:
		return clirpc.BridgeConn(clirpc.BridgeSchemePortSkynet, rPK, port)
	}
	conn, err := clirpc.BridgeConn(clirpc.BridgeSchemePortSkynet, rPK, port)
	if err == nil {
		return conn, nil
	}
	conn, derr := clirpc.BridgeConn(clirpc.BridgeSchemeDmsg, rPK, port)
	if derr != nil {
		return nil, fmt.Errorf("skynet: %v; dmsg: %w", err, derr)
	}
	return conn, nil
}
