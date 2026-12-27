// Package skynet pkg/skynet/client.go c2-app-skynet
package skynet

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/0magnet/bottle/vnet"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
)

// DialRemoteFunc returns a fresh authenticated net.Conn to the remote
// skynet server. The Client calls it per-accept so each local TCP
// connection gets its own independent remote tunnel — necessary
// because the skynet wire is a raw byte stream with no per-connection
// framing, so concurrent or even tightly-sequenced local conns
// sharing a single remoteConn would interleave bytes and corrupt
// payloads.
//
// The handshake (ready-signal read + port-request write + reply
// read) lives inside Client.Connect, which the caller invokes
// against the returned conn before forwarding. Implementations
// typically wrap the host visor's appCl.Dial to the
// SkyForwardingServerPort.
type DialRemoteFunc func() (net.Conn, error)

// Client connects to a remote skynet server and forwards traffic to a local port.
// Pre-2026-05-21 this was single-shot: one Connect + one Serve = one
// local accept + forward + exit. That tore down the cli skynet
// start app after every curl, leaked the local listener for ~minutes,
// and made the port-forward operationally useless for any
// multi-connection workload. The current shape accepts in a loop and
// dials a fresh remote per accept so sequential local clients each
// get a clean independent forward.
type Client struct {
	log         logging.FieldLogger
	remotePK    cipher.PubKey
	remotePort  int
	localPort   int
	dialRemote  DialRemoteFunc
	localLis    net.Listener
	mu          sync.RWMutex
	closeCh     chan struct{}
	closeOnce   sync.Once
	activeConns sync.WaitGroup

	reconnect      bool
	reconnectDelay time.Duration
}

// NewClient creates a new skynet client. dialRemote is called once
// per accepted local connection to produce a fresh remote conn.
func NewClient(log logging.FieldLogger, remotePK cipher.PubKey, remotePort, localPort int, dialRemote DialRemoteFunc) *Client {
	return &Client{
		log:        log,
		remotePK:   remotePK,
		remotePort: remotePort,
		localPort:  localPort,
		dialRemote: dialRemote,
		closeCh:    make(chan struct{}),
	}
}

// Connect runs the skynet handshake against a freshly-dialed remote
// conn: read ready-signal, send port-request, read reply. Returns
// nil on success — the conn is then ready for raw byte forwarding.
// Errors close the conn and propagate; caller should drop the
// local conn that triggered the dial.
func (c *Client) Connect(remoteConn net.Conn) error {
	// Wait for ready signal from server to ensure noise handshake is complete
	readyBuf := make([]byte, 1)
	if _, err := remoteConn.Read(readyBuf); err != nil {
		return fmt.Errorf("failed to read ready signal: %w", err)
	}
	c.log.Debug("Received ready signal from server")

	// Send connection request
	msg := clientMsg{Port: c.remotePort}

	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("failed to marshal request: %w", err)
	}

	if _, err := remoteConn.Write(data); err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}

	c.log.Debugf("Sent connection request for port %d", c.remotePort)

	reply, err := ServerReplyRead(remoteConn)
	if err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}

	if reply.Error != nil {
		return fmt.Errorf("server error: %s", *reply.Error)
	}

	c.log.Debug("Skynet handshake complete on fresh remote conn")
	return nil
}

