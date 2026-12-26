// Package dmsghttp pkg/dmsg/dmsghttp/http_transport.go c1-net-dmsg
package dmsghttp

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/0magnet/yamux"

	"github.com/skycoin/skywire/pkg/cipher"
	dmsg "github.com/skycoin/skywire/pkg/dmsg/dmsg"
)

const (
	defaultHTTPPort = uint16(80)

	// poolMaxIdlePerHost bounds the idle dmsg streams kept per destination.
	poolMaxIdlePerHost = 4

	// poolIdleTimeout stays below dmsg.StreamIdleTimeout, so we evict before the read deadline
	// tears the stream down.
	poolIdleTimeout = 90 * time.Second
)

// idleEvictDelay is how long after a stream is parked in the pool an unattended
// eviction fires (see evictIdle). poolIdleTimeout by default; tests shorten it.
var idleEvictDelay = poolIdleTimeout

// HTTPTransport is an http.RoundTripper that pools idle dmsg streams to skip handshakes, as
// dmsg deadlines upset net/http.Transport. It is not a skywire Transport.
type HTTPTransport struct {
	dmsgC *dmsg.Client
	// selfPK and selfDial: see SetSelfDialer.
	selfPK   cipher.PubKey
	selfDial func(port uint16) (net.Conn, error)

	mu       sync.Mutex
	idle     map[dmsg.Addr][]*pooledStream
	closed   bool
	tracking map[*pooledStream]struct{}
}

// pooledStream wraps a dmsg.Stream with the timestamp it became idle.
type pooledStream struct {
	s         net.Conn
	br        *bufio.Reader
	host      dmsg.Addr
	idleAt    time.Time
	closeOnce sync.Once
}

// MakeHTTPTransport returns a pointer because copies would split the stream pool. ctx is
// unused and kept for API compatibility.
func MakeHTTPTransport(_ context.Context, dmsgC *dmsg.Client) *HTTPTransport {
	return &HTTPTransport{
		dmsgC:    dmsgC,
		idle:     make(map[dmsg.Addr][]*pooledStream),
		tracking: make(map[*pooledStream]struct{}),
	}
}

// SetSelfDialer makes requests to the owner's own pk use dial, an in-process connection,
// instead of dmsg. A visor hosting a deployment service needs this.
func (t *HTTPTransport) SetSelfDialer(pk cipher.PubKey, dial func(port uint16) (net.Conn, error)) {
	t.mu.Lock()
	t.selfPK = pk
	t.selfDial = dial
	t.mu.Unlock()
}

// RoundTrip reuses an idle stream or dials a new one. The stream returns to the pool once the
// body is read and closed, and is discarded on any I/O error.
func (t *HTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Tag the context so dmsgfirst does not re-enter this transport for discovery, which would
	// recurse until the stack overflows (see recursion_guard.go).
	req = req.WithContext(WithRecursionGuard(req.Context()))
	if req.URL.Scheme == "dmsg" {
		req = req.Clone(req.Context())
		req.URL.Scheme = "http"
	}

	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	var hostAddr dmsg.Addr
	if err := hostAddr.Set(host); err != nil {
		return nil, fmt.Errorf("invalid host address: %w", err)
	}
	if hostAddr.Port == 0 {
		hostAddr.Port = defaultHTTPPort
	}

	// Mirror net/http's transparent gzip, or services reply uncompressed. Decide once here, so a
	// retry does not see our header and skip decompression.
	requestedGzip := false
	if req.Header.Get("Accept-Encoding") == "" &&
		req.Header.Get("Range") == "" &&
		req.Method != http.MethodHead {
		requestedGzip = true
		req.Header.Set("Accept-Encoding", "gzip")
	}

	// One pooled stream, then one fresh dial: the peer may have closed an idle stream.
	// A body that cannot be sent twice goes on a fresh stream at once.
	rewindable := req.Body == nil || req.Body == http.NoBody || req.GetBody != nil
	var ps *pooledStream
	if rewindable {
		ps = t.takeIdle(hostAddr)
	}
	if ps != nil {
		resp, err := t.do(ps, req, requestedGzip)
		if err == nil {
			return resp, nil
		}
		ps.discard()
		t.untrack(ps)
		if !requestRepeatable(req, err) {
			return nil, err
		}
		// The failed write consumed req.Body, so rewind it or the retry sends a wrong length.
		if err := rewindBody(req); err != nil {
			return nil, err
		}
		// fall through to fresh dial
	}

	var stream net.Conn
	var err error
	if t.selfDial != nil && hostAddr.PK == t.selfPK {
		// A request for our own key never leaves the process: dmsg does not
		// loop back, and the handler is right here.
		stream, err = t.selfDial(hostAddr.Port)
	} else {
		stream, err = t.dmsgC.DialStream(req.Context(), hostAddr)
	}
	if err != nil {
		return nil, err
	}
	ps = &pooledStream{s: stream, br: bufio.NewReader(stream), host: hostAddr}
	t.track(ps)
	resp, err := t.do(ps, req, requestedGzip)
	if err != nil {
		ps.discard()
		t.untrack(ps)
		return nil, err
	}
	return resp, nil
}

