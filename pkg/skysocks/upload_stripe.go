// Package skysocks pkg/skysocks/upload_stripe.go c4-app-proxy — striped, resumable uploads.
//
// Striped uploads as offset-addressed PUT chunks that survive a lost tunnel, only for
// origins advertising X-Chunked-Upload. Partial bodies to others would corrupt data.
package skysocks

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/0magnet/yamux"
)

// Upload tunables. Defaults ship; they are vars so a test can shrink them.
var (
	// uploadStripeMinBytes is the smallest body worth addressing in chunks. Below
	// it the per-chunk ack round trips cost more than the striping wins.
	uploadStripeMinBytes int64 = 4 << 20
	// uploadChunkBytes is the ceiling on one chunk and buffer. planUploadChunk picks the size
	// from the object's length and never exceeds it.
	uploadChunkBytes int64 = 4 << 20
	// uploadMemBytes bounds live chunk buffers whatever the body size. A slot frees only when
	// its chunk is durable, as the bytes are the re-send (#4252).
	uploadMemBytes int64 = 32 << 20
	// uploadConcurrency is chunks per tunnel. Holding it to the router's per-leg send window
	// (2 x 4 MiB) was too conservative, as queued writers fill the leg.
	uploadConcurrency = 4
	// uploadReplayMaxBytes caps the body remembered for a generic POST, so it can be re-sent
	// whole if its tunnel dies before the origin responds.
	uploadReplayMaxBytes int64 = 8 << 20
)

const (
	// uploadProbeTTL is how long an opt-in answer is trusted, so a sink restarted without the
	// feature soon stops being striped to.
	uploadProbeTTL = 5 * time.Minute
	// uploadAckTimeout bounds the wait for a chunk's ack once its body is out.
	uploadAckTimeout = 60 * time.Second
	// uploadIdleTimeout is the rolling per-write window of a chunk body. A slow tunnel
	// completes and a stalled one fails within one window.
	uploadIdleTimeout = 30 * time.Second
	// uploadEarlyTries bounds the 425s (chunk beyond the sink's reorder window) one chunk may
	// wait out, only to stop a pathological loop.
	uploadEarlyTries = 20
	// uploadEarlyWaitMax caps the Retry-After a 425 may impose.
	uploadEarlyWaitMax = 5 * time.Second
	// uploadBusyBackoff and uploadBusyTries govern a 503. All sink sessions are taken, which
	// no other tunnel fixes, so this case waits.
	uploadBusyBackoff = time.Second
	uploadBusyTries   = 3
	// uploadCutTries is re-sends of a chunk refused as short, meaning the body was cut on the
	// way. A second short chunk fails the object with the sink's reason.
	uploadCutTries = 1
	// uploadReplayTries is how many times a generic POST may be replayed after
	// the tunnel under it died with no response committed.
	uploadReplayTries = 2
	// uploadDurableWait is how long an acked chunk may sit outside the sink's prefix before
	// it is assumed evicted. A 2xx is a receipt, and X-Upload-Received is durability.
	uploadDurableWait = 5 * time.Second
	// uploadResendPasses bounds how many times one chunk may be sent again
	// because the sink's prefix never reached it.
	uploadResendPasses = 3
	// uploadAckBodyLimit caps the ack body read (it is a small JSON object).
	uploadAckBodyLimit = 64 << 10
)

// uploadHeld and uploadHeldPeak count live chunk buffer bytes across the process, so a
// test can assert the peak stays within uploadMemBytes.
var (
	uploadHeld     atomic.Int64
	uploadHeldPeak atomic.Int64
)

func chargeUpload(n int64) {
	h := uploadHeld.Add(n)
	for {
		p := uploadHeldPeak.Load()
		if h <= p || uploadHeldPeak.CompareAndSwap(p, h) {
			return
		}
	}
}

func releaseUpload(n int64) { uploadHeld.Add(-n) }

// uploadCandidate is a classified POST/PUT on the split path: the request, the
// verbatim head to replay, and which of the two treatments it qualifies for.
type uploadCandidate struct {
	req    *http.Request
	head   []byte
	host   string // origin host, no port
	total  int64  // Content-Length
	stripe bool   // big enough to stripe, if the origin opts in
	replay bool   // small enough to buffer and replay whole
	window int64  // the sink's advertised reorder window (0 = it did not say)
}

// classifyUpload returns nil unless the upload has a known length and no Content-Range,
// which re-addressing would corrupt.
func classifyUpload(r *http.Request, head []byte, host string) *uploadCandidate {
	if r == nil || (r.Method != http.MethodPost && r.Method != http.MethodPut) {
		return nil
	}
	if r.ProtoMajor != 1 || r.ProtoMinor != 1 {
		return nil
	}
	if r.Header.Get("Upgrade") != "" || r.Header.Get("Content-Range") != "" {
		return nil
	}
	if len(r.TransferEncoding) > 0 || r.ContentLength <= 0 {
		return nil
	}
	u := &uploadCandidate{
		req:    r,
		head:   head,
		host:   host,
		total:  r.ContentLength,
		stripe: r.ContentLength >= setUploadStripeMinBytes(),
		replay: r.ContentLength <= setUploadReplayMaxBytes(),
	}
	if !u.stripe && !u.replay {
		return nil
	}
	return u
}

// uploadProbeCache remembers per origin whether it takes chunked uploads, for
// uploadProbeTTL. It is per client.
type uploadProbeCache struct {
	mu sync.Mutex
	m  map[string]uploadProbeEntry
}

