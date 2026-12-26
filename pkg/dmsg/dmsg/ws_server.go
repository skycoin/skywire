// Package dmsg pkg/dmsg/dmsg/ws_server.go c1-net-dmsg
//
// ServeWS is tagged !tinygo as net/http is broken on TinyGo js. The client dial stays in
// ws.go.
package dmsg

import (
	"context"
	"net"
	"net/http"
	"time"

	"github.com/coder/websocket"
)

// wsPath is the WebSocket path, part of Server.AddressWS, so a proxy can route only it.
const wsPath = "/dmsg"

// ServeWS serves WebSocket on plaintext lis (a proxy terminates TLS) and advertises the URL.
// It blocks until error or close.
func (s *Server) ServeWS(lis net.Listener, advertisedWSURL string) error {
	s.setAdvertisedWSAddr(advertisedWSURL)

	mux := http.NewServeMux()
	mux.HandleFunc(wsPath, s.handleWS)
	httpSrv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	// Tear the HTTP server down when the dmsg server closes so ServeWS returns.
	go func() {
		<-s.done
		_ = httpSrv.Close() //nolint:errcheck
	}()

	s.log.WithField("addr_ws", advertisedWSURL).Info("Serving dmsg over WebSocket.")
	err := httpSrv.Serve(lis)
	if isClosed(s.done) {
		return nil
	}
	return err
}

// handleWS serves an upgraded WebSocket as a normal session and keeps the handler alive
// until it closes.
func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// Skip the origin check, since Noise authenticates the peer and WASM clients run on any
		// origin.
		InsecureSkipVerify: true,
	})
	if err != nil {
		s.log.WithError(err).Debug("dmsg-ws: websocket upgrade failed")
		return
	}
	// Use binary frames, and context.Background so the conn is not canceled with the request.
	conn := websocket.NetConn(context.Background(), c, websocket.MessageBinary)
	defer conn.Close() //nolint:errcheck,gosec

	if s.SessionCount() >= s.maxSessions {
		s.log.WithField("max_sessions", s.maxSessions).
			Debug("dmsg-ws: max sessions reached, still accepting for delegated listeners.")
	}
	s.handleSession(conn)
}

// WSHandler returns the handler and records AddressWS without listening, for a folded server
// sharing the visor's port.
func (s *Server) WSHandler(advertisedWSURL string) http.Handler {
	s.setAdvertisedWSAddr(advertisedWSURL)
	s.log.WithField("addr_ws", advertisedWSURL).Info("Serving dmsg over WebSocket on the shared transport port.")
	return http.HandlerFunc(s.handleWS)
}
