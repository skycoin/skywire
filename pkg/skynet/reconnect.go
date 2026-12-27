// Package skynet pkg/skynet/reconnect.go c2-app-skynet
package skynet

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

// earlyReadLimit bounds what is kept of a local side that sends while the
// remote is down.
const earlyReadLimit = 64 * 1024

var (
	errLocalClosed  = errors.New("the local connection closed")
	errClientClosed = errors.New("the client closed")
)

// SetReconnect makes the dial of an accepted connection repeat after delay
// until it works or the local connection or the client closes.
func (c *Client) SetReconnect(delay time.Duration) {
	c.reconnect, c.reconnectDelay = true, delay
}

// dialFor dials the remote for localConn. The reader starts with what the
// local side sent meanwhile.
func (c *Client) dialFor(localConn net.Conn) (net.Conn, io.Reader, error) {
	remoteConn, err := c.dialRemote()
	if err == nil || !c.reconnect {
		return remoteConn, localConn, err
	}
	early := earlyReadStart(localConn)
	for attempt := 1; ; attempt++ {
		c.log.WithError(err).Warnf("Dial attempt %d failed; retrying in %v", attempt, c.reconnectDelay)
		select {
		case <-c.closeCh:
			return nil, nil, fmt.Errorf("dial canceled: %w", errClientClosed)
		case <-early.ended:
			return nil, nil, fmt.Errorf("dial canceled: %w", errLocalClosed)
		case <-time.After(c.reconnectDelay):
		}
		if remoteConn, err = c.dialRemote(); err == nil {
			c.log.Infof("Dial succeeded after %d retries", attempt)
			return remoteConn, early.stop(), nil
		}
	}
}

// earlyRead reads a local connection while its remote is dialed, as only a
// read shows that the other end is gone.
type earlyRead struct {
	conn  net.Conn
	sent  bytes.Buffer
	ended chan struct{}
	done  chan struct{}
}

func earlyReadStart(conn net.Conn) *earlyRead {
	e := &earlyRead{conn: conn, ended: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(e.done)
		chunk := make([]byte, 4096)
		for e.sent.Len() < earlyReadLimit {
			n, err := conn.Read(chunk)
			e.sent.Write(chunk[:n])
			if err != nil {
				var ne net.Error
				if !errors.As(err, &ne) || !ne.Timeout() {
					close(e.ended)
				}
				return
			}
		}
	}()
	return e
}

// stop ends the early read and returns a reader of all the local side sends.
func (e *earlyRead) stop() io.Reader {
	_ = e.conn.SetReadDeadline(time.Now()) //nolint:errcheck // a closed conn ends the read as well
	<-e.done
	_ = e.conn.SetReadDeadline(time.Time{}) //nolint:errcheck // the forward meets the error
	return io.MultiReader(&e.sent, e.conn)
}