// uploadProbeEntry is one origin's answer, with its reorder window (X-Upload-Window, 0 if
// unsaid).
type uploadProbeEntry struct {
	ok     bool
	window int64
	at     time.Time
}

func (p *uploadProbeCache) get(key string) (uploadProbeEntry, bool) {
	if p == nil {
		return uploadProbeEntry{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.m[key]
	if !ok || time.Since(e.at) > setUploadProbeTTL() {
		return uploadProbeEntry{}, false
	}
	return e, true
}

func (p *uploadProbeCache) put(key string, e uploadProbeEntry) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.m == nil {
		p.m = make(map[string]uploadProbeEntry)
	}
	maps.DeleteFunc(p.m, func(_ string, old uploadProbeEntry) bool { return time.Since(old.at) > setUploadProbeTTL() })
	e.at = time.Now()
	p.m[key] = e
}

// originKey names the origin an opt-in answer belongs to.
func (c *Client) originKey(host string) string {
	return net.JoinHostPort(host, strconv.Itoa(c.rangePlainPort()))
}

// startUploadProbe asks, or answers from cache, whether the origin takes chunked uploads.
// It uses its own exit stream, so stream0 stays pristine for the fallback splice.
func (c *Client) startUploadProbe(u *uploadCandidate) <-chan uploadProbeEntry {
	res := make(chan uploadProbeEntry, 1)
	key := c.originKey(u.host)
	if e, cached := c.rs.uploadProbes.get(key); cached {
		res <- e
		return res
	}
	go func() {
		e, answered := c.probeChunkedUpload(u)
		if answered {
			c.rs.uploadProbes.put(key, e)
		}
		res <- e
	}()
	return res
}

// uploadProbeResult waits for a probe answer, bounded by the same window a range
// probe gets. A probe that has not answered by then is a no.
func (c *Client) uploadProbeResult(res <-chan uploadProbeEntry) uploadProbeEntry {
	select {
	case e := <-res:
		return e
	case <-time.After(rsProbeTimeout):
		return uploadProbeEntry{}
	}
}

// probeChunkedUpload asks the origin with a HEAD whether it takes chunks, and how
// many it holds. answered is false when a tunnel failed, which says nothing.
func (c *Client) probeChunkedUpload(u *uploadCandidate) (e uploadProbeEntry, answered bool) {
	sess, st, err := c.openChunkStream()
	if err != nil {
		return e, false
	}
	defer st.Close() //nolint:errcheck,gosec
	g := c.guardTunnel(sess, st)
	defer g.stop()

	_ = st.SetDeadline(time.Now().Add(rsProbeTimeout)) //nolint:errcheck
	if err := c.exitConnectPipelined(st, u.host, c.rangePlainPort(), buildUploadHead(u.req, http.MethodHead, u.req.URL.RequestURI(), 0, "")); err != nil {
		return e, !errors.Is(g.err(err), errSessionClosed)
	}
	resp, err := http.ReadResponse(bufio.NewReader(st), &http.Request{Method: http.MethodHead})
	if err != nil {
		return e, !errors.Is(g.err(err), errSessionClosed)
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode/100 != 2 {
		return e, true
	}
	e.ok = strings.Contains(strings.ToLower(resp.Header.Get("X-Chunked-Upload")), "bytes")
	if w, err := strconv.ParseInt(resp.Header.Get("X-Upload-Window"), 10, 64); err == nil && w > 0 {
		e.window = w
	}
	return e, true
}

// buildUploadHead rebuilds the request head for one chunk with its Content-Range and
// length. A zero length and empty range make the HEAD probe.
func buildUploadHead(req *http.Request, method, uri string, length int64, contentRange string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s HTTP/1.1\r\n", method, uri)
	fmt.Fprintf(&b, "Host: %s\r\n", req.Host)
	for k, vs := range req.Header {
		switch textproto.CanonicalMIMEHeaderKey(k) {
		case "Host", "Content-Length", "Content-Range", "Transfer-Encoding", "Expect",
			"Connection", "Proxy-Connection", "Keep-Alive", "Range", "If-Range":
			continue
		}
		for _, v := range vs {
			fmt.Fprintf(&b, "%s: %s\r\n", k, v)
		}
	}
	if contentRange != "" {
		fmt.Fprintf(&b, "Content-Range: %s\r\n", contentRange)
		fmt.Fprintf(&b, "Content-Length: %d\r\n", length)
	}
	b.WriteString("Connection: close\r\n\r\n")
	return []byte(b.String())
}

// newUploadID names one upload session at the sink. Opaque and unguessable, so
// two clients — or two uploads of the same object — never share one.
func newUploadID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}

// uploadStripe drives one striped upload, sending each chunk as its own PUT and relaying
// the completing ack as the browser's response.
type uploadStripe struct {
	c    *Client
	u    *uploadCandidate
	id   string
	body io.Reader
	// chunk is this object's chunk size, snapshotted by run so no mid-upload knob or tunnel
	// change moves a boundary the sink has addressed.
	chunk int64
	// planned holds the chunk size so slots(), headroom() and the send loop use the same one.
	// It is zero until first read.
	planned atomic.Int64
	// pl is the object's spread ledger: which tunnel each chunk goes on, and
	// what each tunnel has carried of this body. Set by run.
	pl *spreadPlanner
	// burst assigns chunks to tunnels for an object whose chunks are all admitted before any
	// reports back, and is nil otherwise.
	burst *uploadBurst

	mu       sync.Mutex
	cond     *sync.Cond
	inflight int
	sending  int       // chunks actually going out, so a waiter knows if anything can still advance
	acked    int64     // the sink's durable contiguous prefix, the highest seen
	ackedAt  time.Time // when it last advanced
	err      error
	final    []byte
	// evicted holds chunk starts the sink named (X-Upload-Evicted), re-sent at once. The
	// uploadDurableWait backstop covers only a lost notice.
	evicted map[int64]bool
}

func newUploadStripe(c *Client, u *uploadCandidate, body io.Reader) *uploadStripe {
	s := &uploadStripe{c: c, u: u, id: newUploadID(), body: body, ackedAt: time.Now(), evicted: map[int64]bool{}}
	s.cond = sync.NewCond(&s.mu)
	return s
}

// serveStripedUpload answers the browser with the sink's completion response. The browser's
// exit stream is unused, so the caller closes it first.
func (c *Client) serveStripedUpload(conn net.Conn, u *uploadCandidate) {
	defer conn.Close() //nolint:errcheck,gosec

	// Answer Expect: 100-continue ourselves. The browser waits for it, and no chunk PUT sends
	// Expect.
	if strings.Contains(strings.ToLower(u.req.Header.Get("Expect")), "100-continue") {
		if _, err := io.WriteString(conn, "HTTP/1.1 100 Continue\r\n\r\n"); err != nil {
			return
		}
	}

	s := newUploadStripe(c, u, conn)
	final, err := s.run()
	if err != nil {
		// Put the same error in the app log, X-Upload-Error header and 502 body, so a failed bench
		// row shows it without the log.
		why := fmt.Errorf("striped upload %s: %d bytes failed with %d acked: %w", u.host, u.total, s.received(), err)
		if c.appCl != nil {
			c.appCl.Log().Warnf("%v", why)
		}
		writeBadGateway(conn, why)
		return
	}
	if c.appCl != nil {
		c.appCl.Log().Debugf("striped upload: %s %d bytes in %d chunks of %d bytes completed",
			u.host, u.total, numChunks(u.total, s.chunk), s.chunk)
	}
	c.logSpread("striped upload", u.host, u.total, s.pl)
	_, _ = conn.Write(final) //nolint:errcheck
}

// run reads the body into bounded buffers and sends the chunks. It returns the
// serialized response the browser gets — the ack that completed the object.
func (s *uploadStripe) run() ([]byte, error) {
	// The spread ledger uses upload capacity. takeSlot sets how many chunks are out and the
	// planner which tunnel. min_routes goes first so the chunk fits the real width.
	s.pl = s.c.newSpreadPlanner(spreadUp)
	s.pl.ensureRoutes()
	// Plan and snapshot the chunk size once, as the sink addresses chunks by offset and a new
	// size mid-body would break its boundaries.
	t := s.tunables()
	s.chunk = t.chunk
	slots := s.slotsFrom(t)
	mem := make(chan struct{}, slots)
	s.burst = s.planBurst(t, slots)

	var wg sync.WaitGroup
	for start := int64(0); start < s.u.total; start += t.chunk {
		end := start + t.chunk - 1
		if end >= s.u.total {
			end = s.u.total - 1
		}
		mem <- struct{}{} // a buffer may exist only in a free slot
		if s.failure() != nil {
			<-mem
			break
		}
		buf := make([]byte, end-start+1)
		chargeUpload(int64(len(buf)))
		if _, err := io.ReadFull(s.body, buf); err != nil {
			releaseUpload(int64(len(buf)))
			<-mem
			s.fail(fmt.Errorf("read body at %d: %w", start, err))
			break
		}
		s.takeSlot()
		wg.Add(1)
		go func(start, end int64, buf []byte) {
			defer wg.Done()
			// The admission slot frees on the ack, or tunnels idle at wave edges. The memory slot
			// runs until durability, since the bytes are the re-send.
			var once sync.Once
			freeSlot := func() { once.Do(s.dropSlot) }
			err := s.sendChunk(start, end, buf, freeSlot)
			freeSlot()
			releaseUpload(int64(len(buf)))
			<-mem
			if err != nil {
				s.fail(err)
			}
		}(start, end, buf)
	}
	wg.Wait()

	if err := s.failure(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	final := s.final
	s.mu.Unlock()
	if final != nil {
		return final, nil
	}
	// Every chunk is durable but the completing ack was lost, so get the hash from the status
	// probe.
	return s.fetchFinal()
}

// slots is the chunk buffer limit, the smaller of our ceiling and the sink's window, less
// headroom for re-sends, or the sink evicts acked chunks. One tunables snapshot.
func (s *uploadStripe) slots() int { return s.slotsFrom(s.tunables()) }

func (s *uploadStripe) slotsFrom(t uploadTunables) int {
	n := t.mem / t.chunk
	if w := s.u.window; w > 0 {
		if sinkMax := w/t.chunk - int64(s.headroomFrom(t)); sinkMax < n {
			n = sinkMax
		}
	}
	if n < 1 {
		n = 1
	}
	return int(n)
}

// headroom is chunks left free in the sink's window for re-sends, one tunnel's worth but
// at most half, so an old 16 MiB sink keeps more than one live buffer.
func (s *uploadStripe) headroom() int { return s.headroomFrom(s.tunables()) }

func (s *uploadStripe) headroomFrom(t uploadTunables) int {
	n := t.perTunnel()
	if w := s.u.window; w > 0 {
		if half := int(w / t.chunk / 2); half >= 1 && n > half {
			n = half
		}
	}
	return n
}

// perTunnel is chunks per tunnel, upload.concurrency or the bandwidth-delay depth, counted
// in this object's chunk size. Callers read it once per admission.
func (s *uploadStripe) perTunnel() int {
	t := s.tunables()
	if s.c == nil {
		return t.perTunnel()
	}
	chunk := s.chunk
	if chunk <= 0 {
		chunk = t.chunk
	}
	return s.c.tunnelDepth(chunk, true, t.perTunnel())
}

// tunables reads the upload knobs coherently, with the chunk planned from the object under
// upload.chunk_bytes and then held. An unknown total reads the knob live.
func (s *uploadStripe) tunables() uploadTunables {
	t := uploadSnapshot()
	if s.u == nil || s.u.total <= 0 {
		return t
	}
	if p := s.planned.Load(); p > 0 {
		t.chunk = p
		return t
	}
	p := planUploadChunk(s.u.total, s.activeTunnels(), t.chunk)
	if p < 1 {
		p = t.chunk
	}
	if !s.planned.CompareAndSwap(0, p) {
		p = s.planned.Load()
	}
	t.chunk = p
	return t
}

// uploadBurst maps chunk start offset to tunnel. Each entry is handed out once, and a
// re-send goes to the picker, which then has feedback.
type uploadBurst struct {
	mu sync.Mutex
	by map[int64]*yamux.Session
}

// take hands out the tunnel the plan chose for the chunk at start, or nil when
// the plan has nothing to say about it (or has already said it).
func (b *uploadBurst) take(start int64) *yamux.Session {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.by[start]
	delete(b.by, start)
	return s
}

// planBurst places all chunks when the object has fewer than the slots, so none gets
// feedback first. It is nil otherwise, leaving placement to the picker.
func (s *uploadStripe) planBurst(t uploadTunables, slots int) *uploadBurst {
	if s.c == nil || !setUploadBurstPlan() || s.u == nil || s.u.total <= 0 || t.chunk <= 0 {
		return nil
	}
	live := max(s.c.activeLiveCount(), 1)
	if gate := live * s.perTunnel(); gate < slots {
		slots = gate
	}
	n := numChunks(s.u.total, t.chunk)
	if n < 2 || n > int64(slots) {
		return nil
	}
	sessions, caps, priors := s.c.spreadCandidates(spreadUp)
	if len(sessions) < 2 {
		return nil
	}
	// An unmeasured tunnel with a prior is weighed by it. One with neither stays 0 and gets
	// medianMeasured in spreadBurst.
	for i := range caps {
		if caps[i] <= 0 && i < len(priors) {
			caps[i] = priors[i]
		}
	}
	lanes := spreadBurst(caps, int(n))
	if len(lanes) != int(n) {
		return nil
	}
	b := &uploadBurst{by: make(map[int64]*yamux.Session, n)}
	for i, lane := range lanes {
		if lane >= 0 && lane < len(sessions) {
			b.by[int64(i)*t.chunk] = sessions[lane]
		}
	}
	return b
}

// activeTunnels is how many tunnels can carry a chunk right now; 1 for a stripe
// built without a client, which is what a unit test hands the arithmetic.
func (s *uploadStripe) activeTunnels() int {
	if s.c == nil {
		return 1
	}
	return s.c.activeTunnels()
}

// takeSlot blocks until in-flight chunks are below what the tunnels carry, rereading each
// wait so a lost tunnel narrows the upload.
func (s *uploadStripe) takeSlot() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		live := max(s.c.activeLiveCount(), 1)
		if s.inflight < live*s.perTunnel() {
			s.inflight++
			return
		}
		s.cond.Wait()
	}
}

