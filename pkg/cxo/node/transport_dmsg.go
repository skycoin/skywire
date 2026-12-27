// Package node pkg/cxo/node/transport_dmsg.go c2-net-cxo
// transport_dmsg.go implements the DMSG transport for CXO nodes,
// allowing CXO peer connections over skywire's DMSG network.
package node

import (
	"context"
	"errors"
	"net"
	"sync"

	skycipher "github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/node/transport"
)

// DMSG is the DMSG transport of a CXO Node, addressing peers by public key instead of
// IP:port.
type DMSG struct {
	*transport.DMSGFactory

	n *Node

	mx sync.Mutex

	listening bool
	cs        map[cipher.PubKey]*Conn // remote PK -> connection
}

func newDMSG(n *Node, factory *transport.DMSGFactory) *DMSG {
	d := &DMSG{
		DMSGFactory: factory,
		n:           n,
		cs:          make(map[cipher.PubKey]*Conn),
	}
	d.AcceptedCallback = d.acceptConn
	// Cap in-flight accepts at the pending-connection limit, so a slow handshake path
	// backpressures dmsg instead of piling up goroutines until OOM.
	d.MaxPendingAccepts = n.config.MaxPendingConnections
	return d
}

func (d *DMSG) addConn(pk cipher.PubKey, c *Conn) {
	d.mx.Lock()
	old := d.cs[pk]
	d.cs[pk] = c
	d.mx.Unlock()
	// Close the superseded conn, since dmsg may not report it and each reconnect would leak.
	// Close outside d.mx, because closeConn takes it again.
	if old != nil && old != c {
		old.Close() //nolint:errcheck,gosec
	}
}

func (d *DMSG) getConn(pk cipher.PubKey) *Conn {
	d.mx.Lock()
	defer d.mx.Unlock()
	return d.cs[pk]
}

// Listen starts accepting CXO connections over DMSG.
func (d *DMSG) Listen() error {
	d.mx.Lock()
	defer d.mx.Unlock()

	if d.listening {
		return ErrAlreadyListen
	}

	if err := d.DMSGFactory.Listen(); err != nil {
		return err
	}

	d.listening = true
	return nil
}

// ConnectPK returns a healthy cached conn or dials, bounded by ctx. A dead cached conn
// is evicted, but a silent half-dead one is not detected.
func (d *DMSG) ConnectPK(ctx context.Context, remotePK cipher.PubKey) (*Conn, error) {
	d.n.Debugf(NewOutConnPin, "[dmsg:%s] connecting", remotePK.String())

	// Check if connection already exists AND is alive.
	if c := d.getConn(remotePK); c != nil {
		if connIsAlive(c) {
			return c, nil
		}
		// Evict the stale cached conn before re-dialing. closeConn is safe on a closing Conn.
		d.n.Debugf(NewOutConnPin, "[dmsg:%s] cached conn is stale; evicting before re-dial", remotePK.String())
		d.closeConn(c)
	}

	// Adopt a node-level conn not yet in d.cs instead of dialing back, since a second conn
	// closes the first mid-fill. Skip TCP conns.
	var peerID skycipher.PubKey
	copy(peerID[:], remotePK[:])
	if existing, ok := d.n.hasPeer(peerID); ok && !existing.TCP() && connIsAlive(existing) {
		d.n.Debugf(NewOutConnPin, "[dmsg:%s] adopting existing conn; skipping redundant reverse dial", remotePK.String())
		// Cache the adopted conn so getConn finds it and closeConn can evict it.
		d.addConn(remotePK, existing)
		return existing, nil
	}

	// Dial over DMSG
	fc, err := d.DMSGFactory.Connect(ctx, remotePK)
	if err != nil {
		return nil, err
	}

	// Init connection (handshake, etc.)
	c, err := d.n.initConn(ctx, fc, false)
	if err != nil {
		d.n.Errorf(err, "[dmsg:%s] failed to connect", remotePK.String())
		if !fc.Closed() {
			fc.Close() //nolint:errcheck,gosec
		}
		return nil, err
	}

	d.addConn(remotePK, c)
	return c, nil
}

func (d *DMSG) acceptConn(fc *transport.Connection) {
	d.n.Debugf(NewInConnPin, "[dmsg] accepting connection from %s", fc.GetRemoteAddr())

	c, err := d.n.initConn(context.Background(), fc, true)
	if err != nil {
		d.n.Errorf(err, "[dmsg] failed to accept from %s", fc.GetRemoteAddr())
		if !fc.Closed() {
			fc.Close() //nolint:errcheck,gosec
		}
		return
	}

	// Extract remote PK from connection.
	// c.PeerID() returns skycoin/src/cipher.PubKey; convert to skywire cipher.PubKey
	peerID := c.PeerID()
	var pk cipher.PubKey
	copy(pk[:], peerID[:])
	if pk != (cipher.PubKey{}) {
		d.addConn(pk, c)
	}
}

// closeConn drops c from d.cs and closes its transport. Without both, ConnectPK returns
// a dead conn and the read and write goroutines leak.
func (d *DMSG) closeConn(c *Conn) {
	d.mx.Lock()
	defer d.mx.Unlock()
	for pk, cached := range d.cs {
		if cached == c {
			delete(d.cs, pk)
			break
		}
	}
	if !c.Connection.Closed() {
		c.Connection.Close()
	}
}

// connIsAlive is false if closeq or the transport is closed. A silent half-dead conn
// still passes, so callers need their own deadline.
func connIsAlive(c *Conn) bool {
	if c == nil {
		return false
	}
	select {
	case <-c.closeq:
		return false
	default:
	}
	if c.Connection != nil && c.Connection.Closed() {
		return false
	}
	return true
}

// CloseConn closes a connection by remote public key.
func (d *DMSG) CloseConn(pk cipher.PubKey) error {
	d.mx.Lock()
	defer d.mx.Unlock()

	c, ok := d.cs[pk]
	if !ok {
		return errors.New("connection not found")
	}

	if !c.Connection.Closed() {
		c.Connection.Close() //nolint:errcheck,gosec
	}

	delete(d.cs, pk)
	return nil
}

// Connections returns a list of connected remote public keys.
func (d *DMSG) Connections() []cipher.PubKey {
	d.mx.Lock()
	defer d.mx.Unlock()

	pks := make([]cipher.PubKey, 0, len(d.cs))
	for pk := range d.cs {
		pks = append(pks, pk)
	}
	return pks
}

// PeerAddr returns the remote address of the live conn to pk, if there is one.
func (d *DMSG) PeerAddr(pk cipher.PubKey) (net.Addr, bool) {
	c := d.getConn(pk)
	if c == nil || !connIsAlive(c) {
		return nil, false
	}
	return c.GetRemoteAddr(), true
}

// Drop closes the conn to pk, so the next ConnectPK dials again.
func (d *DMSG) Drop(pk cipher.PubKey) {
	if c := d.getConn(pk); c != nil {
		d.closeConn(c)
	}
}
