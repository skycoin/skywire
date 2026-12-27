//go:build unix

// Package skysocks pkg/skysocks/listen_unix.go c4-app-proxy
package skysocks

import (
	"context"
	"net"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/0magnet/bottle/vnet"
)

// ReuseListen binds with SO_REUSEADDR and SO_REUSEPORT, since every reconnect rebinds the
// port and TIME_WAIT or handoff overlap would drop the app.
func ReuseListen(addr string) (net.Listener, error) {
	// A host: or vnet: address is the OS loopback here. See bottle vnet.
	addr, _ = vnet.Split(addr)
	lc := net.ListenConfig{
		Control: func(_, _ string, c syscall.RawConn) error {
			var cerr error
			if err := c.Control(func(fd uintptr) {
				if e := unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); e != nil {
					cerr = e
					return
				}
				cerr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEPORT, 1)
			}); err != nil {
				return err
			}
			return cerr
		},
	}
	return lc.Listen(context.Background(), "tcp", addr)
}