func (s *uploadStripe) dropSlot() {
	s.mu.Lock()
	s.inflight--
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (s *uploadStripe) fail(err error) {
	s.mu.Lock()
	if s.err == nil {
		s.err = err
	}
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (s *uploadStripe) failure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

func (s *uploadStripe) received() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.acked
}

// note records an ack: the durable prefix the sink reports, and the completion
// response if this is the one that finished the object.
func (s *uploadStripe) note(ack chunkAck) {
	s.mu.Lock()
	if ack.received > s.acked {
		s.acked, s.ackedAt = ack.received, time.Now()
	}
	if ack.final != nil && s.final == nil {
		s.final, s.ackedAt = ack.final, time.Now()
	}
	for _, off := range ack.evicted {
		if off > s.acked {
			if s.evicted == nil {
				s.evicted = map[int64]bool{}
			}
			s.evicted[off] = true
		}
	}
	s.cond.Broadcast()
	s.mu.Unlock()
}

// clearEviction forgets any notice for a chunk that is about to go out again, so
// only a drop of THIS copy sends it a third time.
func (s *uploadStripe) clearEviction(start int64) {
	s.mu.Lock()
	delete(s.evicted, start)
	s.mu.Unlock()
}

// awaitDurable waits for the sink's contiguous prefix to cover a chunk that has
// already been acked. It returns false when the chunk has to go again.
func (s *uploadStripe) awaitDurable(start, end int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		if s.err != nil || s.final != nil || s.acked > end {
			return true
		}
		// The sink NAMED this chunk as dropped. No waiting: put it back now.
		if s.evicted[start] {
			delete(s.evicted, start)
			return false
		}
		// The prefix passed our offset without our bytes, so the sink evicted them. Only we can
		// re-send, and waiting would deadlock every later chunk.
		if s.acked >= start {
			return false
		}
		// Backstop: nothing is going out any more and the prefix has stopped, so
		// no chunk below us is coming to move it.
		if s.sending == 0 && time.Since(s.ackedAt) > setUploadDurableWait() {
			return false
		}
		s.mu.Unlock()
		time.Sleep(50 * time.Millisecond)
		s.mu.Lock()
	}
}

