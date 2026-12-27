// Package transport pkg/cxo/node/transport/noise_tcp.go c2-net-cxo
package transport

import (
	"fmt"
	"net"
	"time"

	"github.com/flynn/noise"

	"github.com/skycoin/skywire/pkg/cipher"
	skynoise "github.com/skycoin/skywire/pkg/dmsg/noise"
)

// noiseHandshakeTimeout bounds the XX handshake on a CXO TCP conn.
const noiseHandshakeTimeout = 30 * time.Second

// noiseConn is a net.Conn whose Read and Write are Noise-encrypted. Everything else
// comes from the embedded conn.
type noiseConn struct {
	net.Conn
	rw  *skynoise.ReadWriter
	rPK cipher.PubKey
}

func (c *noiseConn) Read(p []byte) (int, error)  { return c.rw.Read(p) }
func (c *noiseConn) Write(p []byte) (int, error) { return c.rw.Write(p) }

// RemotePK returns the peer's static public key, learned during the XX
// handshake.
func (c *noiseConn) RemotePK() cipher.PubKey { return c.rPK }

// wrapNoiseXX runs a Noise_XX handshake and returns an encrypted net.Conn. XX needs no
// pinned remote key, so the peer PK is learned during the handshake.
func wrapNoiseXX(raw net.Conn, localPK cipher.PubKey, localSK cipher.SecKey, initiator bool) (*noiseConn, error) {
	ns, err := skynoise.New(noise.HandshakeXX, skynoise.Config{
		LocalPK:   localPK,
		LocalSK:   localSK,
		Initiator: initiator,
	})
	if err != nil {
		return nil, fmt.Errorf("cxo-tcp noise init: %w", err)
	}
	rw := skynoise.NewReadWriter(raw, ns)
	if err := rw.Handshake(noiseHandshakeTimeout); err != nil {
		return nil, fmt.Errorf("cxo-tcp noise handshake: %w", err)
	}
	return &noiseConn{Conn: raw, rw: rw, rPK: rw.RemoteStatic()}, nil
}
