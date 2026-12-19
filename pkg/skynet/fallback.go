// Package skynet pkg/skynet/fallback.go c2-app-skynet
//
// The --transport choice of a skynet forward: skynet routes, dmsg, or auto,
// which tries skynet and falls back to dmsg for a connection when no skynet
// route comes up in time. The dmsg path reaches the server's dmsg listener for
// the same port, which `skynet srv` registers with the same whitelist.
package skynet

import (
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
)

// The --transport values of a skynet forward.
const (
	TransportAuto   = "auto"
	TransportSkynet = "skynet"
	TransportDmsg   = "dmsg"
)

// ParseTransport checks a --transport value. Empty means auto.
func ParseTransport(s string) (string, error) {
	switch s {
	case "", TransportAuto:
		return TransportAuto, nil
	case TransportSkynet, TransportDmsg:
		return s, nil
	}
	return "", fmt.Errorf("--transport %q: want auto, skynet or dmsg", s)
}

// DefaultSkynetWait is how long auto waits for a skynet route before it sends
// a connection over dmsg. A warm route answers in milliseconds and a cold
// direct route in a second or two, so five seconds is a route that is not
// coming.
const DefaultSkynetWait = 5 * time.Second

// DefaultSkynetBackoff is how long auto sends connections straight over dmsg
// after skynet failed, so each one does not wait DefaultSkynetWait again.
const DefaultSkynetBackoff = time.Minute

// PortConn is a remote conn that already reaches the forwarded port, as a dmsg
// dial to the server's dmsg listener does, so Client sends no skynet handshake.
type PortConn struct {
	net.Conn
}

// CloseWrite half-closes the conn when it can, else closes it.
func (p PortConn) CloseWrite() error {
	if cw, ok := p.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return p.Conn.Close()
}

// FallbackDial dials over skynet and, when no skynet route is built within
// Wait, over dmsg. A skynet dial that finishes after Wait is closed, but it
// leaves its route group warm for the next connection.
type FallbackDial struct {
	Skynet  DialRemoteFunc
	Dmsg    DialRemoteFunc
	Wait    time.Duration
	Backoff time.Duration
	Log     logging.FieldLogger

	mu         sync.Mutex
	skynetDown time.Time // skynet is skipped until then
}

type dialResult struct {
	conn net.Conn
	err  error
}

// Dial returns a conn to the remote port and the network that carries it.
func (f *FallbackDial) Dial() (net.Conn, string, error) {
	f.mu.Lock()
	down := time.Now().Before(f.skynetDown)
	f.mu.Unlock()
	reason := "skynet failed within the last " + f.Backoff.String()
	if !down {
		ch := make(chan dialResult, 1)
		go func() {
			c, err := f.Skynet()
			ch <- dialResult{c, err}
		}()
		timer := time.NewTimer(f.Wait)
		defer timer.Stop()
		select {
		case r := <-ch:
			if r.err == nil {
				f.setSkynetDown(false)
				return r.conn, TransportSkynet, nil
			}
			reason = "skynet dial failed: " + r.err.Error()
			f.setSkynetDown(true)
		case <-timer.C:
			reason = "no skynet route within " + f.Wait.String()
			f.setSkynetDown(true)
			go func() {
				if r := <-ch; r.err == nil {
					_ = r.conn.Close() //nolint:errcheck
					f.setSkynetDown(false)
				}
			}()
		}
	}
	f.Log.Infof("Using dmsg for this connection: %s", reason)
	c, err := f.Dmsg()
	if err != nil {
		return nil, "", fmt.Errorf("%s, and dmsg failed: %w", reason, err)
	}
	return PortConn{c}, TransportDmsg, nil
}

func (f *FallbackDial) setSkynetDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if down {
		f.skynetDown = time.Now().Add(f.Backoff)
	} else {
		f.skynetDown = time.Time{}
	}
}
