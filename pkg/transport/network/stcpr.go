// Package network pkg/transport/network/stcpr.go c2-net-transport
package network

import (
	"context"
	"io"
	"net"

	"github.com/skycoin/skywire/pkg/cipher"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

type stcprClient struct {
	*resolvedClient
	port int
	// sharedListener, if set, is the unified port's raw virtual listener for stcpr to accept on.
	sharedListener net.Listener
}

func newStcpr(resolved *resolvedClient, port int) Client {
	client := &stcprClient{resolvedClient: resolved, port: port}
	client.netType = types.STCPR
	return client
}

// Dial implements interface
func (c *stcprClient) Dial(ctx context.Context, rPK cipher.PubKey, rPort uint16) (Transport, error) {
	if c.isClosed() {
		return nil, io.ErrClosedPipe
	}
	c.log.Debugf("Dialing PK %v", rPK)
	conn, err := c.dialVisor(ctx, rPK, c.dial)
	if err != nil {
		return nil, err
	}

	tp, err := c.initTransport(ctx, conn, rPK, rPort)
	if err != nil {
		conn.Close() //nolint:errcheck,gosec
		return nil, err
	}
	return tp, nil
}

func (c *stcprClient) dial(ctx context.Context, addr string) (net.Conn, error) {
	c.announceDial(types.STCPR, addr)
	conn, err := c.socks().DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	// Set TCP_NODELAY, or Nagle adds 40-200ms per keystroke to interactive pty and RPC traffic.
	if tcpConn, ok := conn.(*net.TCPConn); ok {
		_ = tcpConn.SetNoDelay(true) //nolint:errcheck
		configureTCPLiveness(tcpConn)
		configureTCPQueue(tcpConn)
	}
	return conn, nil
}

// Start implements Client interface
func (c *stcprClient) Start() error {
	if c.connListener != nil {
		return ErrAlreadyListening
	}
	go c.serve()
	return nil
}

func (c *stcprClient) serve() {
	var lis net.Listener
	if c.sharedListener != nil {
		// Accept on the shared listener, which the demux owns. AR still binds the actual port below.
		lis = c.sharedListener
	} else {
		var err error
		lis, err = listenWithFallback(c.genericClient, &c.port, func(addr string) (net.Listener, error) {
			return c.socks().Listen("tcp", addr)
		})
		if err != nil {
			return
		}
	}

	localAddr := lis.Addr().String()
	_, port, err := net.SplitHostPort(localAddr)
	if err != nil {
		c.log.Errorf("Failed to extract port from addr %v: %v", localAddr, err)
		return
	}
	bind := func() error { return c.ar.BindSTCPR(context.Background(), port) }
	// Peers that know the address already do not have to wait for the resolver.
	go func() {
		if c.bindUntilBound("STCPR", bind) {
			c.reRegister("STCPR", bind, nil)
		}
	}()

	c.acceptTransports(lis)
}