// chunkAck is what one PUT came back with.
type chunkAck struct {
	status     int
	received   int64         // X-Upload-Received: the sink's durable contiguous prefix
	nextOffset int64         // X-Next-Offset on a 425: where the sink's frontier is
	retryAfter time.Duration // Retry-After
	evicted    []int64       // X-Upload-Evicted: chunk starts the sink dropped from its window
	final      []byte        // the serialized response, when it carries the object's hash
	// reason is the refusal's first line, kept only for a status that fails the object, to
	// tell apart the sink's several 400s.
	reason string
}

// errChunkAbandoned marks a stream this client closed under the body. The deferred guard
// turns it into errTunnelSnubbed or errSessionClosed, which retry at once.
var errChunkAbandoned = errors.New("skysocks: the chunk's stream was taken from under its body")

// sendChunk returns only when the sink has the chunk in its durable prefix, as a 2xx can
// be evicted. onAck frees the admission slot early, and a re-send does not retake it.
func (s *uploadStripe) sendChunk(start, end int64, buf []byte, onAck func()) error {
	for pass := 1; ; pass++ {
		s.clearEviction(start)
		s.mu.Lock()
		s.sending++
		s.mu.Unlock()
		err := s.deliverChunk(start, end, buf)
		s.mu.Lock()
		s.sending--
		s.mu.Unlock()
		if err != nil {
			return err
		}
		onAck()
		if s.awaitDurable(start, end) {
			return nil
		}
		if pass >= setUploadResendPasses() {
			return fmt.Errorf("chunk %d-%d: acked %d time(s) but the sink's prefix never reached it (%d/%d)",
				start, end, pass, s.received(), s.u.total)
		}
		if s.c != nil && s.c.appCl != nil {
			s.c.appCl.Log().Debugf("striped upload: chunk %d-%d was acked but dropped from the sink's window — sending it again", start, end)
		}
	}
}

