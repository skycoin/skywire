//go:build !(tinygo && js)

// Package network pkg/transport/network/ws_native.go c2-net-transport
//
// Native WS carrier, dialing with coder/websocket and accepting through an HTTP server
// exposed as a net.Listener.
package network

import (
	"context"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// resolveWSURLViaAR returns ws://host:port/ from the peer's stcpr AR record, as WS shares
// that port. ok is false without a client or record.
func (c *wsClient) resolveWSURLViaAR(ctx context.Context, rPK cipher.PubKey) (string, bool) {
	ar, _ := c.ar.(addrresolver.APIClient)
	if ar == nil {
		return "", false
	}
	vd, err := ar.Resolve(ctx, string(types.STCPR), rPK)
	if err != nil {
		return "", false
	}
	// The port may be separate in VisorData.Port, and omitting it would dial 80 or 443.
	addr := canonicalAddr(vd.RemoteAddr, vd.Port)
	if addr == "" {
		return "", false
	}
	return "ws://" + addr + "/", true
}

// wsDial opens a direct WebSocket to url and adapts it to a net.Conn.
func wsDial(ctx context.Context, url string) (net.Conn, error) {
	c, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		return nil, err
	}
	// Background context: the per-read/write deadlines are managed by the
	// transport layer over the returned net.Conn, not this lifetime ctx.
	return websocket.NetConn(context.Background(), c, websocket.MessageBinary), nil
}

// Start implements Client: serve incoming WS transports.
func (c *wsClient) Start() error {
	if c.connListener != nil {
		return ErrAlreadyListening
	}
	go c.serve()
	return nil
}

func (c *wsClient) serve() {
	var lis *wsListener
	if c.sharedListener != nil {
		// Unified transport port: run the WS HTTP server over the shared listener's
		// HTTP virtual listener instead of binding our own.
		lis = newWSListenerOver(c.sharedListener, c.dmsgWS)
	} else {
		var err error
		lis, err = newWSListener(c.listenAddr)
		if err != nil {
			c.log.Errorf("Failed to start WS listener on %q: %v", c.listenAddr, err)
			return
		}
	}
	c.mu.Lock()
	c.wsLis = lis
	c.mu.Unlock()
	c.acceptTransports(lis)
}

// ServeHTTP takes WS transport handshakes from a foreign server, such as the hypervisor UI at
// /tp/ws. Requests wait for the listener.
func (c *wsClient) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	select {
	case <-c.listenStarted:
	case <-c.done:
		http.Error(w, "ws transport client closed", http.StatusServiceUnavailable)
		return
	case <-r.Context().Done():
		return
	}
	c.mu.RLock()
	lis, _ := c.wsLis.(*wsListener)
	c.mu.RUnlock()
	if lis == nil {
		http.Error(w, "ws transport listener not running", http.StatusServiceUnavailable)
		return
	}
	lis.accept(w, r, true)
}

// wsListener fronts a WebSocket HTTP server as a net.Listener: each upgraded
// WebSocket connection is delivered as a net.Conn from Accept().
type wsListener struct {
	addr   net.Addr
	conns  chan net.Conn
	done   chan struct{}
	srv    *http.Server
	once   sync.Once
	dmsgWS *atomic.Value
	// dmsgWS answers the dmsg-over-WebSocket path. The dmsg server comes up later, so it is read
	// at request time.
}

func newWSListener(addr string) (*wsListener, error) {
	tcpLis, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	return newWSListenerOver(tcpLis, nil), nil
}

// newWSListenerOver runs the WebSocket HTTP server over an already bound TCP listener.
func newWSListenerOver(tcpLis net.Listener, dmsgWS *atomic.Value) *wsListener {
	l := &wsListener{
		addr:   tcpLis.Addr(),
		conns:  make(chan net.Conn),
		done:   make(chan struct{}),
		dmsgWS: dmsgWS,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", l.handle)
	// Always register /dmsg and resolve at request time. Without a dmsg server it answers 404.
	mux.HandleFunc("/dmsg", func(w http.ResponseWriter, r *http.Request) {
		if l.dmsgWS == nil {
			http.NotFound(w, r)
			return
		}
		if h, ok := l.dmsgWS.Load().(http.Handler); ok && h != nil {
			h.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	})
	l.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go l.srv.Serve(tcpLis) //nolint:errcheck
	return l
}

func (l *wsListener) handle(w http.ResponseWriter, r *http.Request) { l.accept(w, r, false) }

// accept upgrades r to a WebSocket and delivers it from Accept. attached marks
// a conn that came through a hypervisor's /tp/ws.
func (l *wsListener) accept(w http.ResponseWriter, r *http.Request, attached bool) {
	// InsecureSkipVerify disables the origin check, which would 403 browser visors. Noise
	// authenticates peers and there is no cookie to protect.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	conn := websocket.NetConn(context.Background(), ws, websocket.MessageBinary)
	if attached {
		conn = attachedConn{conn}
	}
	select {
	case l.conns <- conn:
	case <-l.done:
		_ = conn.Close() //nolint:errcheck
	}
}

// Accept implements net.Listener.
func (l *wsListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

// Close implements net.Listener.
func (l *wsListener) Close() error {
	l.once.Do(func() {
		close(l.done)
		_ = l.srv.Close() //nolint:errcheck
	})
	return nil
}

// Addr implements net.Listener.
func (l *wsListener) Addr() net.Addr { return l.addr }
