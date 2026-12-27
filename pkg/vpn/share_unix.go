//go:build unix && !tinygo

// Package vpn pkg/vpn/share_unix.go c3-app-vpn
package vpn

import (
	"io"
	"net"
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

// shareMaxFDs bounds descriptors per message. The extra room keeps a misbehaving sender's
// extras from being truncated and leaked instead of closed.
const shareMaxFDs = 8

// receiveShared reads handed-over conns from uc until it ends, each one SCM_RIGHTS
// descriptor on a single byte, and passes each to push.
func receiveShared(uc *net.UnixConn, push func(net.Conn) bool) error {
	buf := make([]byte, 1)
	oob := make([]byte, unix.CmsgSpace(4*shareMaxFDs))
	for {
		n, oobn, _, _, err := uc.ReadMsgUnix(buf, oob)
		if err != nil {
			return err
		}
		if n == 0 && oobn == 0 {
			return io.EOF
		}
		msgs, err := unix.ParseSocketControlMessage(oob[:oobn])
		if err != nil {
			continue
		}
		for i := range msgs {
			fds, err := unix.ParseUnixRights(&msgs[i])
			if err != nil {
				continue
			}
			for _, fd := range fds {
				conn, err := fdConn(fd)
				if err != nil {
					continue
				}
				push(conn)
			}
		}
	}
}

// fdConn adopts a received socket descriptor as a net.Conn. FileConn takes a
// duplicate, so the original is closed here either way.
func fdConn(fd int) (net.Conn, error) {
	f := os.NewFile(uintptr(fd), "shared")
	defer f.Close() //nolint:errcheck
	return net.FileConn(f)
}

// connQueue is a net.Listener fed by hand with connections the phone app accepted
// (share_android.go).
type connQueue struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func newConnQueue() *connQueue {
	return &connQueue{conns: make(chan net.Conn), done: make(chan struct{})}
}

// push hands conn to Accept, closing it instead when the queue has closed.
func (q *connQueue) push(conn net.Conn) bool {
	select {
	case q.conns <- conn:
		return true
	case <-q.done:
		_ = conn.Close() //nolint:errcheck
		return false
	}
}

func (q *connQueue) Accept() (net.Conn, error) {
	select {
	case conn := <-q.conns:
		return conn, nil
	case <-q.done:
		return nil, net.ErrClosed
	}
}

func (q *connQueue) Close() error {
	q.once.Do(func() { close(q.done) })
	return nil
}

func (q *connQueue) Addr() net.Addr { return shareAddr{} }

type shareAddr struct{}

func (shareAddr) Network() string { return "share" }
func (shareAddr) String() string  { return "hotspot" }