// requestRepeatable reports whether a request that failed on a pooled stream may be
// sent again. A server that had already closed the stream never saw the request.
func requestRepeatable(req *http.Request, err error) bool {
	if req.Context().Err() != nil {
		return false
	}
	switch req.Method {
	case "", http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace, http.MethodPut, http.MethodDelete:
		return true
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, io.ErrClosedPipe) || errors.Is(err, yamux.ErrStreamClosed) || errors.Is(err, yamux.ErrSessionShutdown)
}

// rewindBody resets req.Body with req.GetBody for a retry. With no GetBody the request is
// unchanged and sends no body.
func rewindBody(req *http.Request) error {
	if req.GetBody == nil {
		return nil
	}
	body, err := req.GetBody()
	if err != nil {
		return err
	}
	req.Body = body
	return nil
}

// do writes req and reads the response. A watcher closes the stream when the request context
// is canceled, since the write and header read are otherwise unbounded (#3168).
func (t *HTTPTransport) do(ps *pooledStream, req *http.Request, requestedGzip bool) (*http.Response, error) {
	ctx := req.Context()
	// The watch lasts until the body is closed, so a body read ends with ctx too.
	unwatch := context.AfterFunc(ctx, func() {
		_ = ps.s.Close() //nolint:errcheck,gosec
	})
	if err := req.Write(ps.s); err != nil {
		unwatch()
		return nil, err
	}
	resp, err := http.ReadResponse(ps.br, req)
	if err != nil {
		unwatch()
		return nil, err
	}
	// We asked for gzip, so decompress and drop the encoding headers. Closing still drains the
	// compressed stream before it returns to the pool.
	if requestedGzip && strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
		resp.Header.Del("Content-Encoding")
		resp.Header.Del("Content-Length")
		resp.ContentLength = -1
		resp.Uncompressed = true
		resp.Body = &gzipReader{body: resp.Body}
	}
	resp.Body = &pooledBody{
		ReadCloser: resp.Body,
		ps:         ps,
		t:          t,
		// HTTP/1.1 servers signal "no keep-alive" via Connection: close;
		// honor it by not returning the stream to the pool.
		keepAlive: !req.Close && !resp.Close && resp.ProtoAtLeast(1, 1),
		unwatch:   unwatch,
	}
	return resp, nil
}

// takeIdle pops an idle stream for host if one exists, evicting any
// that have been idle longer than poolIdleTimeout.
func (t *HTTPTransport) takeIdle(host dmsg.Addr) *pooledStream {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	queue := t.idle[host]
	now := time.Now()
	for len(queue) > 0 {
		ps := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if now.Sub(ps.idleAt) > poolIdleTimeout {
			ps.discard()
			delete(t.tracking, ps)
			continue
		}
		t.idle[host] = queue
		return ps
	}
	delete(t.idle, host)
	return nil
}

// putIdle places a stream back into the idle pool, evicting the
// oldest entry if the per-host capacity is full.
func (t *HTTPTransport) putIdle(ps *pooledStream) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		ps.discard()
		return
	}
	queue := t.idle[ps.host]
	if len(queue) >= poolMaxIdlePerHost {
		// Evict the oldest (front of slice) to make room.
		oldest := queue[0]
		queue = queue[1:]
		oldest.discard()
		delete(t.tracking, oldest)
	}
	ps.idleAt = time.Now()
	idleAt := ps.idleAt
	queue = append(queue, ps)
	t.idle[ps.host] = queue
	t.mu.Unlock()
	time.AfterFunc(idleEvictDelay, func() { t.evictIdle(ps, idleAt) })
}