// Serve binds the local listener and runs the accept loop. Each
// accepted local conn gets its own goroutine + fresh remote dial.
// Returns when the listener closes (Client.Close) or Accept errors
// non-recoverably.
func (c *Client) Serve() error {
	addr := fmt.Sprintf("127.0.0.1:%d", c.localPort)
	// vnet.Listen is net.Listen natively and the page's virtual loopback in a
	// browser visor, so a forwarded port is reachable from the tab.
	lis, err := vnet.Listen("tcp", addr)
	if err != nil {
		if errors.Is(err, os.ErrPermission) && c.localPort < 1024 {
			return fmt.Errorf("failed to listen on %s: %w (ports below 1024 need extra privileges, pick a local port of 1024 or above)", addr, err)
		}
		return fmt.Errorf("failed to listen on %s: %w", addr, err)
	}

	c.mu.Lock()
	c.localLis = lis
	c.mu.Unlock()

	c.log.Infof("Listening on %s, forwarding to remote port %d (accept loop)", addr, c.remotePort)

	for {
		conn, err := lis.Accept()
		if err != nil {
			select {
			case <-c.closeCh:
				return nil
			default:
				if errors.Is(err, net.ErrClosed) {
					return nil
				}
				c.log.WithError(err).Error("Accept failed")
				return err
			}
		}

		c.activeConns.Add(1)
		go func(localConn net.Conn) {
			defer c.activeConns.Done()
			c.handleLocalConn(localConn)
		}(conn)
	}
}

// handleLocalConn services one accepted local TCP connection: dial a
// fresh remote conn, do the skynet handshake, forward bytes both
// ways until either side closes, then tear down both ends.
//
// Per-conn remote dial is the right model for this transport — the
// skynet wire is raw bytes with no per-conn framing, so re-using a
// single remoteConn across multiple local conns would interleave
// their payloads.
func (c *Client) handleLocalConn(localConn net.Conn) {
	defer func() { _ = localConn.Close() }() //nolint:errcheck

	remoteConn, local, err := c.dialFor(localConn)
	if err != nil {
		c.log.WithError(err).Warn("handleLocalConn: dial remote failed; dropping local conn")
		return
	}
	defer func() { _ = remoteConn.Close() }() //nolint:errcheck

	if _, atPort := remoteConn.(PortConn); !atPort {
		if err := c.Connect(remoteConn); err != nil {
			c.log.WithError(err).Warn("handleLocalConn: skynet handshake failed; dropping conn")
			return
		}
	}

	c.forwardOnce(localConn, local, remoteConn)
}

// forwardOnce joins one local conn, read through local, with one remote conn. It ends
// early when the client closes.
func (c *Client) forwardOnce(localConn net.Conn, local io.Reader, remoteConn net.Conn) {
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		select {
		case <-c.closeCh:
			_ = localConn.Close()  //nolint:errcheck
			_ = remoteConn.Close() //nolint:errcheck
		case <-finished:
		}
	}()

	sendErr, replyErr := netutil.Join(localReadConn{localConn, local}, remoteConn, 0)
	for name, err := range map[string]error{"local->remote": sendErr, "remote->local": replyErr} {
		if err != nil && !errors.Is(err, net.ErrClosed) {
			c.log.WithError(err).Debug(name + " copy ended")
		}
	}
	c.log.Debug("Raw TCP forwarding completed")
}

// localReadConn reads through read, which first repeats bytes already taken from Conn.
type localReadConn struct {
	net.Conn
	read io.Reader
}

func (c localReadConn) Read(p []byte) (int, error) { return c.read.Read(p) }

// CloseWrite ends the direction to the local program.
func (c localReadConn) CloseWrite() error {
	cw, ok := c.Conn.(interface{ CloseWrite() error })
	if !ok {
		return errors.ErrUnsupported
	}
	return cw.CloseWrite()
}

// Close stops the client. Subsequent Accept calls return ErrClosed.
// Active per-conn forwards drain via the closeCh in forwardOnce.
func (c *Client) Close() error {
	var err error
	c.closeOnce.Do(func() {
		close(c.closeCh)

		c.mu.Lock()
		if c.localLis != nil {
			if cErr := c.localLis.Close(); cErr != nil {
				err = cErr
			}
		}
		c.mu.Unlock()

		c.activeConns.Wait()
	})
	return err
}

// RemotePK returns the remote public key
func (c *Client) RemotePK() cipher.PubKey {
	return c.remotePK
}

// RemotePort returns the remote port
func (c *Client) RemotePort() int {
	return c.remotePort
}

// LocalPort returns the local port
func (c *Client) LocalPort() int {
	return c.localPort
}
