// Package visor pkg/visor/rpc_pty.go c3-vis-core
//
// Interactive pty sessions over the visor RPC port. `skywire cli pty start`
// connects to CLIAddr, sends pty.VisorRPCMagic, then speaks the dmsgpty CLI
// protocol. Only the proxy endpoint is served, so the caller reaches remote
// visors as this visor, with the same trust model as DmsgPtyExec, and needs
// no access to the root-owned dmsgpty unix socket.
package visor

import (
	"context"
	"io"
	"net"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/pty"
)

// rpcPtyMagicTimeout bounds how long a matched connection may take to
// deliver the prefix that cmux already peeked.
const rpcPtyMagicTimeout = 5 * time.Second

// rpcPtyServe accepts the cmux-matched pty connections on lis.
func rpcPtyServe(ctx context.Context, log *logging.Logger, lis net.Listener, v *Visor) {
	for {
		conn, err := lis.Accept()
		if err != nil {
			return
		}
		go rpcPtyConnServe(ctx, log, conn, v)
	}
}

// rpcPtyConnServe consumes the magic prefix and hands conn to the visor's
// dmsgpty host, which is looked up per connection because a network
// reconfigure can replace it.
func rpcPtyConnServe(ctx context.Context, log *logging.Logger, conn net.Conn, v *Visor) {
	magic := make([]byte, len(pty.VisorRPCMagic))
	_ = conn.SetReadDeadline(time.Now().Add(rpcPtyMagicTimeout)) //nolint:errcheck
	if _, err := io.ReadFull(conn, magic); err != nil || string(magic) != pty.VisorRPCMagic {
		_ = conn.Close() //nolint:errcheck
		return
	}
	_ = conn.SetReadDeadline(time.Time{}) //nolint:errcheck

	host := v.dmsgPty
	if host == nil {
		log.Debug("pty connection on the RPC port refused: dmsgpty is not running")
		_ = conn.Close() //nolint:errcheck
		return
	}
	ownPKAllowed := v.conf.Pty != nil && v.conf.Pty.AllowRPCExec
	host.ServeProxyConn(ctx, conn, v.conf.PK, ownPKAllowed)
}
