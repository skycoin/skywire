// Package visor pkg/visor/hypervisor_ws.go c3-vis-core
// /ws replays API requests through the hypervisor's own router as JSON text frames. Go
// clients must call SetReadLimit, since some responses exceed 32 KiB.
package visor

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	tptypes "github.com/skycoin/skywire/pkg/transport/types"

	"github.com/coder/websocket"
)

const (
	// wsReadLimit caps one request envelope, to bound the read buffer.
	wsReadLimit = 1 << 20

	// wsMaxInFlight bounds replayed requests per connection, so the UI can fan out without
	// one socket taking every handler goroutine.
	wsMaxInFlight = 8

	// wsMaxSubs bounds the subscriptions one connection may hold. The fleet
	// resources page holds one per visor; this only stops a runaway client.
	wsMaxSubs = 128

	// wsSubDefaultEvery is how often a subscription re-runs its GET when the
	// client names no interval.
	wsSubDefaultEvery = 5 * time.Second
)

// The range a subscription's interval is clamped to. Variables so a test can
// shorten them.
var (
	wsSubMinEvery = time.Second
	wsSubMaxEvery = time.Minute
)

// muxRef boxes the finished router so it can go through an atomic.Value, which
// panics on inconsistent concrete types.
type muxRef struct{ h http.Handler }

