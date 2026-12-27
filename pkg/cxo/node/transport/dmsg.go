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
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// DefaultCXOPort is the DMSG port for CXO, taken from skyenv so it cannot clash with
// other ports such as DmsgHypervisorPort.
const DefaultCXOPort = skyenv.DmsgCXOPort

// DMSGFactory creates and manages CXO connections over DMSG streams, with the same
// interface as TCPFactory.
type DMSGFactory struct {
	AcceptedCallback func(conn *Connection)

	// MaxPendingAccepts caps in-flight AcceptedCallback calls, to backpressure the listener.
	// Zero means unbounded.
	MaxPendingAccepts int

	// Dial, when set, replaces the dmsg dial in Connect: a visor sets it to
	// reach a deployment service over skynet through its host first.
	Dial func(ctx context.Context, addr dmsg.Addr) (net.Conn, error)

	dmsgC *dmsg.Client
	port  uint16

	mu       sync.Mutex
	listener *dmsg.Listener
	closed   bool
	sem      chan struct{} // nil when MaxPendingAccepts == 0
}

// NewDMSGFactory creates a new DMSGFactory using the given DMSG client.
// The port parameter specifies the DMSG port to listen on and dial to.
func NewDMSGFactory(dmsgC *dmsg.Client, port uint16) *DMSGFactory {
	return &DMSGFactory{
		dmsgC: dmsgC,
		port:  port,
	}
}

// Listen starts listening on the DMSG port for incoming CXO connections.
func (f *DMSGFactory) Listen() error {
	lis, err := f.dmsgC.Listen(f.port)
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
	addr := dmsg.Addr{PK: remotePK, Port: f.port}
	dial := f.dmsgC.Dial
	if f.Dial != nil {
		dial = f.Dial
	}
	conn, err := dial(ctx, addr)
	if err != nil {
		return nil, fmt.Errorf("dmsg dial %v: %w", addr, err)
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
		if addr, ok := conn.RemoteAddr().(dmsg.Addr); ok {
			c.remotePKSet(addr.PK)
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
