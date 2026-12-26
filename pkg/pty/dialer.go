// Package pty pkg/pty/dialer.go c3-vis-pty
// StreamDialer lets Host use a transport other than dmsg for its outbound proxy dial.
// Listening and logging still use *dmsg.Client.
package pty

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/skycoin/skywire/pkg/cipher"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
)

// StreamDialer is the outbound dial side of pty.Host. Any net.Conn-shaped transport works,
// as the conn carries the dmsgpty protocol that NewPtyClient reads.
type StreamDialer interface {
	// DialStream opens a stream to pk:port that the caller must close. ctx bounds only the dial,
	// not later reads and writes.
	DialStream(ctx context.Context, pk cipher.PubKey, port uint16) (net.Conn, error)
}

// dmsgDialer is the default StreamDialer, which dials with dmsg.Client.DialStream.
type dmsgDialer struct {
	c *dmsg.Client
}

// NewDmsgDialer returns the dmsg StreamDialer that NewHost uses. It is exported so a
// MultiDialer or the visor's init_dmsg.go can use the same one.
func NewDmsgDialer(c *dmsg.Client) StreamDialer {
	return dmsgDialer{c: c}
}

// DialStream forwards to the underlying dmsg.Client.
func (d dmsgDialer) DialStream(ctx context.Context, pk cipher.PubKey, port uint16) (net.Conn, error) {
	if d.c == nil {
		return nil, errors.New("dmsgpty: this host runs without dmsg")
	}
	return d.c.DialStream(ctx, dmsg.Addr{PK: pk, Port: port})
}

// MultiDialer tries each StreamDialer in order, put dmsg last as fallback. A hanging one
// blocks the fallback until ctx ends, so bound ctx per attempt. An empty list is an error.
type MultiDialer []StreamDialer

// DialStream returns the first conn that succeeds, or else the joined errors of every
// strategy.
func (m MultiDialer) DialStream(ctx context.Context, pk cipher.PubKey, port uint16) (net.Conn, error) {
	if len(m) == 0 {
		return nil, fmt.Errorf("dmsgpty: MultiDialer has no strategies")
	}
	var errs []error
	for i, d := range m {
		conn, err := d.DialStream(ctx, pk, port)
		if err == nil {
			return conn, nil
		}
		errs = append(errs, fmt.Errorf("strategy %d: %w", i, err))
	}
	return nil, errors.Join(errs...)
}

// tcpDialer dials a pty host's direct TCP listener at a fixed address as the given identity,
// so a visor can reach a standalone pty host under its own key.
type tcpDialer struct {
	addr string
	pk   cipher.PubKey
	sk   cipher.SecKey
}

// NewTCPDialer dials the direct-TCP pty listener at addr as localPK.
func NewTCPDialer(addr string, localPK cipher.PubKey, localSK cipher.SecKey) StreamDialer {
	return tcpDialer{addr: addr, pk: localPK, sk: localSK}
}

// DialStream pins pk as the listener's key; the port is part of addr.
func (d tcpDialer) DialStream(ctx context.Context, pk cipher.PubKey, _ uint16) (net.Conn, error) {
	return dialNoiseTCP(ctx, d.addr, d.pk, d.sk, pk)
}