// wsRequest is one client→server frame.
type wsRequest struct {
	Type    string            `json:"type"`
	ID      uint64            `json:"id"`
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Body    *string           `json:"body,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	// EveryMs is a "sub" frame's interval between re-runs, in milliseconds.
	EveryMs int64 `json:"every_ms,omitempty"`
}

// wsResponse is one server→client frame.
type wsResponse struct {
	Type    string            `json:"type"`
	ID      uint64            `json:"id"`
	Status  int               `json:"status"`
	Body    string            `json:"body"`
	Headers map[string]string `json:"headers,omitempty"`
}

// wsAllowedMethods is an allowlist of the methods the UI uses, since this endpoint can
// reach every /api route.
var wsAllowedMethods = map[string]bool{
	http.MethodGet:    true,
	http.MethodPost:   true,
	http.MethodPut:    true,
	http.MethodDelete: true,
}

// wsStrippedHeaders are never taken from the frame. Credentials come from the
// authenticated connection, and framing headers make no sense on replay.
var wsStrippedHeaders = map[string]bool{
	"cookie":                   true,
	"authorization":            true,
	"connection":               true,
	"upgrade":                  true,
	"host":                     true,
	"content-length":           true,
	"transfer-encoding":        true,
	"sec-websocket-key":        true,
	"sec-websocket-version":    true,
	"sec-websocket-protocol":   true,
	"sec-websocket-extensions": true,
}

// wsAllowedPath keeps the transport pointed at the API and nothing else.
// Without it a frame could name /ws and recurse, or walk out of /api entirely.
func wsAllowedPath(p string) bool {
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	if strings.Contains(p, "..") {
		return false
	}
	return p == "/api" || strings.HasPrefix(p, "/api/")
}

// wsRecorder is a minimal ResponseWriter. httptest is avoided because its init registers
// a flag.
type wsRecorder struct {
	hdr  http.Header
	buf  strings.Builder
	code int
}

func (w *wsRecorder) Header() http.Header {
	if w.hdr == nil {
		w.hdr = http.Header{}
	}
	return w.hdr
}

func (w *wsRecorder) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return w.buf.Write(b)
}

func (w *wsRecorder) WriteHeader(c int) {
	if w.code == 0 {
		w.code = c
	}
}

func (w *wsRecorder) status() int {
	if w.code == 0 {
		return http.StatusOK
	}
	return w.code
}

// getAPIWebSocket serves /ws.
func (hv *Hypervisor) getAPIWebSocket() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// nil options make Accept require Origin to match Host. WebSockets ignore CORS, so never
		// skip the check, or any page could drive the whole API with the user's cookies.
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			hv.logger.WithError(err).Debug("ws: upgrade rejected")
			return
		}
		defer func() { _ = c.CloseNow() }() //nolint:errcheck
		c.SetReadLimit(wsReadLimit)

		// Own cancelation: r.Context() ends when the handler returns, but the
		// in-flight goroutines below have to be unwound explicitly first.
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()

		var (
			wmu  sync.Mutex
			wg   sync.WaitGroup
			subs = make(map[uint64]context.CancelFunc)
		)
		sem := make(chan struct{}, wsMaxInFlight)

	readLoop:
		for {
			typ, data, rerr := c.Read(ctx)
			if rerr != nil {
				break
			}
			if typ != websocket.MessageText {
				continue
			}

			var req wsRequest
			if jerr := json.Unmarshal(data, &req); jerr != nil {
				hv.writeWS(ctx, c, &wmu, wsResponse{
					Type: "res", Status: http.StatusBadRequest, Body: "malformed envelope",
				})
				continue
			}

			switch req.Type {
			case "sub":
				if stop, ok := subs[req.ID]; ok {
					stop()
				}
				if len(subs) >= wsMaxSubs {
					hv.writeWS(ctx, c, &wmu, wsResponse{
						Type: "event", ID: req.ID, Status: http.StatusTooManyRequests, Body: "too many subscriptions",
					})
					continue
				}
				subCtx, stop := context.WithCancel(ctx)
				subs[req.ID] = stop
				wg.Add(1)
				go func(req wsRequest) {
					defer wg.Done()
					hv.runWSSub(subCtx, c, &wmu, sem, r, req)
				}(req)
				continue
			case "unsub":
				if stop, ok := subs[req.ID]; ok {
					stop()
					delete(subs, req.ID)
				}
				continue
			}

			// Labeled, since a bare break would only leave the select and keep reading frames.
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				break readLoop
			}
			wg.Add(1)
			go func(req wsRequest) {
				defer wg.Done()
				defer func() { <-sem }()
				hv.writeWS(ctx, c, &wmu, hv.serveWSRequest(ctx, r, req))
			}(req)
		}

		cancel()
		wg.Wait()
	}
}

// runWSSub replays the GET every interval and sends an event only on change, since visors
// do not announce changes.
func (hv *Hypervisor) runWSSub(ctx context.Context, c *websocket.Conn, wmu *sync.Mutex, sem chan struct{}, up *http.Request, req wsRequest) {
	every := wsSubDefaultEvery
	if req.EveryMs > 0 {
		every = time.Duration(req.EveryMs) * time.Millisecond
	}
	every = min(max(every, wsSubMinEvery), wsSubMaxEvery)
	req.Method = http.MethodGet

	var last [sha256.Size]byte
	sent := false
	for {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		res := hv.serveWSRequest(ctx, up, req)
		<-sem
		if ctx.Err() != nil {
			return
		}
		sum := sha256.Sum256([]byte(strconv.Itoa(res.Status) + "\n" + res.Body))
		if !sent || sum != last {
			res.Type = "event"
			hv.writeWS(ctx, c, wmu, res)
			last, sent = sum, true
		}
		// A rejected path or method never becomes valid, so stop after saying so.
		if res.Status == http.StatusForbidden || res.Status == http.StatusMethodNotAllowed {
			return
		}
		select {
		case <-time.After(every):
		case <-ctx.Done():
			return
		}
	}
}

// writeWS serializes one frame onto the connection. A websocket connection
// tolerates exactly one concurrent writer.
func (hv *Hypervisor) writeWS(ctx context.Context, c *websocket.Conn, mu *sync.Mutex, resp wsResponse) {
	if resp.Type == "" {
		resp.Type = "res"
	}
	b, err := json.Marshal(resp)
	if err != nil {
		hv.logger.WithError(err).Warn("ws: marshaling response")
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if err := c.Write(ctx, websocket.MessageText, b); err != nil {
		hv.logger.WithError(err).Debug("ws: write failed")
	}
}

// serveWSRequest replays one frame through the hypervisor's own router.
func (hv *Hypervisor) serveWSRequest(ctx context.Context, up *http.Request, req wsRequest) (res wsResponse) {
	res = wsResponse{Type: "res", ID: req.ID}
	// This runs outside the HTTP server, which would catch an aborted handler.
	defer func() {
		if recover() != nil {
			res = wsResponse{Type: "res", ID: req.ID, Status: http.StatusInternalServerError, Body: "the request failed"}
		}
	}()

	if !wsAllowedMethods[strings.ToUpper(req.Method)] {
		res.Status, res.Body = http.StatusMethodNotAllowed, "method not allowed on this transport"
		return res
	}
	if !wsAllowedPath(req.Path) {
		res.Status, res.Body = http.StatusForbidden, "path must be under /api"
		return res
	}

	ref, ok := hv.wsMux.Load().(muxRef)
	if !ok || ref.h == nil {
		res.Status, res.Body = http.StatusServiceUnavailable, "router not ready"
		return res
	}

	var body io.Reader = http.NoBody
	if req.Body != nil {
		body = strings.NewReader(*req.Body)
	}
	sub, err := http.NewRequestWithContext(ctx, strings.ToUpper(req.Method), req.Path, body)
	if err != nil {
		res.Status, res.Body = http.StatusBadRequest, "bad request line"
		return res
	}

	for k, v := range req.Headers {
		if wsStrippedHeaders[strings.ToLower(k)] {
			continue
		}
		sub.Header.Set(k, v)
	}
	// Credentials come from the authenticated connection, never from the frame.
	if ck := up.Header.Get("Cookie"); ck != "" {
		sub.Header.Set("Cookie", ck)
	}
	sub.Host = up.Host
	sub.RemoteAddr = up.RemoteAddr
	if req.Body != nil && sub.Header.Get("Content-Type") == "" {
		sub.Header.Set("Content-Type", "application/json")
	}

	rec := &wsRecorder{}
	ref.h.ServeHTTP(rec, sub)

	res.Status = rec.status()
	res.Body = rec.buf.String()
	if len(rec.hdr) > 0 {
		res.Headers = make(map[string]string, len(rec.hdr))
		for k := range rec.hdr {
			res.Headers[k] = rec.hdr.Get(k)
		}
	}
	return res
}

// getTransportWS hands GET /tp/ws to the visor's WS transport client, for the served
// desk's same-origin transport.
func (hv *Hypervisor) getTransportWS() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if hv.visor == nil || hv.visor.tpM == nil {
			http.Error(w, "no visor behind this hypervisor", http.StatusServiceUnavailable)
			return
		}
		h, ok := hv.visor.tpM.HTTPAcceptor(tptypes.WS)
		if !ok {
			http.Error(w, "ws transport not available on this visor", http.StatusServiceUnavailable)
			return
		}
		h.ServeHTTP(w, r)
	}
}