// deliverChunk retries one chunk until it gets a 2xx. A dead tunnel retries free, a 425
// waits for the reorder window and a 503 backs off.
func (s *uploadStripe) deliverChunk(start, end int64, buf []byte) error {
	var (
		free     int
		busy     int
		early    int
		cut      int
		deadline = time.Now().Add(rsChunkRetryBudget)
		backoff  = rsChunkRetryBackoff
	)
	for attempt := 1; ; attempt++ {
		if err := s.failure(); err != nil {
			return nil // another chunk already failed the upload; do not pile on
		}
		ack, err := s.putChunk(start, end, buf)
		switch {
		case err == nil && ack.status/100 == 2:
			s.note(ack)
			return nil
		case err == nil && ack.status == http.StatusTooEarly:
			if early++; early > setUploadEarlyTries() {
				return fmt.Errorf("chunk %d-%d: sink held it off %d times (frontier %d)", start, end, early-1, ack.nextOffset)
			}
			s.note(ack)
			time.Sleep(uploadRetryWait(ack.retryAfter))
			attempt--

			continue
		case err == nil && ack.status == http.StatusServiceUnavailable:
			if busy++; busy >= setUploadBusyTries() {
				return fmt.Errorf("chunk %d-%d: sink out of upload sessions after %d tries", start, end, busy)
			}
			time.Sleep(setUploadBusyBackoff())
			attempt--

			continue
		case err == nil && ack.status == http.StatusBadRequest && cut < setUploadCutTries():
			// A short chunk means the body was cut on the way, not a verdict, so send it again. It is
			// bounded, since a real 400 would otherwise loop.
			cut++
			attempt--

			continue
		case err == nil:
			return fmt.Errorf("chunk %d-%d: sink answered %d%s", start, end, ack.status, ackReason(ack))
		}
		// The tunnel died under the chunk: re-send at once on another one. Nothing
		// to wait for (the next pick skips the dead tunnel) and nothing to charge.
		if freeRetry(err) && free < rsFreeRetries {
			free++
			attempt--

			continue
		}
		if attempt >= rsChunkRetries && time.Now().After(deadline) {
			return fmt.Errorf("chunk %d-%d: %w", start, end, err)
		}
		time.Sleep(backoff)
		if backoff < rsChunkRetryBackoffMax {
			if backoff *= 2; backoff > rsChunkRetryBackoffMax {
				backoff = rsChunkRetryBackoffMax
			}
		}
	}
}

// uploadRetryWait bounds a sink-supplied Retry-After.
func uploadRetryWait(d time.Duration) time.Duration {
	if d <= 0 {
		return setUploadBusyBackoff()
	}
	if d > setUploadEarlyWaitMax() {
		return setUploadEarlyWaitMax()
	}
	return d
}

