// Package visor pkg/visor/forward_conns.go c3-vis-core
package visor

import (
	"io"
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
)

// forwardConns holds the open connections of each forwarded port, so that one
// ends when its key loses access. The zero value is ready to use.
type forwardConns struct {
	mu    sync.Mutex
	ports map[int]map[*forwardConn]struct{}
}

type forwardConn struct {
	pk   cipher.PubKey // null if unknown
	conn io.Closer
}

// opened records a connection of pk and returns what drops it.
func (f *forwardConns) opened(port int, pk cipher.PubKey, conn io.Closer) (closed func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ports == nil {
		f.ports = make(map[int]map[*forwardConn]struct{})
	}
	if f.ports[port] == nil {
		f.ports[port] = make(map[*forwardConn]struct{})
	}
	c := &forwardConn{pk: pk, conn: conn}
	f.ports[port][c] = struct{}{}
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		delete(f.ports[port], c)
		if len(f.ports[port]) == 0 {
			delete(f.ports, port)
		}
	}
}

// closeRefused closes the connections to port whose key allowed refuses.
func (f *forwardConns) closeRefused(port int, allowed func(cipher.PubKey) bool) {
	f.mu.Lock()
	var refused []io.Closer
	for c := range f.ports[port] {
		if !allowed(c.pk) {
			refused = append(refused, c.conn)
		}
	}
	f.mu.Unlock()
	for _, conn := range refused {
		_ = conn.Close() //nolint:errcheck
	}
}
