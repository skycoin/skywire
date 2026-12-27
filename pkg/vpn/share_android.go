//go:build android

// Package vpn pkg/vpn/share_android.go c3-app-vpn
package vpn

import (
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// The app accepts hotspot connections (only it knows the hotspot interface) and passes
// each as a descriptor over an abstract unix socket. A refused dial means not up yet.

const (
	// androidShareSocketEnvKey names the abstract socket the app hands
	// connections over on; the default is the name it uses today.
	androidShareSocketEnvKey  = "SKYWIRE_ANDROID_VPN_SHARE_SOCKET"
	androidShareSocketDefault = "@com.skycoin.skywire.vpn.share"

	androidShareRedial = 2 * time.Second
)

// startSharing receives the app's hotspot connections for as long as the
// client runs, and serves them through whichever tunnel session is up.
func (c *Client) startSharing() (stop func()) {
	q := newConnQueue()
	c.sharing = true

	go func() {
		if err := c.serveShared(q); err != nil && !errors.Is(err, net.ErrClosed) {
			print(fmt.Sprintf("VPN hotspot proxy stopped: %v\n", err))
		}
	}()
	go receiveFromApp(q)

	return func() { _ = q.Close() } //nolint:errcheck
}

// receiveFromApp keeps the channel to the app open until q closes.
func receiveFromApp(q *connQueue) {
	name := os.Getenv(androidShareSocketEnvKey)
	if name == "" {
		name = androidShareSocketDefault
	}

	for {
		if uc, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: name, Net: "unix"}); err == nil {
			receiveUntilClosed(uc, q)
		}
		select {
		case <-q.done:
			return
		case <-time.After(androidShareRedial):
		}
	}
}

// receiveUntilClosed serves one channel, closing it when q closes so the
// blocked read returns.
func receiveUntilClosed(uc *net.UnixConn, q *connQueue) {
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		select {
		case <-q.done:
		case <-finished:
		}
		_ = uc.Close() //nolint:errcheck
	}()

	// The abstract namespace has no permissions, so only our own UID may hand us sockets.
	if !peerIsUs(uc) {
		print(fmt.Sprintf("VPN hotspot: %s is not held by this app; ignoring it\n", uc.RemoteAddr()))
		return
	}
	_ = receiveShared(uc, q.push) //nolint:errcheck
}

func peerIsUs(uc *net.UnixConn) bool {
	raw, err := uc.SyscallConn()
	if err != nil {
		return false
	}
	var cred *unix.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil || credErr != nil {
		return false
	}
	return int(cred.Uid) == os.Getuid()
}