// putChunk makes one attempt, writing greeting, CONNECT and PUT head together and reading
// replies while the body goes out.
func (s *uploadStripe) putChunk(start, end int64, buf []byte) (ack chunkAck, err error) {
	size := end - start + 1
	sess, st, err := s.c.openChunkStreamFor(
		chunkPlacement{pl: s.pl, prefer: s.burst.take(start)}, size, pickSibling)
	if err != nil {
		return ack, err
	}
	// A chunk is durable only on its 2xx, so any other end must not be charged to the object.
	defer func() {
		if err != nil || ack.status/100 != 2 {
			s.pl.settle(sess, size, 0)
		}
	}()
	defer st.Close() //nolint:errcheck,gosec
	// A dying tunnel fails the PUT at once with errSessionClosed, unblocking writes too.
	// The chunk is booked as work, so a tunnel that acks nothing is snubbed.
	g := s.c.guardChunkTunnel(sess, st)
	defer func() { err = g.err(err) }()
	// The ack wait re-arms its deadline; after a snub it must stay in the past.
	ackDeadline := g.deadliner(st, nil)
	// An abort can surface as a timeout, write error or refusal, all our doing, so name it
	// abandoned for g.err above to classify. Runs before it.
	defer func() {
		if err != nil && g.abandoned() {
			ack, err = chunkAck{}, errChunkAbandoned
		}
	}()

	_ = st.SetDeadline(time.Now().Add(rsProbeTimeout)) //nolint:errcheck
	head := buildUploadHead(s.u.req, http.MethodPut, s.chunkURI(), int64(len(buf)),
		fmt.Sprintf("bytes %d-%d/%d", start, end, s.u.total))
	if err := s.c.exitWriteConnect(st, s.u.host, s.c.rangePlainPort(), head); err != nil {
		return ack, err
	}

	// Read answers while the body goes out. It saves idle RTTs, and a 425 comes without
	// draining the body. Completed writes and acks stamp the snub meter.
	m := s.c.meterOf(sess)
	werr := make(chan error, 1)
	wait := &uploadAckWait{st: ackDeadline}
	go func() {
		e := writeChunkBody(meteredWrite{Conn: st, m: m}, buf, setUploadIdleTimeout())
		werr <- e
		wait.bodyDone(e)
	}()

	// A handshake that fails is an ordinary failed attempt: end the writer, join
	// it, and let deliverChunk decide (a dead tunnel is a free retry elsewhere).
	if err := readSocks5Handshake(st); err != nil {
		endBodyWriter(st, werr)
		return ack, err
	}
	wait.connected()

	resp, rerr := http.ReadResponse(bufio.NewReader(st), &http.Request{Method: http.MethodPut})
	if rerr != nil {
		// A write that failed first is the better explanation of the read that
		// failed after it — and it is the one that carries the tunnel's death.
		select {
		case e := <-werr:
			if e != nil {
				return ack, e
			}
		default:
			endBodyWriter(st, werr)
		}
		return ack, rerr
	}
	defer resp.Body.Close() //nolint:errcheck
	body, err := io.ReadAll(io.LimitReader(resp.Body, uploadAckBodyLimit))
	if err != nil {
		endBodyWriter(st, werr)
		return ack, err
	}
	ack = readChunkAck(resp, body)
	m.noteUploadAck(time.Now())
	if ack.status/100 == 2 {
		// A 2xx means the sink read the whole chunk, so the writer is done; an
		// error from it now would mean the ack is not to be trusted.
		if e := <-werr; e != nil {
			return chunkAck{}, e
		}
		return ack, nil
	}
	// The answer came without draining the body, so end and join the writer, or it writes into
	// a stream about to close and outlives the attempt.
	endBodyWriter(st, werr)
	// A refusal we caused by taking the stream is not a verdict, since yamux still serves it.
	// Mark the attempt abandoned so the chunk is re-issued free.
	if ack.status/100 != 2 && g.abandoned() {
		return chunkAck{}, errChunkAbandoned
	}
	return ack, nil
}

// ackReason renders a refusal's own words for the error that carries it, or
// nothing when the sink said nothing quotable.
func ackReason(ack chunkAck) string {
	if ack.reason == "" {
		return ""
	}
	return " (" + ack.reason + ")"
}

// endBodyWriter closes the stream to unpark the body goroutine and joins it. Its error is
// expected, and the sink's status is the verdict.
func endBodyWriter(st net.Conn, werr <-chan error) {
	_ = st.Close() //nolint:errcheck,gosec
	<-werr         //nolint:errcheck
}

// chunkURI is the browser's own request-URI with the session id and object size
// added, so an origin serving several endpoints still gets the right one.
func (s *uploadStripe) chunkURI() string {
	u := *s.u.req.URL
	q := u.Query()
	q.Set("id", s.id)
	q.Set("bytes", strconv.FormatInt(s.u.total, 10))
	u.RawQuery = q.Encode()
	return u.RequestURI()
}

