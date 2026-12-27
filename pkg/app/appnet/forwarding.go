// Package appnet pkg/app/appnet/forwarding.go c2-vis-appsvc
package appnet

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/logging"
)

// nolint: gochecknoglobals
var (
	rawTCPForwardConns   = make(map[uuid.UUID]*RawTCPForwardConn)
	rawTCPForwardConnsMu sync.Mutex
)

// RawTCPForwardDialFunc returns a fresh remote conn, ready to carry bytes, for
// one accepted local connection.
type RawTCPForwardDialFunc func() (net.Conn, error)

// RawTCPForwardConn handles raw TCP port forwarding over skywire.
// Network identifies the underlying transport ("skynet" or "dmsg")
// so the listing surfaces it back to clients; empty is treated as
// skynet for back-compat with older entries.
type RawTCPForwardConn struct {
	ID         uuid.UUID `json:"id"`
	Network    string    `json:"network"`
	LocalPort  int       `json:"local_port"`
	RemotePort int       `json:"remote_port"`
	dial       RawTCPForwardDialFunc
	listener   net.Listener
	mu         sync.Mutex
	firstConn  net.Conn
	openConns  map[net.Conn]struct{}
	closeOnce  sync.Once
	closeChan  chan struct{}
	log        *logging.Logger
}

// AddRawTCPForwarding adds RawTCPForwardConn with its ID
func AddRawTCPForwarding(fwd *RawTCPForwardConn) {
	rawTCPForwardConnsMu.Lock()
	defer rawTCPForwardConnsMu.Unlock()
	rawTCPForwardConns[fwd.ID] = fwd
}

// GetRawTCPForwardConn gets a RawTCPForwardConn by ID
func GetRawTCPForwardConn(id uuid.UUID) *RawTCPForwardConn {
	rawTCPForwardConnsMu.Lock()
	defer rawTCPForwardConnsMu.Unlock()
	return rawTCPForwardConns[id]
}

// GetAllRawTCPForwardConns gets all RawTCPForwardConns
func GetAllRawTCPForwardConns() map[uuid.UUID]*RawTCPForwardConn {
	rawTCPForwardConnsMu.Lock()
	defer rawTCPForwardConnsMu.Unlock()
	return maps.Clone(rawTCPForwardConns)
}

// RemoveRawTCPForwardConn removes a RawTCPForwardConn by ID
func RemoveRawTCPForwardConn(id uuid.UUID) {
	rawTCPForwardConnsMu.Lock()
	defer rawTCPForwardConnsMu.Unlock()
	delete(rawTCPForwardConns, id)
}

// NewRawTCPForwardConn creates a new raw TCP forwarding connection.
// network labels the underlying transport ("skynet" or "dmsg") so
// the listing surfaces it; empty defaults to "skynet" for callers
// that don't pass it. Each accepted local connection gets its own remote
// conn: firstConn (optional, already dialed) serves the first one and dial
// serves the rest, since one remote stream carries one TCP session.
func NewRawTCPForwardConn(log *logging.Logger, network string, firstConn net.Conn, dial RawTCPForwardDialFunc, remotePort, localPort int) (*RawTCPForwardConn, error) {
	listener, err := net.Listen("tcp", fmt.Sprintf(":%v", localPort))
	if err != nil {
		return nil, fmt.Errorf("failed to listen on port %v: %w", localPort, err)
	}

	if network == "" {
		network = "skynet"
	}
	fwd := &RawTCPForwardConn{
		ID:         uuid.New(),
		Network:    network,
		LocalPort:  localPort,
		RemotePort: remotePort,
		dial:       dial,
		listener:   listener,
		firstConn:  firstConn,
		openConns:  make(map[net.Conn]struct{}),
		closeChan:  make(chan struct{}),
		log:        log,
	}
	AddRawTCPForwarding(fwd)
	return fwd, nil
}

// Serve starts accepting local connections and forwarding them to the remote skywire connection
func (f *RawTCPForwardConn) Serve() {
	f.log.Debugf("Raw TCP forwarding: listening on port %v -> remote:%v", f.LocalPort, f.RemotePort)

	go func() {
		for {
			localConn, err := f.listener.Accept()
			if err != nil {
				select {
				case <-f.closeChan:
					return
				default:
				}
				if errors.Is(err, net.ErrClosed) {
					return
				}
				f.log.WithError(err).Warn("Failed to accept local connection, continuing")
				select {
				case <-f.closeChan:
					return
				case <-time.After(200 * time.Millisecond): // too many open files lasts a while
				}
				continue
			}

			f.log.Debugf("Accepted local connection from %s", localConn.RemoteAddr())
			go f.handleLocalConn(localConn)
		}
	}()
}

// remoteConnOpen hands out the pre-dialed first conn once, then dials a fresh
// conn per call. The conn is tracked so Close can tear it down.
func (f *RawTCPForwardConn) remoteConnOpen() (net.Conn, error) {
	f.mu.Lock()
	conn := f.firstConn
	f.firstConn = nil
	f.mu.Unlock()

	if conn == nil {
		if f.dial == nil {
			return nil, errors.New("raw TCP forward has no remote dialer")
		}
		var err error
		if conn, err = f.dial(); err != nil {
			return nil, err
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	select {
	case <-f.closeChan:
		_ = conn.Close() //nolint:errcheck
		return nil, net.ErrClosed
	default:
	}
	f.openConns[conn] = struct{}{}
	return conn, nil
}

func (f *RawTCPForwardConn) remoteConnClose(conn net.Conn) {
	f.mu.Lock()
	delete(f.openConns, conn)
	f.mu.Unlock()
	_ = conn.Close() //nolint:errcheck
}

func (f *RawTCPForwardConn) handleLocalConn(localConn net.Conn) {
	defer localConn.Close() //nolint:errcheck

	remoteConn, err := f.remoteConnOpen()
	if err != nil {
		f.log.WithError(err).Warn("Raw TCP forwarding: remote dial failed; dropping local connection")
		return
	}
	defer f.remoteConnClose(remoteConn)

	done := make(chan net.Conn, 2)
	pipe := func(dst, src net.Conn, name string) {
		_, err := io.Copy(dst, src)
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
			f.log.WithError(err).Debug(name + " copy ended")
		}
		done <- dst
	}
	go pipe(remoteConn, localConn, "local->remote")
	go pipe(localConn, remoteConn, "remote->local")

	// Half-close the side that got EOF so its buffered bytes still drain, then
	// wait for the other direction before both conns close.
	rawTCPForwardCloseWrite(<-done)
	<-done
	f.log.Debug("Local connection forwarding completed")
}

func rawTCPForwardCloseWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok && cw.CloseWrite() == nil {
		return
	}
	_ = c.Close() //nolint:errcheck
}

// Close closes the listener, the unused first conn and every open remote conn.
func (f *RawTCPForwardConn) Close() (err error) {
	f.closeOnce.Do(func() {
		f.mu.Lock()
		close(f.closeChan)
		conns := make([]net.Conn, 0, len(f.openConns)+1)
		if f.firstConn != nil {
			conns = append(conns, f.firstConn)
			f.firstConn = nil
		}
		for c := range f.openConns {
			conns = append(conns, c)
		}
		f.mu.Unlock()

		if f.listener != nil {
			if e := f.listener.Close(); e != nil {
				err = e
			}
		}
		for _, c := range conns {
			_ = c.Close() //nolint:errcheck
		}
		RemoveRawTCPForwardConn(f.ID)
	})
	return err
}
