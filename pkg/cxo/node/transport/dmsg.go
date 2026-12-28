// Package transport pkg/cxo/node/transport/dmsg.go c2-net-cxo
//
// A CXO transport factory over skywire's DMSG network instead of raw TCP.
package transport

import (
	"context"
	"fmt"
	"net"
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
)

// DefaultCXOPort is the DMSG port CXO listens on and dials when the caller names none.
const DefaultCXOPort uint16 = 50

// DMSGNetwork reaches peers by public key and port. The caller supplies it, so that CXO does
// not import dmsg.
type DMSGNetwork interface {
	Listen(port uint16) (net.Listener, error)
	Dial(ctx context.Context, pk cipher.PubKey, port uint16) (net.Conn, error)
	// AddrPK returns the public key of a peer from the remote address of its conn.
	AddrPK(addr net.Addr) (cipher.PubKey, bool)
}

// DMSGFactory creates and manages CXO connections over DMSG streams, with the same
// interface as TCPFactory.
type DMSGFactory struct {
	AcceptedCallback func(conn *Connection)

	// MaxPendingAccepts caps in-flight AcceptedCallback calls, to backpressure the listener.
	// Zero means unbounded.
	MaxPendingAccepts int

	network DMSGNetwork
	port    uint16

	mu       sync.Mutex
	listener net.Listener
	closed   bool
	sem      chan struct{} // nil when MaxPendingAccepts == 0
}

// NewDMSGFactory creates a new DMSGFactory on the given DMSG network.
// The port parameter specifies the DMSG port to listen on and dial to.
func NewDMSGFactory(network DMSGNetwork, port uint16) *DMSGFactory {
	return &DMSGFactory{
		network: network,
		port:    port,
	}
}

// Listen starts listening on the DMSG port for incoming CXO connections.
func (f *DMSGFactory) Listen() error {
	lis, err := f.network.Listen(f.port)
	if err != nil {
		return fmt.Errorf("dmsg listen on port %d: %w", f.port, err)
	}

	f.mu.Lock()
	f.listener = lis
	if f.MaxPendingAccepts > 0 {
		f.sem = make(chan struct{}, f.MaxPendingAccepts)
	}
	f.mu.Unlock()

	go f.acceptLoop(lis)
	return nil
}

// Address returns a string representation of the listening address (PK:port).
func (f *DMSGFactory) Address() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listener != nil {
		return f.listener.Addr().String()
	}
	return ""
}

// Connect dials a CXO node over DMSG by public key. A canceled or expired ctx aborts the
// dial.
func (f *DMSGFactory) Connect(ctx context.Context, remotePK cipher.PubKey) (*Connection, error) {
	conn, err := f.network.Dial(ctx, remotePK, f.port)
	if err != nil {
		return nil, fmt.Errorf("dmsg dial %s:%d: %w", remotePK, f.port, err)
	}
	return newConnection(conn, false).remotePKSet(remotePK), nil
}

// Close stops the factory and closes the listener.
func (f *DMSGFactory) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.closed {
		return
	}
	f.closed = true
	if f.listener != nil {
		f.listener.Close() //nolint:errcheck,gosec
	}
}

func (f *DMSGFactory) acceptLoop(lis net.Listener) {
	// f.sem is set once in Listen before this goroutine starts, so
	// reading it without the lock is safe.
	sem := f.sem
	for {
		// Block before Accept when the callback queue is full, to push back on the remote
		// instead of piling up handshake goroutines.
		if sem != nil {
			sem <- struct{}{}
		}
		conn, err := lis.Accept()
		if err != nil {
			if sem != nil {
				<-sem
			}
			return
		}
		c := newConnection(conn, false)
		if pk, ok := f.network.AddrPK(conn.RemoteAddr()); ok {
			c.remotePKSet(pk)
		}
		cb := f.AcceptedCallback
		if cb == nil {
			if sem != nil {
				<-sem
			}
			continue
		}
		go func() {
			defer func() {
				if sem != nil {
					<-sem
				}
			}()
			cb(c)
		}()
	}
}