// readChunkAck reads the sink's per-chunk bookkeeping off a response.
func readChunkAck(resp *http.Response, body []byte) chunkAck {
	ack := chunkAck{status: resp.StatusCode}
	if v, err := strconv.ParseInt(resp.Header.Get("X-Upload-Received"), 10, 64); err == nil {
		ack.received = v
	}
	if v, err := strconv.ParseInt(resp.Header.Get("X-Next-Offset"), 10, 64); err == nil {
		ack.nextOffset = v
	}
	if v, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); err == nil && v > 0 {
		ack.retryAfter = time.Duration(v) * time.Second
	}
	// A sink naming dropped chunks saves the uploadDurableWait guess. Without the header the
	// backstop still covers it.
	for f := range strings.SplitSeq(resp.Header.Get("X-Upload-Evicted"), ",") {
		if v, err := strconv.ParseInt(strings.TrimSpace(f), 10, 64); err == nil && v >= 0 {
			ack.evicted = append(ack.evicted, v)
		}
	}
	// The ack that carries the whole object's hash is the one the browser sees.
	if resp.StatusCode/100 == 2 && resp.Header.Get("X-Sha256") != "" {
		ack.final = serializeResponse(resp, body)
	}
	if resp.StatusCode/100 != 2 {
		ack.reason = refusalReason(body)
	}
	return ack
}

// refusalReason is the first line of a refusal body, capped — the sink answers
// http.Error, so that line IS the reason ("short chunk: unexpected EOF").
func refusalReason(body []byte) string {
	const max = 120
	line := strings.TrimSpace(string(body))
	if i := strings.IndexAny(line, "\r\n"); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	if len([]rune(line)) > max {
		line = string([]rune(line)[:max])
	}
	return line
}

// fetchFinal asks the sink for the object's completion record, for the case
// where the completing chunk's ack was lost with its tunnel.
func (s *uploadStripe) fetchFinal() ([]byte, error) {
	sess, st, err := s.c.openChunkStream()
	if err != nil {
		return nil, err
	}
	defer st.Close() //nolint:errcheck,gosec
	g := s.c.guardTunnel(sess, st)
	defer g.stop()

	_ = st.SetDeadline(time.Now().Add(rsProbeTimeout)) //nolint:errcheck
	u := *s.u.req.URL
	q := u.Query()
	q.Set("id", s.id)
	u.RawQuery = q.Encode()
	if err := s.c.exitConnectPipelined(st, s.u.host, s.c.rangePlainPort(), buildUploadHead(s.u.req, http.MethodGet, u.RequestURI(), 0, "")); err != nil {
		return nil, err
	}
	resp, err := http.ReadResponse(bufio.NewReader(st), &http.Request{Method: http.MethodGet})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck
	body, err := io.ReadAll(io.LimitReader(resp.Body, uploadAckBodyLimit))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 || resp.Header.Get("X-Sha256") == "" {
		return nil, fmt.Errorf("upload status: %d with no completion record", resp.StatusCode)
	}
	return serializeResponse(resp, body), nil
}

// serializeResponse renders an origin response with its status and headers verbatim except
// framing ones, and the body's own length.
func serializeResponse(resp *http.Response, body []byte) []byte {
	var b strings.Builder
	status := resp.Status
	if status == "" {
		status = strconv.Itoa(resp.StatusCode)
	}
	fmt.Fprintf(&b, "HTTP/1.1 %s\r\n", status)
	for k, vs := range resp.Header {
		switch textproto.CanonicalMIMEHeaderKey(k) {
		case "Content-Length", "Connection", "Keep-Alive", "Transfer-Encoding":
			continue
		}
		for _, v := range vs {
			fmt.Fprintf(&b, "%s: %s\r\n", k, v)
		}
	}
	fmt.Fprintf(&b, "Content-Length: %d\r\n", len(body))
	b.WriteString("Connection: close\r\n\r\n")
	return append([]byte(b.String()), body...)
}

// uploadAckWait gives the ack its time from the moment the body is out. Until then
// the body's own idle limit ends an attempt that does not move.
type uploadAckWait struct {
	st   readDeadliner
	mu   sync.Mutex
	done bool
}

func (w *uploadAckWait) connected() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.done {
		_ = w.st.SetReadDeadline(time.Time{}) //nolint:errcheck
	}
}

func (w *uploadAckWait) bodyDone(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.done = true
	until := time.Now()
	if err == nil {
		until = until.Add(setUploadAckTimeout())
	}
	_ = w.st.SetReadDeadline(until) //nolint:errcheck
}

// writeChunkBody writes in slices under a rolling deadline, as one deadline over 4 MiB
// would fail every slow tunnel.
func writeChunkBody(st net.Conn, buf []byte, idle time.Duration) error {
	const slice = 256 << 10
	for off := 0; off < len(buf); {
		end := min(off+slice, len(buf))
		_ = st.SetWriteDeadline(time.Now().Add(idle)) //nolint:errcheck
		n, err := st.Write(buf[off:end])
		off += n
		if err != nil {
			return err
		}
	}
	_ = st.SetWriteDeadline(time.Time{}) //nolint:errcheck
	return nil
}

// --- the generic POST: replay, not resume ---------------------------------

// spliceReplayable splices a small upload and re-sends it if the tunnel dies before any
// final response. A replay can double-apply a POST, so it is bounded.
func (c *Client) spliceReplayable(conn, stream net.Conn, u *uploadCandidate) {
	defer conn.Close() //nolint:errcheck,gosec

	body := new(bytes.Buffer)
	sess := sessionOf(stream)
	interim := false
	for attempt := 0; ; attempt++ {
		committed, sawInterim, err := c.relayUploadOnce(conn, sess, stream, u, body, attempt > 0, interim)
		interim = interim || sawInterim
		stream.Close() //nolint:errcheck,gosec
		if err == nil || committed || attempt >= setUploadReplayTries() {
			return
		}
		// Only a dead TUNNEL earns a replay, and only with the whole body in hand.
		if !errors.Is(err, errSessionClosed) || int64(body.Len()) < u.total {
			return
		}
		var st net.Conn
		if sess, st, err = c.openChunkStream(); err != nil {
			return
		}
		if err := c.exitConnectPipelined(st, u.host, c.rangePlainPort(), u.head); err != nil {
			st.Close() //nolint:errcheck,gosec
			return
		}
		if c.appCl != nil {
			c.appCl.Log().Warnf("upload replay: the tunnel died with no response from %s — re-sending %d bytes (attempt %d)", u.host, u.total, attempt+2)
		}
		stream = st
	}
}

