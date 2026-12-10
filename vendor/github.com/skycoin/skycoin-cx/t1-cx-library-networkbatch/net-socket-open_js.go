//go:build js

package networkbatch

import (
	"net"
	"os"
	"strconv"
	"sync"
	"syscall"
	"syscall/js"
	"time"
)

// On js/wasm Go's own network is a loopback inside one wasm instance. A page
// that provides globalThis.vnet, the virtual loopback of
// https://github.com/0magnet/bottle (vnet.js), shares one loopback between
// every instance on the page, so a CX server in one process is dialed from
// another process or from the page. Loopback TCP goes there when the page has
// it, everything else goes to Go's network as before.

// netVnetPortFirst is where a listen on port 0 starts looking for a free
// port, the start of the IANA dynamic range.
const netVnetPortFirst = 49152

// netVnetPortNext is the port the next listen on port 0 tries first.
var netVnetPortNext = netVnetPortFirst

// netVnetOwner tags this instance's ports and connections, so the page
// releases them when the process exits. bottle's proc.js sets BOTTLE_PID.
var netVnetOwner = os.Getenv("BOTTLE_PID")

// netVnetPage returns the page's vnet, or a falsy value when there is none.
func netVnetPage() js.Value {
	return js.Global().Get("vnet")
}

// netVnetPortLoopback returns the port of a loopback address, and false when
// address is not a loopback host and port.
func netVnetPortLoopback(address string) (int, bool) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return 0, false
	}
	switch host {
	case "", "localhost", "127.0.0.1", "::1", "0.0.0.0", "::":
	default:
		return 0, false
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 0 || port > 65535 {
		return 0, false
	}
	return port, true
}

// netTCPListenerOpen opens a TCP listener on address, on the page's vnet
// when it has one and address is loopback.
func netTCPListenerOpen(address string) (net.Listener, error) {
	page := netVnetPage()
	port, loopback := netVnetPortLoopback(address)
	if !page.Truthy() || !loopback {
		return net.Listen("tcp", address)
	}
	listener := &netVnetListener{
		listenerAccepted: make(chan int, 16),
		listenerDone:     make(chan struct{}),
	}
	listener.listenerOnConnection = js.FuncOf(func(_ js.Value, arguments []js.Value) any {
		select {
		case listener.listenerAccepted <- arguments[0].Int():
		case <-listener.listenerDone:
		}
		return nil
	})
	if port != 0 {
		if !page.Call("listen", port, listener.listenerOnConnection, netVnetOwner).Bool() {
			listener.listenerOnConnection.Release()
			return nil, &net.OpError{Op: "listen", Net: "tcp", Err: syscall.EADDRINUSE}
		}
		listener.listenerPort = port
		return listener, nil
	}
	for range 65536 - netVnetPortFirst {
		port = netVnetPortNext
		netVnetPortNext++
		if netVnetPortNext > 65535 {
			netVnetPortNext = netVnetPortFirst
		}
		if page.Call("listen", port, listener.listenerOnConnection, netVnetOwner).Bool() {
			listener.listenerPort = port
			return listener, nil
		}
	}
	listener.listenerOnConnection.Release()
	return nil, &net.OpError{Op: "listen", Net: "tcp", Err: syscall.EADDRINUSE}
}

// netTCPStreamOpen connects to address over TCP, on the page's vnet when it
// has one and address is loopback.
func netTCPStreamOpen(address string) (net.Conn, error) {
	page := netVnetPage()
	port, loopback := netVnetPortLoopback(address)
	if !page.Truthy() || !loopback || port == 0 {
		dialer := net.Dialer{Timeout: netDialTimeoutSeconds * time.Second}
		return dialer.Dial("tcp", address)
	}
	connection := page.Call("dial", port, netVnetOwner).Int()
	if connection < 0 {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	}
	return netVnetStreamOpen(connection, netVnetSideDialer), nil
}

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

// netVnetSideName is one side of a vnet connection as vnet.js names it.
// js.ValueOf takes only a plain string, so a call passes string(side).
type netVnetSideName string

// The sides of a vnet connection.
const (
	netVnetSideDialer   netVnetSideName = "a"
	netVnetSideAccepter netVnetSideName = "b"
)

// netVnetStreamOpen returns one side of a vnet connection as a net.Conn,
// the dialer side "a" or the accepter side "b". The program end is one end
// of a net.Pipe, and two goroutines carry the bytes between the other end
// and vnet.
func netVnetStreamOpen(connection int, side netVnetSideName) net.Conn {
	programEnd, vnetEnd := net.Pipe()
	sendDone := make(chan struct{})
	go netVnetStreamSend(vnetEnd, connection, side, sendDone)
	go netVnetStreamReceive(vnetEnd, connection, side, sendDone)
	return programEnd
}

// netVnetStreamSend sends what the program writes until the program
// closes its end, then closes this side of the vnet connection.
func netVnetStreamSend(vnetEnd net.Conn, connection int, side netVnetSideName, sendDone chan struct{}) {
	defer close(sendDone)
	page := netVnetPage()
	buffer := make([]byte, 16384)
	for {
		read, err := vnetEnd.Read(buffer)
		if read > 0 {
			payload := js.Global().Get("Uint8Array").New(read)
			js.CopyBytesToJS(payload, buffer[:read])
			if !page.Call("send", connection, string(side), payload).Bool() {
				vnetEnd.Close()
				break
			}
		}
		if err != nil {
			break
		}
	}
	page.Call("close", connection, string(side))
}

// netVnetStreamReceive writes what arrives on vnet to the program until
// the peer closes, which the program then reads as the end of the stream.
func netVnetStreamReceive(vnetEnd net.Conn, connection int, side netVnetSideName, sendDone chan struct{}) {
	defer vnetEnd.Close()
	page := netVnetPage()
	readable := make(chan struct{}, 1)
	// onReadable is not released: vnet.js may still hold it when the loop
	// ends, and a call to a released function panics.
	onReadable := js.FuncOf(func(js.Value, []js.Value) any {
		select {
		case readable <- struct{}{}:
		default:
		}
		return nil
	})
	for {
		chunk := page.Call("recv", connection, string(side))
		if chunk.Truthy() {
			received := make([]byte, chunk.Get("length").Int())
			js.CopyBytesToGo(received, chunk)
			if _, err := vnetEnd.Write(received); err != nil {
				return
			}
			continue
		}
		if page.Call("eof", connection, string(side)).Bool() {
			return
		}
		page.Call("onReadable", connection, string(side), onReadable)
		select {
		case <-readable:
		case <-sendDone:
			return
		}
	}
}
