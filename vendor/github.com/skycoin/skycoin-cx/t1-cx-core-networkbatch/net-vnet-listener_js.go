//go:build js

// VIOLATION HOST-053: N, accepts connections of the virtual network of a page. cx-host-abi.tcp-socket_accept
// replaces it.

package networkbatch

import (
	"net"
	"sync"
	"syscall/js"
)

// netVnetListener is a listening vnet port.
type netVnetListener struct {
	listenerPort         int
	listenerAccepted     chan int
	listenerDone         chan struct{}
	listenerCloseOnce    sync.Once
	listenerOnConnection js.Func
}

func (listener *netVnetListener) Accept() (net.Conn, error) {
	select {
	case connection := <-listener.listenerAccepted:
		return netVnetStreamOpen(connection, netVnetSideAccepter), nil
	case <-listener.listenerDone:
		return nil, net.ErrClosed
	}
}

// Close frees the port. The callback stays alive, since vnet.js may still
// call it from a dial queued before the close.
func (listener *netVnetListener) Close() error {
	listener.listenerCloseOnce.Do(func() {
		netVnetPage().Call("unlisten", listener.listenerPort)
		close(listener.listenerDone)
	})
	return nil
}

func (listener *netVnetListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: listener.listenerPort}
}