// relayUploadOnce runs one replayable attempt. It returns whether a final response was
// committed (no more replays) and whether a 1xx was sent.
func (c *Client) relayUploadOnce(conn net.Conn, sess *yamux.Session, stream net.Conn, u *uploadCandidate, body *bytes.Buffer, replay, interimSent bool) (committed, sawInterim bool, err error) {
	if sess != nil {
		g := c.guardTunnel(sess, stream)
		defer func() { err = g.err(err) }()
	}
	if !replay {
		if _, werr := stream.Write(u.head); werr != nil {
			return false, false, werr
		}
	}

	// The body goes up on its own goroutine and keeps filling the buffer even after the exit
	// stream dies, since a replay needs the whole body.
	up := make(chan struct{})
	go func() {
		defer close(up)
		dead := false
		if replay && body.Len() > 0 {
			if _, werr := stream.Write(body.Bytes()); werr != nil {
				dead = true
			}
		}
		buf := make([]byte, 64<<10)
		for int64(body.Len()) < u.total {
			room := min(u.total-int64(body.Len()), int64(len(buf)))
			_ = conn.SetReadDeadline(time.Now().Add(setUploadIdleTimeout())) //nolint:errcheck
			n, rerr := conn.Read(buf[:room])
			if n > 0 {
				body.Write(buf[:n]) //nolint:errcheck // bytes.Buffer never errors
				if !dead {
					if _, werr := stream.Write(buf[:n]); werr != nil {
						dead = true
					}
				}
			}
			if rerr != nil {
				return
			}
		}
	}()
	// The upstream copy must be finished before the caller may look at the buffer
	// to decide on a replay, and it cannot outlive this attempt.
	defer func() {
		if committed {
			return // the caller closes both ends; the copier ends with them
		}
		stream.Close() //nolint:errcheck,gosec
		<-up
		_ = conn.SetReadDeadline(time.Time{}) //nolint:errcheck
	}()

	br := bufio.NewReader(stream)
	for {
		line, rerr := br.ReadString('\n')
		if rerr != nil {
			return false, sawInterim, rerr
		}
		code := statusCode(line)
		if code >= 100 && code < 200 {
			// Interim: it commits nothing, so a tunnel death after it is still
			// replayable. Forward the first one only — the browser asked once.
			sawInterim = true
			forward := !interimSent
			if forward {
				_, _ = io.WriteString(conn, line) //nolint:errcheck
			}
			for {
				l, e := br.ReadString('\n')
				if e != nil {
					return false, sawInterim, e
				}
				if forward {
					_, _ = io.WriteString(conn, l) //nolint:errcheck
				}
				if strings.TrimRight(l, "\r\n") == "" {
					break
				}
			}
			interimSent = true

			continue
		}
		// A final status line: the origin has committed, so this attempt is the
		// answer whatever happens next.
		if _, werr := io.WriteString(conn, line); werr != nil {
			return true, sawInterim, werr
		}
		if n := br.Buffered(); n > 0 {
			held, _ := br.Peek(n) //nolint:errcheck // exactly what is buffered
			if _, werr := conn.Write(held); werr != nil {
				return true, sawInterim, werr
			}
		}
		// The browser may use the connection for its next request.
		c.spliceFrom(&uploadFollowUp{sent: up, conn: conn}, conn, stream)
		return true, sawInterim, nil
	}
}

// uploadFollowUp reads what the browser sends after an upload. The body has its own
// reader until sent is closed.
type uploadFollowUp struct {
	sent <-chan struct{}
	conn net.Conn
	next bool
}

func (u *uploadFollowUp) Read(p []byte) (int, error) {
	if !u.next {
		<-u.sent
		_ = u.conn.SetReadDeadline(time.Time{}) //nolint:errcheck
		u.next = true
	}
	return u.conn.Read(p)
}

// sessionOf finds the yamux session under the metering wrappers, or nil for an in-memory
// test pipe, which means no replay.
func sessionOf(stream net.Conn) *yamux.Session {
	for i := 0; i < 8 && stream != nil; i++ {
		if sr, ok := stream.(interface{ Session() *yamux.Session }); ok {
			return sr.Session()
		}
		un, ok := stream.(interface{ Unwrap() net.Conn })
		if !ok {
			return nil
		}
		stream = un.Unwrap()
	}
	return nil
}

// meteredWrite stamps the tunnel's ack clock on body writes. A completed write means the
// peer's receive window advanced.
type meteredWrite struct {
	net.Conn
	m *tunnelMeter
}

func (w meteredWrite) Write(p []byte) (int, error) {
	n, err := w.Conn.Write(p)
	if n > 0 && w.m != nil {
		w.m.noteUploadAck(time.Now())
	}
	return n, err
}
