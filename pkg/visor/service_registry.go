// Package visor pkg/visor/service_registry.go c3-vis-core
// ServiceRegistry maps ports to conn handlers without a localhost bounce. Registration is
// the access control, so RPC and hypervisor must not register.
package visor

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sync"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/logserver"
)

// ConnHandler serves one conn in its own goroutine and must close it.
type ConnHandler func(conn net.Conn)

// ServiceRegistry is a thread-safe port → handler map. The zero
// value is not usable; call NewServiceRegistry.
type ServiceRegistry struct {
	mu       sync.RWMutex
	handlers map[uint16]registeredService
	// fallback serves a self-dial for a port with no handler, such as a
	// forwarded port. Set once, before any dial.
	fallback func(port uint16) (net.Conn, error)
}

type registeredService struct {
	label   string // human-readable name for logging / CLI
	handler ConnHandler
	hidden  bool // hidden from the /services catalog (still forwarded)
}

// NewServiceRegistry returns a ready-to-use registry.
func NewServiceRegistry() *ServiceRegistry {
	return &ServiceRegistry{
		handlers: make(map[uint16]registeredService),
	}
}

// Register adds a handler for port, replacing any existing one.
func (r *ServiceRegistry) Register(port uint16, label string, handler ConnHandler) {
	r.mu.Lock()
	r.handlers[port] = registeredService{label: label, handler: handler}
	r.mu.Unlock()
}

// RegisterHidden adds a handler that is forwarded but left out of the /services catalog.
func (r *ServiceRegistry) RegisterHidden(port uint16, label string, handler ConnHandler) {
	r.mu.Lock()
	r.handlers[port] = registeredService{label: label, handler: handler, hidden: true}
	r.mu.Unlock()
}

// Unregister removes the handler for port. No-op if not registered.
func (r *ServiceRegistry) Unregister(port uint16) {
	r.mu.Lock()
	delete(r.handlers, port)
	r.mu.Unlock()
}

// Hidden reports whether port holds a handler added with RegisterHidden.
func (r *ServiceRegistry) Hidden(port uint16) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.handlers[port].hidden
}

// Get returns the handler for port, or (nil, false) if unregistered.
func (r *ServiceRegistry) Get(port uint16) (ConnHandler, bool) {
	r.mu.RLock()
	svc, ok := r.handlers[port]
	r.mu.RUnlock()
	if !ok {
		return nil, false
	}
	return svc.handler, true
}

// SelfDial returns a conn to the handler on port over net.Pipe, since dmsg does not loop
// back to self. The caller must close it.
func (r *ServiceRegistry) SelfDial(port uint16) (net.Conn, error) {
	h, ok := r.Get(port)
	if !ok {
		if r.fallback != nil {
			return r.fallback(port)
		}
		return nil, fmt.Errorf("no local service registered on port %d", port)
	}
	clientEnd, serverEnd := net.Pipe()
	go h(serverEnd)
	return clientEnd, nil
}

// SelfDialAs is SelfDial with the server end's RemoteAddr set to remotePK, so the landing
// page sees our own PK as authenticated.
func (r *ServiceRegistry) SelfDialAs(port uint16, remotePK cipher.PubKey) (net.Conn, error) {
	h, ok := r.Get(port)
	if !ok {
		if r.fallback != nil {
			return r.fallback(port)
		}
		return nil, fmt.Errorf("no local service registered on port %d", port)
	}
	clientEnd, serverEnd := net.Pipe()
	go h(&pkAddrConn{Conn: serverEnd, remote: dmsg.Addr{PK: remotePK, Port: port}})
	return clientEnd, nil
}

// pkAddrConn reports "<pk>:<port>" as RemoteAddr, which the landing page reads the PK from.
type pkAddrConn struct {
	net.Conn
	remote net.Addr
}

func (c *pkAddrConn) RemoteAddr() net.Addr { return c.remote }

