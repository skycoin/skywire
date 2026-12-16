//go:build linux || (js && wasm)

// Package cliptyfs cmd/skywire-cli/commands/ptyfs/bridge.go c4-vis-cli
//
// The via-visor dial: the local visor opens the stream to the peer's pty
// port as itself, over dmsg or a skynet route, and the CLI runs the sftp
// subsystem handshake over it.
package cliptyfs

import (
	"fmt"
	"io"
	"strings"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	"github.com/skycoin/skywire/pkg/pty"
	"github.com/skycoin/skywire/pkg/ptyfsdocuments"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// bridgeSftpDial returns a dial that opens pk's sftp subsystem through the
// local visor. auto tries skynet first and falls back to dmsg, as pty exec does.
func bridgeSftpDial(transport string, pk cipher.PubKey, user string) func() (io.ReadWriteCloser, error) {
	return func() (io.ReadWriteCloser, error) {
		if transport != internal.TransportAuto {
			return bridgeSftpOpen(transport, pk, user)
		}
		rwc, err := bridgeSftpOpen(internal.TransportSkynet, pk, user)
		if err == nil {
			return rwc, nil
		}
		rwc, derr := bridgeSftpOpen(internal.TransportDmsg, pk, user)
		if derr != nil {
			return nil, fmt.Errorf("%v; %w", err, derr)
		}
		cmdutil.Eprintf("ptyfs: %v; using dmsg\n", err) //nolint:errcheck
		return rwc, nil
	}
}

// bridgeConnTransport is a stream through the local visor. The CLI knows the
// transport it asked for, and the visor log names the path it took.
type bridgeConnTransport struct {
	ptyfsdocuments.ConnTransport
}

// TransportPath names the transport for the mount's output. The visor
// carries a dmsg bridge over its skynet transport to the peer when it has one.
func (c bridgeConnTransport) TransportPath() string {
	if c.Transport == internal.TransportDmsg {
		return "dmsg (the local visor may carry it over skynet; its log says)"
	}
	return c.Transport
}

// bridgeSftpOpen opens pk's sftp subsystem through the local visor over
// transport, dmsg or skynet.
func bridgeSftpOpen(transport string, pk cipher.PubKey, user string) (io.ReadWriteCloser, error) {
	scheme := clirpc.BridgeSchemeDmsg
	if transport == internal.TransportSkynet {
		scheme = clirpc.BridgeSchemePortSkynet
	}
	conn, err := clirpc.BridgeConn(scheme, pk, skyenv.DmsgPtyPort)
	if err != nil {
		return nil, fmt.Errorf("ptyfs: %s through the local visor: %w", transport, err)
	}
	rwc, err := pty.OpenSftpConnAs(conn, user)
	if err != nil {
		_ = conn.Close() //nolint:errcheck,gosec
		if transport == internal.TransportSkynet {
			return nil, fmt.Errorf("ptyfs: skynet: no route to the peer's pty port, or the local visor predates skynet mounts: %w", err)
		}
		return nil, fmt.Errorf("ptyfs: %s: %w", transport, err)
	}
	return bridgeConnTransport{ptyfsdocuments.ConnTransport{ReadWriteCloser: rwc, Transport: transport}}, nil
}

// mountTransportResolve returns the transport and the target without its
// scheme. A <pk>@host:port target implies tcp.
func mountTransportResolve(target string, flagChanged bool) (string, string, error) {
	scheme, rest := internal.SplitTargetScheme(target)
	if scheme == "" && strings.Contains(rest, "@") {
		scheme = internal.TransportTCP
	}
	eff, err := internal.ResolveTransport(ptyfsTransport, flagChanged, scheme)
	if err != nil {
		return "", "", fmt.Errorf("ptyfs: %w", err)
	}
	switch eff {
	case internal.TransportAuto, internal.TransportDmsg, internal.TransportSkynet, internal.TransportTCP:
	default:
		return "", "", fmt.Errorf("ptyfs: unknown --transport %q: want auto, dmsg, skynet or tcp", eff)
	}
	return eff, rest, nil
}
