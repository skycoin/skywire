// Package network pkg/transport/network/leased_listener.go c2-net-transport
package network

import (
	"net"
	"sync"
)

// leasedListener hands one listener to a row of clients, one after another. A
// client closes its lease when it is replaced, and the listener stays open.
type leasedListener struct {
	net.Listener
	conns  chan net.Conn
	start  sync.Once
	ended  chan struct{}
	reason error // set before ended closes
}

func newLeasedListener(l net.Listener) *leasedListener {
	return &leasedListener{Listener: l, conns: make(chan net.Conn), ended: make(chan struct{})}
}

// lease returns a listener whose Close ends only that lease.
func (l *leasedListener) lease() net.Listener {
	l.start.Do(func() { go l.acceptLoop() })
	return &listenerLease{leasedListener: l, closed: make(chan struct{})}
}

func (l *leasedListener) acceptLoop() {
	defer close(l.ended)
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			l.reason = err
			return
		}
		l.conns <- conn
	}
}

type listenerLease struct {
	*leasedListener
	closeOnce sync.Once
	closed    chan struct{}
}

func (l *listenerLease) Accept() (net.Conn, error) {
	select {
	case <-l.closed:
		return nil, net.ErrClosed
	default:
	}
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	case <-l.ended:
		return nil, l.reason
	}
}

func (l *listenerLease) Close() error {
	l.closeOnce.Do(func() { close(l.closed) })
	return nil
}
