//go:build linux || android

// Package network pkg/transport/network/tcp_usertimeout_linux.go c2-net-transport
package network

import (
	"net"
	"time"

	"golang.org/x/sys/unix"
)

// setTCPUserTimeout sets TCP_USER_TIMEOUT so writes to a dead peer fail in about d. GOOS
// android is not linux, hence the build tag.
func setTCPUserTimeout(c *net.TCPConn, d time.Duration) error {
	rc, err := c.SyscallConn()
	if err != nil {
		return err
	}
	var serr error
	if cerr := rc.Control(func(fd uintptr) {
		// fd is a valid OS descriptor from RawConn.Control (small positive int);
		// the timeout is a bounded constant — neither conversion can overflow.
		serr = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_USER_TIMEOUT, int(d.Milliseconds())) //nolint:gosec
	}); cerr != nil {
		return cerr
	}
	return serr
}