// evictIdle drops ps if still parked since idleAt. A timer must do this, or a transport with
// no further requests keeps its porter port reserved for the life of the process.
func (t *HTTPTransport) evictIdle(ps *pooledStream, idleAt time.Time) {
	t.mu.Lock()
	queue := t.idle[ps.host]
	found := -1
	for i, q := range queue {
		if q == ps && q.idleAt.Equal(idleAt) {
			found = i
			break
		}
	}
	if found < 0 {
		t.mu.Unlock()
		return
	}
	queue = append(queue[:found], queue[found+1:]...)
	if len(queue) == 0 {
		delete(t.idle, ps.host)
	} else {
		t.idle[ps.host] = queue
	}
	delete(t.tracking, ps)
	t.mu.Unlock()
	ps.discard()
}

// idleLen reports how many streams the pool currently holds. Test hook.
func (t *HTTPTransport) idleLen() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for _, q := range t.idle {
		n += len(q)
	}
	return n
}

func (t *HTTPTransport) track(ps *pooledStream) {
	t.mu.Lock()
	t.tracking[ps] = struct{}{}
	t.mu.Unlock()
}

func (t *HTTPTransport) untrack(ps *pooledStream) {
	t.mu.Lock()
	delete(t.tracking, ps)
	t.mu.Unlock()
}

// CloseIdleConnections closes every idle stream. Requests in flight are not affected.
func (t *HTTPTransport) CloseIdleConnections() {
	t.mu.Lock()
	hosts := t.idle
	t.idle = make(map[dmsg.Addr][]*pooledStream)
	t.mu.Unlock()
	for _, queue := range hosts {
		for _, ps := range queue {
			ps.discard()
			t.untrack(ps)
		}
	}
}

func (ps *pooledStream) discard() {
	ps.closeOnce.Do(func() {
		_ = ps.s.Close() //nolint:errcheck
	})
}

// pooledBody returns the stream to the idle pool on Close when keep-alive applies, and
// otherwise discards it.
type pooledBody struct {
	io.ReadCloser
	ps        *pooledStream
	t         *HTTPTransport
	keepAlive bool
	unwatch   func() bool // false when the request's context has ended the stream

	mu     sync.Mutex
	closed bool
	failed bool
}

// Read forwards to the underlying body. Tracks read errors so a
// later Close knows not to return a half-drained stream to the pool.
func (b *pooledBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		b.mu.Lock()
		b.failed = true
		b.mu.Unlock()
	}
	return n, err
}

// bodyDrainMax is how much of an unread body is worth reading to keep the stream.
const bodyDrainMax = 256 << 10

// Close returns the stream to the pool if keep-alive applies and the body drained without
// error. Otherwise it closes the stream.
func (b *pooledBody) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	failed := b.failed
	b.mu.Unlock()

	// Drain the rest so the next request starts clean. Draining could block, so bound it.
	if !failed {
		drained, drainErr := io.CopyN(io.Discard, b.ReadCloser, bodyDrainMax)
		if drained == bodyDrainMax || !errors.Is(drainErr, io.EOF) {
			failed = true
			b.ps.discard() // or closing the body below would read all of the rest
		}
	}
	if !b.unwatch() {
		failed = true
	}

	closeErr := b.ReadCloser.Close()

	switch {
	case failed, !b.keepAlive, closeErr != nil:
		b.ps.discard()
		b.t.untrack(b.ps)
	default:
		b.t.putIdle(b.ps)
	}
	return closeErr
}

// gzipReader decompresses a body, creating gzip.Reader on first Read. Close closes the
// underlying body, which pooledBody.Close relies on to recycle the stream.
type gzipReader struct {
	body io.ReadCloser
	zr   *gzip.Reader
	zerr error
}

func (gz *gzipReader) Read(p []byte) (int, error) {
	if gz.zr == nil {
		if gz.zerr == nil {
			gz.zr, gz.zerr = gzip.NewReader(gz.body)
		}
		if gz.zerr != nil {
			return 0, gz.zerr
		}
	}
	return gz.zr.Read(p)
}

func (gz *gzipReader) Close() error {
	return gz.body.Close()
}