// Ports returns all registered port numbers, sorted ascending.
func (r *ServiceRegistry) Ports() []uint16 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]uint16, 0, len(r.handlers))
	for p := range r.handlers {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// Services returns a snapshot of all registered (port, label) pairs.
type ServiceInfo struct {
	Port  uint16 `json:"port"`
	Label string `json:"label"`
}

// List returns all registered services as a sorted snapshot.
func (r *ServiceRegistry) List() []ServiceInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ServiceInfo, 0, len(r.handlers))
	for p, svc := range r.handlers {
		out = append(out, ServiceInfo{Port: p, Label: svc.label})
	}
	slices.SortFunc(out, func(a, b ServiceInfo) int {
		return cmp.Compare(a.Port, b.Port)
	})
	return out
}

// ListPublic returns non-hidden services. Satisfies the
// logserver.ServiceLister interface for the /services catalog.
func (r *ServiceRegistry) ListPublic() []logserver.ServiceEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]logserver.ServiceEntry, 0, len(r.handlers))
	for p, svc := range r.handlers {
		if svc.hidden {
			continue
		}
		out = append(out, logserver.ServiceEntry{Port: p, Label: svc.label})
	}
	slices.SortFunc(out, func(a, b logserver.ServiceEntry) int {
		return cmp.Compare(a.Port, b.Port)
	})
	return out
}

// HTTPHandler returns a ConnHandler serving h on one conn, with keep-alive.
func HTTPHandler(h http.Handler, log logging.FieldLogger) ConnHandler {
	return func(conn net.Conn) {
		defer conn.Close()                                                  //nolint:errcheck,gosec
		srv := http.Server{Handler: h, ErrorLog: logging.NewStdLogger(log)} //nolint:gosec
		oc, ok := conn.(overTransportConn)
		overTransport := ok && oc.Conn != nil
		srv.ConnContext = func(ctx context.Context, _ net.Conn) context.Context {
			if !overTransport {
				return logserver.WithTransportName(ctx, transportSelf)
			}
			return logserver.WithTransportName(logserver.WithOverTransport(ctx), "skynet")
		}
		// Serve on a listener that yields conn once; Serve returns when the
		// connection closes.
		_ = srv.Serve(newSingleConnListener(conn)) //nolint:errcheck,gosec
	}
}

// singleConnListener yields one conn and then blocks Accept until it or the listener closes,
// so http.Server.Serve does not wait forever.
type singleConnListener struct {
	conn     net.Conn
	once     sync.Once
	done     chan struct{}
	doneOnce sync.Once
}

func newSingleConnListener(conn net.Conn) *singleConnListener {
	return &singleConnListener{conn: conn, done: make(chan struct{})}
}

// closeNotifyConn closes its listener when the connection is closed.
type closeNotifyConn struct {
	net.Conn
	l *singleConnListener
}

func (c closeNotifyConn) Close() error {
	err := c.Conn.Close()
	_ = c.l.Close() //nolint:errcheck
	return err
}

func (l *singleConnListener) Accept() (net.Conn, error) {
	var conn net.Conn
	l.once.Do(func() { conn = l.conn })
	if conn != nil {
		return closeNotifyConn{Conn: conn, l: l}, nil
	}
	<-l.done
	return nil, fmt.Errorf("listener closed")
}

func (l *singleConnListener) Close() error {
	l.doneOnce.Do(func() { close(l.done) })
	return nil
}

func (l *singleConnListener) Addr() net.Addr {
	if l.conn != nil {
		return l.conn.LocalAddr()
	}
	return nil
}

// transportSelf names the in-process path of the visor's own proxy.
const transportSelf = "self"

// overTransportConn marks a connection the skynet forwarding server took in
// over a skywire transport, so an HTTP handler can tell it from a dmsg one.
type overTransportConn struct{ net.Conn }

// SetSelfDialFallback sets what serves a self-dial for a port with no handler.
func (r *ServiceRegistry) SetSelfDialFallback(f func(port uint16) (net.Conn, error)) {
	r.fallback = f
}
