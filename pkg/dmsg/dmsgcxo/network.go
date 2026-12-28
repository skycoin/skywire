// Package dmsgcxo pkg/dmsg/dmsgcxo/network.go c1-net-dmsg
//
// Runs CXO nodes over dmsg, through the DMSGNetwork interface of pkg/cxo/node/transport.
package dmsgcxo

import (
	"context"
	"net"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
)

// Network is a dmsg client as CXO uses it.
type Network struct {
	Client *dmsg.Client
	// Dialer, when set, replaces the dmsg dial: a visor sets it to reach a
	// deployment service over skynet through its host first.
	Dialer func(ctx context.Context, addr dmsg.Addr) (net.Conn, error)
}

// Listen accepts dmsg streams on port.
func (n Network) Listen(port uint16) (net.Listener, error) {
	lis, err := n.Client.Listen(port)
	if err != nil {
		return nil, err // a nil *dmsg.Listener would not compare equal to nil
	}
	return lis, nil
}

// Dial opens a stream to port of pk.
func (n Network) Dial(ctx context.Context, pk cipher.PubKey, port uint16) (net.Conn, error) {
	addr := dmsg.Addr{PK: pk, Port: port}
	if n.Dialer != nil {
		return n.Dialer(ctx, addr)
	}
	return n.Client.Dial(ctx, addr)
}

// AddrPK returns the public key in a dmsg address, and false for any other address.
func (n Network) AddrPK(addr net.Addr) (cipher.PubKey, bool) {
	a, ok := addr.(dmsg.Addr)
	return a.PK, ok
}
