// Package skysocks pkg/skysocks/rangesplit.go c4-app-proxy — transparent HTTP range-splitting.
//
// Splits plain :80 GETs into concurrent RFC 7233 ranges over separate exit streams. HTTPS
// splitting is off by default as it needs an unconstrained local root (rangesplit_https.go).
package skysocks

import (
	"bufio"
	"bytes"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/0magnet/yamux"

	"github.com/skycoin/skywire/pkg/skynetca"
)

// rangeSplitConfig tunes transparent HTTP range-splitting. Zero value is
// disabled; NewClient fills defaults and enables it.
type rangeSplitConfig struct {
	enabled     bool
	concurrency int   // number of concurrent range streams
	chunkSize   int64 // bytes per range request
	// plainPort is the port split as plaintext HTTP (0 means 80). It is configurable so a
	// bench origin on another port can be split.
	plainPort int

	// HTTPS (:443) range-splitting is off unless the operator opts in — it needs a
	// forge-any-host root the browser is told to trust (see rangesplit_https.go).
	httpsEnabled bool
	minter       skynetca.LeafMinter // mints per-host leaves for browser-side TLS termination
	caCert       *x509.Certificate   // the MITM root, for operator export/import
	originRoots  *x509.CertPool      // origin-side verification roots (nil = system); tests inject here

	// uploadProbes caches which origins advertised X-Chunked-Upload (upload_stripe.go).
	// It is per client, and a nil cache only means every upload probes.
	uploadProbes *uploadProbeCache
}

const (
	defaultRSConcurrency = 8
	defaultRSChunkSize   = 4 << 20 // 4 MiB
	rsChunkRetries       = 3       // minimum per-chunk attempts before the time budget governs
	// rsChunkRetryBudget is how long a failed chunk is retried, long enough to outlast a
	// --tunnels rotation that briefly drops every tunnel.
	rsChunkRetryBudget = 15 * time.Second
	// rsChunkIdleTimeout is the rolling per-read deadline for a chunk body. It is idle based,
	// so a slow chunk may take minutes and still complete.
	rsChunkIdleTimeout     = 15 * time.Second
	rsChunkRetryBackoff    = 100 * time.Millisecond
	rsChunkRetryBackoffMax = 2 * time.Second
	rsHeadLimit            = 64 << 10
	rsProbeTimeout         = 20 * time.Second
	rsClassifyTimeout      = 5 * time.Second  // range.classify_timeout default: wait for the first request bytes
	rsHeadReadTimeout      = 10 * time.Second // finish reading the header block
	// rsFreeRetries bounds the free retries a tunnel's death may give a chunk
	// (see retryWithBudget), which only stops a pathological churn loop.
	rsFreeRetries = 8
)

// errSessionClosed marks an attempt whose tunnel died, which says nothing about the chunk.
// retryWithBudget refetches at once without backoff and without charging the budget.
var errSessionClosed = errors.New("skysocks: tunnel closed under the fetch")

// errTunnelSnubbed marks an attempt aborted because its tunnel was snubbed (tunnel_snub.go).
// It refetches at once free of charge, but the tunnel is alive and is not retired.
var errTunnelSnubbed = errors.New("skysocks: tunnel snubbed under the fetch")

// freeRetry reports whether the client itself moved the chunk off its tunnel (death or
// snub). Such attempts refetch at once on another tunnel and are not charged.
func freeRetry(err error) bool {
	return errors.Is(err, errSessionClosed) || errors.Is(err, errTunnelSnubbed)
}

func defaultRangeSplitConfig() rangeSplitConfig {
	return rangeSplitConfig{
		enabled:      true,
		concurrency:  defaultRSConcurrency,
		chunkSize:    defaultRSChunkSize,
		uploadProbes: &uploadProbeCache{},
	}
}

// rangePlainPort is the port the splitter treats as plaintext HTTP (80 unless
// SetRangeSplitPort chose another).
func (c *Client) rangePlainPort() int {
	if p := c.rsPlainPort(); p > 0 {
		return p
	}
	return 80
}

// isPlainPort reports whether target ("host:port") is on the plaintext HTTP port
// the splitter handles.
func (c *Client) isPlainPort(target string) bool {
	_, port, err := net.SplitHostPort(target)
	if err != nil {
		return false
	}
	return port == strconv.Itoa(c.rangePlainPort())
}

// serveHTTPRangeSplit answers the browser's CONNECT and splits a suitable GET into ranges,
// or splices byte for byte. It always closes conn and stream.
func (c *Client) serveHTTPRangeSplit(conn, stream net.Conn) {
	host, doSplice, ok := c.rangeSplitInner(conn, stream)
	if ok {
		return
	}
	// Fall back to a transparent splice, replaying any bytes already read from the
	// browser so the exit sees an identical stream.
	c.splicePrefixed(conn, stream, doSplice)
	_ = host
}

// rangeSplitInner returns ok=true when it served the response and closed both ends.
// On ok=false the caller must splice and replay the returned browser bytes to the exit.
func (c *Client) rangeSplitInner(conn, stream net.Conn) (host string, clientPrefix []byte, ok bool) {
	// 1. Answer the browser's CONNECT now to save an exit round trip. The exit's real reply is
	// read at step 4, where a refusal becomes a 502.
	if _, err := conn.Write(socks5OKReply); err != nil {
		conn.Close()   //nolint:errcheck,gosec
		stream.Close() //nolint:errcheck,gosec
		return "", nil, true
	}

	// 2. Read the request head. Non-HTTP traffic on :80 is spliced as soon as the bytes stop
	// matching an HTTP method, with no meaningful delay.
	reqHead, httpReq, late := peekRequestHead(conn, rsHeadLimit)
	clearDeadlines(conn)
	var (
		req *http.Request
		up  *uploadCandidate
	)
	if httpReq {
		if r, perr := http.ReadRequest(bufio.NewReader(bytes.NewReader(reqHead))); perr == nil {
			h := r.Host
			if hh, _, e := net.SplitHostPort(h); e == nil {
				h = hh
			}
			if splittableRequest(r) {
				req, host = r, h
			} else if up = classifyUpload(r, reqHead, h); up != nil {
				// A POST or PUT of known length is striped if the origin opts in, or replayed on a live
				// tunnel if small enough to remember, and spliced otherwise (upload_stripe.go).
				host = h
			}
		}
	}

	// 2b. Probe for upload opt-in now to overlap the CONNECT read. It uses its own exit stream
	// so stream0 stays pristine for a byte-for-byte splice.
	var probe <-chan uploadProbeEntry
	if up != nil && up.stripe {
		probe = c.startUploadProbe(up)
	}

	// 3. chunk0 is also the range probe, and a non-range origin answers its normal 200. It is
	// written before the CONNECT reply is read, and that read reports a refused CONNECT.
	var injectErr error
	if req != nil {
		if _, err := stream.Write(injectRange(reqHead, c.probeChunkBytes()-1)); err != nil {
			injectErr = err
		}
	}

	// 4. Read the exit's CONNECT reply and drop it, as the browser already has one.
	// A refusal becomes a 502 for an HTTP client and a bare close for anything else.
	_ = stream.SetReadDeadline(time.Now().Add(rsProbeTimeout)) //nolint:errcheck
	reply, err := readSocks5Reply(stream)
	if err != nil || len(reply) < 2 || reply[1] != 0x00 || injectErr != nil {
		if late {
			// The browser holds a success reply and may still send its GET, so finish classifying.
			// Closing now would look like an empty reply with no reason.
			reqHead, _, _ = continueRequestHead(conn, reqHead, rsHeadLimit)
		}
		if httpReq || looksHTTP(reqHead) {
			writeBadGateway(conn, connectFailure(host, reply, err, injectErr))
		}
		conn.Close()   //nolint:errcheck,gosec
		stream.Close() //nolint:errcheck,gosec
		return host, nil, true
	}
	clearDeadlines(conn, stream)
	if req == nil {
		if up != nil {
			if probe != nil {
				if e := c.uploadProbeResult(probe); e.ok {
					// The origin takes offset-addressed chunks: the body goes over its own
					// per-chunk streams, so stream0 has nothing left to carry.
					up.window = e.window
					stream.Close() //nolint:errcheck,gosec
					c.serveStripedUpload(conn, up)
					return host, nil, true
				}
			}
			if up.replay {
				c.spliceReplayable(conn, stream, up)
				return host, nil, true
			}
		}
		return host, reqHead, false // let caller splice, replaying what we read
	}

	// An exit that goes silent after its CONNECT reply must not hold this pair
	// open forever, and an origin may need long for its first byte.
	_ = stream.SetReadDeadline(time.Now().Add(setRelayQuietTimeout())) //nolint:errcheck
	br := bufio.NewReader(stream)
	statusLine, err := br.ReadString('\n')
	if err != nil {
		conn.Close()   //nolint:errcheck,gosec
		stream.Close() //nolint:errcheck,gosec
		return host, nil, true
	}
	if statusCode(statusLine) != 206 {
		// The origin ignored the Range or returned a redirect or error. Relay it verbatim, which
		// is exactly what the browser's unmodified GET would have produced.
		if err := relayResponse(conn, stream, br, statusLine, req, setRelayQuietTimeout()); err != nil && c.appCl != nil {
			c.appCl.Log().Debugf("range-split: %s relay: %v", host, err)
		}
		conn.Close()   //nolint:errcheck,gosec
		stream.Close() //nolint:errcheck,gosec
		return host, nil, true
	}

	// 4. Parse 206 headers → total size + validator.
	tp := textproto.NewReader(br)
	hdr, err := tp.ReadMIMEHeader()
	if err != nil {
		conn.Close()   //nolint:errcheck,gosec
		stream.Close() //nolint:errcheck,gosec
		return host, nil, true
	}
	clearDeadlines(stream)
	total, usable := c.probeReplyTotal(hdr)
	if !usable {
		stream.Close() //nolint:errcheck,gosec
		c.spliceWhole(conn, host, c.rangePlainPort(), reqHead)
		return host, nil, true
	}
	validator := ifRangeValidator(hdr)

	// 5. Synthesized 200 header to the browser.
	if err := writeSynth200(conn, hdr, total); err != nil {
		conn.Close()   //nolint:errcheck,gosec
		stream.Close() //nolint:errcheck,gosec
		return host, nil, true
	}

	// 6. Start the other chunks now, while chunk0 is delivered. Their size follows the object
	// (chunk_plan.go), except chunk0, which was requested before the total was known.
	chunk0Len := min(total, c.probeChunkBytes())
	// The object's spread ledger is always kept, but steers only once a spread knob is set.
	// min_routes is applied before the first chunk, since a later promotion cannot replan.
	pl := c.newSpreadPlanner(spreadDown)
	pl.ensureRoutes()
	pl.charge(sessionOf(stream), chunk0Len)

	var pending *chunkFetches
	if total > chunk0Len {
		chunkSize := c.planChunkSize(total, chunk0Len)
		chunks := 1 + numChunks(total-chunk0Len, chunkSize)
		if c.appCl != nil {
			c.appCl.Log().Debugf("range-split: %s %d bytes → %d chunks of %d bytes × %d streams",
				host, total, chunks, chunkSize, c.chunkAdmission(pl))
		}
		// Record the committed split and mark it in flight (surfaced as proxystatus.RangeSplit).
		c.rsSplits.Add(1)
		c.rsChunks.Add(uint64(chunks)) //nolint:gosec // chunks>=2 here (total>chunk0Len)
		c.rsBytes.Add(uint64(total))   //nolint:gosec // total>0 checked above
		c.rsActive.Add(1)
		pending = c.startChunkFetchesPlanned(chunk0Len, total, chunkSize, pl, func(start, end int64, prog rsProgress, p chunkPlacement) ([]byte, error) {
			return c.fetchChunkRetry(req, host, validator, start, end, prog, p)
		})
	}

	// 7. chunk0 body (bytes 0..chunk0Len-1) straight from stream0.
	if err := firstChunkRelay(conn, br, stream, chunk0Len, func(start, end int64) ([]byte, error) {
		return c.fetchChunkRetry(req, host, validator, start, end, nil, chunkPlacement{})
	}); err != nil {
		if pending != nil {
			pending.abort()
			c.rsActive.Add(-1)
		}
		conn.Close()   //nolint:errcheck,gosec
		stream.Close() //nolint:errcheck,gosec
		return host, nil, true
	}
	stream.Close() //nolint:errcheck,gosec // stream0 done; remaining chunks use fresh streams
	if pending == nil {
		conn.Close() //nolint:errcheck,gosec
		return host, nil, true
	}

	// 8. Write the chunks to the browser in order. A chunk out of retries falls back to the
	// sequential rescue so the download is not truncated.
	pending.writeInOrder(conn, func(w net.Conn, start int64) (int64, error) {
		return c.streamTailOnce(w, req, host, validator, start, total, pl)
	})
	c.rsActive.Add(-1)
	c.logSpread("range-split", host, total, pl)
	conn.Close() //nolint:errcheck,gosec
	return host, nil, true
}

// logSpread logs each tunnel's percentage share, keyed by the local route-group port,
// the same name the bench's carrier.tsv uses (bench/direction.sh).
func (c *Client) logSpread(what, host string, total int64, pl *spreadPlanner) {
	c.recordSpread(pl)
	if c.appCl == nil || pl == nil {
		return
	}
	c.appCl.Log().Debugf("%s: %s %d bytes complete over %d tunnel(s) %s top=%.0f%%",
		what, host, total, len(pl.shares()), pl.sharesLine(), 100*pl.topShare())
}

// rsChunk is one outstanding byte range. The frontier chunk publishes its progress so the
// writer streams it, or a tunnel cut costs a whole chunk refetch before any byte.
type rsChunk struct {
	start, end int64
	buf        []byte
	err        error
	done       chan struct{}
	// won is closed the instant the chunk is complete, whichever attempt got
	// there. It is the loser's cancel under the endgame (chunkPlacement.lost).
	won chan struct{}
	// runners counts live attempts, so a loser cannot fail a chunk whose winner is still
	// reading. dup allows at most one duplicate per chunk.
	runners atomic.Int32
	dup     atomic.Bool
	fin     sync.Once

	mu sync.Mutex
	// pbuf is the fetch buffer and filled its final leading bytes. A resumed attempt appends
	// in the same buffer, so bytes the browser has seen are never re-emitted or skipped.
	pbuf   []byte
	filled int64
	// wake is closed on every advance of filled and replaced, so a writer that
	// captured it under mu is woken exactly once per advance.
	wake chan struct{}
}

// complete records one attempt's outcome. The FIRST success completes the
// chunk; an error completes it only when no other attempt is still running.
func (ch *rsChunk) complete(buf []byte, err error) {
	if err == nil {
		ch.fin.Do(func() {
			ch.buf = buf
			close(ch.won)
			close(ch.done)
		})
		ch.runners.Add(-1)

		return
	}
	if ch.runners.Add(-1) == 0 {
		ch.fin.Do(func() {
			ch.err = err
			close(ch.won)
			close(ch.done)
		})
	}
}

// publish records that buf[:filled] holds the chunk's first filled bytes and
// will not be rewritten. Safe on a nil chunk (a fetch with nowhere to report).
func (ch *rsChunk) publish(buf []byte, filled int64) {
	if ch == nil {
		return
	}
	ch.mu.Lock()
	defer ch.mu.Unlock()
	if filled <= ch.filled {
		return
	}
	ch.pbuf, ch.filled = buf, filled
	close(ch.wake)
	ch.wake = make(chan struct{})
}

// release drops the chunk's buffers once it has been written to the browser.
func (ch *rsChunk) release() {
	ch.mu.Lock()
	ch.pbuf, ch.buf = nil, nil
	ch.mu.Unlock()
}

// streamTo writes the chunk to conn as it arrives. emitted is the caller's resume point,
// and a chunk that never publishes progress is written whole on completion.
func (ch *rsChunk) streamTo(conn net.Conn) (emitted int64, werr, ferr error) {
	for {
		ch.mu.Lock()
		buf, filled, wake := ch.pbuf, ch.filled, ch.wake
		ch.mu.Unlock()
		if filled > emitted {
			n, err := conn.Write(buf[emitted:filled])
			emitted += int64(n)
			if err != nil {
				return emitted, err, nil
			}

			continue
		}
		select {
		case <-ch.done:
			if ch.err != nil {
				return emitted, nil, ch.err
			}
			// The fetch's returned buffer is the authority on the chunk's
			// bytes; whatever the streamed prefix did not cover goes out here.
			if int64(len(ch.buf)) > emitted {
				n, err := conn.Write(ch.buf[emitted:])
				emitted += int64(n)
				if err != nil {
					return emitted, err, nil
				}
			}

			return emitted, nil, nil
		case <-wake:
		}
	}
}

// rsProgress is how a fetch publishes its partial result: buf[:filled] holds the
// range's first filled bytes and will not be rewritten.
type rsProgress func(buf []byte, filled int64)

// rsFetchFunc fetches one [start, end] range, reporting into prog. A fetch that cannot
// resume a partial result never calls prog and is delivered whole.
type rsFetchFunc func(start, end int64, prog rsProgress) ([]byte, error)

// rsPlannedFetchFunc is rsFetchFunc under a spread planner. It also gets the ledger, and
// for an endgame duplicate its pinned tunnel and lost channel.
type rsPlannedFetchFunc func(start, end int64, prog rsProgress, p chunkPlacement) ([]byte, error)

// chunkFetches is a set of concurrent range fetches started before their bytes are needed,
// so they overlap chunk0's delivery. writeInOrder drains them.
type chunkFetches struct {
	c      *Client
	total  int64
	chunks []*rsChunk
	// sem bounds concurrent fetches. It is released once a chunk is in memory, so a slow
	// browser write never delays the next fetch.
	sem chan struct{}
	// mem bounds all outstanding buffers, in flight or unwritten, so a stalled browser cannot
	// grow an unbounded queue.
	mem chan struct{}
	// stop halts the producer when the consumer returns early, or it would block forever.
	// It is closed on every exit path, and in-flight fetches finish on their own.
	stop     chan struct{}
	stopOnce sync.Once
}

// rsOutstandingFactor caps outstanding chunk buffers at this multiple of the concurrency.
const rsOutstandingFactor = 2

// startChunkFetches fetches [chunkSize, total) at the configured chunk size, for callers
// with nothing to plan against. startChunkFetchesFrom is the planned form.
func (c *Client) startChunkFetches(total int64, fetch func(start, end int64) ([]byte, error)) *chunkFetches {
	return c.startChunkFetchesFrom(c.rsChunkSize(), total, c.rsChunkSize(),
		func(start, end int64, _ rsProgress) ([]byte, error) { return fetch(start, end) })
}

// startChunkFetchesFrom fetches [from, total) in chunkSize steps and returns at once.
// The caller must eventually call writeInOrder or abort.
func (c *Client) startChunkFetchesFrom(from, total, chunkSize int64, fetch rsFetchFunc) *chunkFetches {
	return c.startChunkFetchesPlanned(from, total, chunkSize, nil,
		func(start, end int64, prog rsProgress, _ chunkPlacement) ([]byte, error) {
			return fetch(start, end, prog)
		})
}

// chunkAdmission is the in-flight chunk limit, sized per active tunnel when the spread
// policy steers so width does not starve them. Never 0, or no chunk could be admitted.
func (c *Client) chunkAdmission(pl *spreadPlanner) int {
	conc := c.rsConcurrency()
	if conc < 1 {
		conc = defaultRSConcurrency
	}
	if pl == nil || !pl.pol.steers() {
		return conc
	}
	active := c.activeLiveCount()
	if active < 2 {
		return conc
	}
	per := max(setChunkTunnelConcurrency(), 1)
	return per * active
}

// startChunkFetchesPlanned is startChunkFetchesFrom under a spread planner. It passes each
// attempt its placement and arms the endgame on the tail.
func (c *Client) startChunkFetchesPlanned(from, total, chunkSize int64, pl *spreadPlanner, fetch rsPlannedFetchFunc) *chunkFetches {
	if chunkSize < 1 {
		chunkSize = defaultRSChunkSize
	}
	// The admission budget is read ONCE per download: a value that moved
	// mid-flight would resize an admission gate the producer is already using.
	conc := c.chunkAdmission(pl)
	f := &chunkFetches{
		c:     c,
		total: total,
		sem:   make(chan struct{}, conc),
		mem:   make(chan struct{}, setChunkOutstandingFactor()*conc),
		stop:  make(chan struct{}),
	}
	for start := from; start < total; start += chunkSize {
		end := start + chunkSize - 1
		if end >= total {
			end = total - 1
		}
		f.chunks = append(f.chunks, &rsChunk{
			start: start, end: end,
			done: make(chan struct{}),
			won:  make(chan struct{}),
			wake: make(chan struct{}),
		})
	}

	go func() {
		for i, ch := range f.chunks {
			if !f.acquire(f.mem) || !f.acquire(f.sem) {
				return
			}
			ch.runners.Add(1)
			go func(ch *rsChunk) {
				buf, err := fetch(ch.start, ch.end, ch.publish, chunkPlacement{pl: pl, lost: ch.won})
				<-f.sem // admission released on FETCH completion, not on delivery
				ch.complete(buf, err)
			}(ch)
			// Endgame. With fewer chunks left than tunnels, also ask the fastest idle tunnel and take
			// the first answer. One duplicate per chunk bounds the extra bytes to the tail.
			f.maybeDuplicate(ch, len(f.chunks)-i, pl, fetch)
		}
	}()
	return f
}

// maybeDuplicate arms one endgame duplicate of ch if the policy asks and a tunnel is idle.
// It takes no admission slot, since no later chunk can be delayed.
func (f *chunkFetches) maybeDuplicate(ch *rsChunk, remaining int, pl *spreadPlanner, fetch rsPlannedFetchFunc) {
	if pl == nil || !spreadDuplicates(remaining, f.c.activeLiveCount(), pl.pol) {
		return
	}
	idle := pl.pickIdle()
	if idle == nil || !ch.dup.CompareAndSwap(false, true) {
		return
	}
	ch.runners.Add(1)
	go func() {
		// Both attempts hold the same absolute range, so whichever is ahead may feed the writer.
		buf, err := fetch(ch.start, ch.end, ch.publish, chunkPlacement{pl: pl, pin: idle, lost: ch.won})
		ch.complete(buf, err)
	}()
}

// acquire takes one slot of gate, or reports false once the consumer has stopped.
func (f *chunkFetches) acquire(gate chan struct{}) bool {
	select {
	case gate <- struct{}{}:
		return true
	case <-f.stop:
		return false
	}
}

// abort halts the producer without draining anything (the caller failed before
// it could deliver a byte). Safe to call more than once.
func (f *chunkFetches) abort() { f.stopOnce.Do(func() { close(f.stop) }) }

// writeInOrder writes chunks in order and streams the frontier one. A chunk out of retries
// goes to the sequential rescue, and a nil rescue truncates the download.
func (f *chunkFetches) writeInOrder(conn net.Conn, rescue func(w net.Conn, start int64) (int64, error)) {
	defer f.abort()
	for _, ch := range f.chunks {
		emitted, werr, ferr := ch.streamTo(conn)
		if werr != nil {
			break // the browser is gone; caller closes conn
		}
		if ferr != nil {
			if f.c.appCl != nil {
				f.c.appCl.Log().Debugf("range-split: chunk %d-%d failed after %d streamed bytes: %v", ch.start, ch.end, emitted, ferr)
			}
			if rescue != nil {
				// Resume at the first byte the browser has not seen, so nothing is repeated or skipped.
				f.c.rescueTail(conn, ch.start+emitted, f.total, rescue)
			}
			break // rescued (or truncated with no rescue); caller closes conn
		}
		ch.release()
		<-f.mem // the buffer is gone; let the producer queue another chunk
	}
}

// streamRemainingChunks fetches [chunkSize, total) as concurrent ranges and writes them in
// order, for callers with nothing to overlap.
func (c *Client) streamRemainingChunks(conn net.Conn, total int64, fetch func(start, end int64) ([]byte, error), rescue func(w net.Conn, start int64) (int64, error)) {
	c.startChunkFetches(total, fetch).writeInOrder(conn, rescue)
}

// rsRescueAttempts is how many consecutive rescue attempts with no progress end the
// download. Any delivered byte resets the count.
const rsRescueAttempts = 3

// rescueTail streams [start, total) sequentially via rescue, resuming from the delivered
// offset. It gives up after rsRescueAttempts attempts in a row deliver nothing.
func (c *Client) rescueTail(conn net.Conn, start, total int64, rescue func(w net.Conn, start int64) (int64, error)) {
	if c.appCl != nil {
		c.appCl.Log().Warnf("range-split: parallel fetch failed at byte %d/%d — degrading to sequential streaming for the remainder", start, total)
	}
	cur := start
	zero := 0
	for cur < total && zero < rsRescueAttempts {
		n, err := rescue(conn, cur)
		cur += n
		if n > 0 {
			zero = 0
		} else {
			zero++
		}
		if err == nil && cur >= total {
			break
		}
	}
	if c.appCl != nil {
		if cur >= total {
			c.appCl.Log().Infof("range-split: sequential rescue completed the download (%d bytes)", total)
		} else {
			c.appCl.Log().Warnf("range-split: sequential rescue gave up at byte %d/%d — download ends short (client detects via Content-Length)", cur, total)
		}
	}
}

// fetchChunkRetry retries a range over a time budget to outlast a --tunnels rotation.
// Retries resume in the same buffer after the delivered bytes, so none are re-emitted.
func (c *Client) fetchChunkRetry(req *http.Request, host, validator string, start, end int64, prog rsProgress, p chunkPlacement) ([]byte, error) {
	buf := make([]byte, end-start+1)
	var got int64
	return retryCounted(func() ([]byte, error) {
		// An endgame duplicate whose twin already delivered the chunk stops
		// here rather than opening another stream for bytes that have arrived.
		if p.raceLost() {
			return nil, errChunkRaceLost
		}
		n, err := c.fetchChunk(req, host, validator, start+got, end, buf[got:], func(k int) {
			if prog != nil {
				prog(buf, got+int64(k))
			}
		}, p)
		got += n
		if err != nil {
			return nil, err
		}
		return buf, nil
	}, setChunkRetryBudget(), rsChunkRetryBackoff, rsChunkRetryBackoffMax, &c.rsBackoffs)
}

// retryWithBudget retries fetch with capped backoff until rsChunkRetries tries are made
// and the budget has elapsed, then returns the last error.
func retryWithBudget(fetch func() ([]byte, error), budget, backoff, backoffMax time.Duration) ([]byte, error) {
	return retryCounted(fetch, budget, backoff, backoffMax, nil)
}

// retryCounted is retryWithBudget adding one to slept (nil to skip) for every
// backoff it sleeps.
func retryCounted(fetch func() ([]byte, error), budget, backoff, backoffMax time.Duration, slept *atomic.Uint64) ([]byte, error) {
	deadline := time.Now().Add(budget)
	var err error
	free := 0
	for attempt := 1; ; attempt++ {
		var buf []byte
		if buf, err = fetch(); err == nil {
			return buf, nil
		}
		// The chunk is already delivered by the attempt that won the endgame
		// race. There is nothing left to retry.
		if errors.Is(err, errChunkRaceLost) {
			return nil, err
		}
		// The tunnel died or was snubbed, so refetch on another at once, with no backoff and no
		// attempt charged. Bounded by rsFreeRetries.
		if freeRetry(err) && free < setChunkFreeRetries() {
			free++
			attempt--

			continue
		}
		if attempt >= rsChunkRetries && time.Now().After(deadline) {
			return nil, err
		}
		if slept != nil {
			slept.Add(1)
		}
		time.Sleep(backoff)
		if backoff < backoffMax {
			if backoff *= 2; backoff > backoffMax {
				backoff = backoffMax
			}
		}
	}
}

// openChunkStream picks a live tunnel and opens a stream on it, which carries only this
// transfer (see pickKind). A closed tunnel yields errSessionClosed for a free retry.
func (c *Client) openChunkStream() (*yamux.Session, net.Conn, error) {
	return c.openChunkStreamFor(chunkPlacement{}, 0, pickLone)
}

// chunkPlacement is where ONE chunk attempt goes and how its bytes are
// accounted. The zero value is today's behavior: no ledger, no pin, no race.
type chunkPlacement struct {
	// pl is the object's ledger. nil, or a policy that steers nothing, leaves
	// the choice to pickSessionFor.
	pl *spreadPlanner
	// pin is the one tunnel an endgame duplicate must use. A pinned attempt never falls back
	// to the picker, and the original attempt then stands alone.
	pin *yamux.Session
	// prefer is the tunnel the burst plan named (uploadStripe.burst). Unlike pin, a tunnel
	// that has gone away falls through to the picker instead of failing.
	prefer *yamux.Session
	// lost is closed when another attempt won this chunk. The loser stops retrying and its
	// stream is closed, so it spends no more of the tunnel.
	lost <-chan struct{}
}

// pickDir is the direction the picker weighs, upload for a striped upload chunk and
// download otherwise, including when there is no planner.
func (p chunkPlacement) pickDir() pickDir {
	if p.pl != nil && p.pl.dir == spreadUp {
		return pickSend
	}
	return pickRecv
}

// raceLost reports whether another attempt already won this chunk.
func (p chunkPlacement) raceLost() bool {
	if p.lost == nil {
		return false
	}
	select {
	case <-p.lost:
		return true
	default:
		return false
	}
}

// errChunkRaceLost ends a duplicate attempt whose twin already delivered the
// bytes. It is never surfaced: the chunk is complete.
var errChunkRaceLost = errors.New("skysocks: another attempt delivered the chunk")

// openChunkStreamFor lets the spread planner choose the tunnel and books size on it at
// admission. kind applies only when the planner does not steer (see openChunkStream).
func (c *Client) openChunkStreamFor(p chunkPlacement, size int64, kind pickKind) (*yamux.Session, net.Conn, error) {
	sess := p.pin
	// booked says the reservation for this chunk is already on the ledger, so
	// the error paths below know whether they owe it back.
	booked := false
	if sess == nil {
		// pick() chooses and books in one critical section. Booking after Open() would let every
		// concurrently admitted chunk land on the same tunnel.
		sess = p.pl.pick(size)
		booked = sess != nil
	}
	if sess == nil && p.prefer != nil && !p.prefer.IsClosed() {
		// Use the burst plan's tunnel only after the spread policy, which is the operator's
		// instruction, and only if it is still there.
		sess = p.prefer
	}
	if sess == nil || sess.IsClosed() {
		if booked {
			p.pl.uncharge(sess, size)
			booked = false
		}
		if p.pin != nil {
			return nil, nil, fmt.Errorf("%w: the pinned tunnel is gone", errSessionClosed)
		}
		sess = c.pickSessionKind(p.pickDir(), kind)
	}
	if sess == nil {
		return nil, nil, errAllTunnelsDown
	}
	if !booked {
		// The pinned tunnel and the pickSessionFor fallback are booked here:
		// they are not the planner's choice, but their bytes are the object's.
		p.pl.charge(sess, size)
	}
	if sess.IsClosed() {
		p.pl.uncharge(sess, size)
		return nil, nil, fmt.Errorf("%w: closed between the pick and the open", errSessionClosed)
	}
	st, err := sess.OpenStream()
	if err != nil {
		// Nothing went out: the reservation must not steer the rest of the
		// object away from a tunnel that carried no bytes for it.
		p.pl.uncharge(sess, size)
		if sess.IsClosed() || tunnelConnErr(err) {
			return nil, nil, fmt.Errorf("%w: %v", errSessionClosed, err)
		}

		return nil, nil, err
	}

	return sess, tunnelStream{st}, nil
}

// yamuxVerdicts are the errors yamux itself returns from OpenStream and from a
// stream's Read and Write. None of them says the tunnel conn failed.
var yamuxVerdicts = []error{
	io.EOF,
	yamux.ErrSessionShutdown,
	yamux.ErrRemoteGoAway,
	yamux.ErrStreamsExhausted,
	yamux.ErrStreamClosed,
	yamux.ErrConnectionReset,
	yamux.ErrConnectionWriteTimeout,
	yamux.ErrTimeout,
}

// tunnelConnErr reports whether err, from OpenStream or a stream's Read or
// Write, is the tunnel conn's own write error. yamux closes the session on it.
func tunnelConnErr(err error) bool {
	if err == nil {
		return false
	}
	for _, v := range yamuxVerdicts {
		if errors.Is(err, v) {
			return false
		}
	}
	return true
}

// tunnelStream labels the tunnel conn's write error errSessionClosed. yamux
// hands that error to the caller before IsClosed reports the session closed.
type tunnelStream struct{ *yamux.Stream }

func (s tunnelStream) Read(p []byte) (int, error) {
	n, err := s.Stream.Read(p)
	if tunnelConnErr(err) {
		err = fmt.Errorf("%w: %v", errSessionClosed, err)
	}
	return n, err
}

func (s tunnelStream) Write(p []byte) (int, error) {
	n, err := s.Stream.Write(p)
	if tunnelConnErr(err) {
		err = fmt.Errorf("%w: %v", errSessionClosed, err)
	}
	return n, err
}

// lostWatcher closes a chunk stream when another attempt wins it, so the loser does not
// read a useless duplicate body on the idle tunnel.
type lostWatcher struct {
	done chan struct{}
	once sync.Once
}

// watchLost arms the watcher. The caller must stop() it when its attempt
// returns; with no race to lose (lost == nil) it starts no goroutine.
func watchLost(st net.Conn, lost <-chan struct{}) *lostWatcher {
	w := &lostWatcher{done: make(chan struct{})}
	if lost == nil {
		return w
	}
	go func() {
		select {
		case <-lost:
			abortStream(st)
		case <-w.done:
		}
	}()

	return w
}

func (w *lostWatcher) stop() { w.once.Do(func() { close(w.done) }) }

// abortStream unblocks a reader with a past deadline, since Close alone does not. yamux
// still serves reads after a local close (0magnet/yamux stream.go).
func abortStream(st net.Conn) {
	_ = st.SetDeadline(time.Unix(1, 0)) //nolint:errcheck,gosec
	_ = st.Close()                      //nolint:errcheck,gosec
}

// abortedDeadliner keeps a read loop from re-arming its deadline after abortStream.
// Once gone() is true every deadline it sets is in the past.
type abortedDeadliner struct {
	st   readDeadliner
	gone func() bool
}

func (d abortedDeadliner) SetReadDeadline(t time.Time) error {
	if d.gone() {
		t = time.Unix(1, 0)
	}
	return d.st.SetReadDeadline(t)
}

// deadliner wraps st so its rolling read deadline respects an abort by this
// guard, or by the endgame's lost channel (nil for none).
func (g *tunnelGuard) deadliner(st readDeadliner, lost <-chan struct{}) readDeadliner {
	return abortedDeadliner{st: st, gone: func() bool {
		if lost != nil {
			select {
			case <-lost:
				return true
			default:
			}
		}
		return g.abandoned()
	}}
}

// tunnelGuard closes a range stream as soon as its tunnel dies, rather than waiting out
// the slow-tunnel timeouts, and fired() tells the caller the tunnel was at fault.
type tunnelGuard struct {
	c     *Client
	sess  *yamux.Session
	fired atomic.Bool
	done  chan struct{}
	once  sync.Once

	// m is the meter for the per-tunnel snub, set only by guardChunkTunnel. It is nil for the
	// rescue, upload probe and POST relay, which have nowhere to be re-issued.
	m       *tunnelMeter
	snubbed atomic.Bool
}

// guardTunnel watches sess for st and retires a dead tunnel at once, so a refetch gets the
// promoted standby. The caller must call err or stop.
func (c *Client) guardTunnel(sess *yamux.Session, st net.Conn) *tunnelGuard {
	return c.guard(sess, st, nil)
}

// guardChunkTunnel is guardTunnel for a range or upload chunk. It books the attempt on the
// tunnel's meter and aborts it if the tunnel is snubbed.
func (c *Client) guardChunkTunnel(sess *yamux.Session, st net.Conn) *tunnelGuard {
	return c.guard(sess, st, c.meterOf(sess))
}

func (c *Client) guard(sess *yamux.Session, st net.Conn, m *tunnelMeter) *tunnelGuard {
	g := &tunnelGuard{c: c, sess: sess, m: m, done: make(chan struct{})}
	m.startWork(time.Now())
	var snubC <-chan struct{}
	if m != nil {
		snubC = m.snubChan()
	}
	go func() {
		select {
		case <-sess.CloseChan():
			g.fired.Store(true)
			abortStream(st)
			if g.c != nil {
				g.c.retireTunnel(sess, "tunnel closed under a range fetch")
			}
		case <-snubC:
			// Unblock the attempt so the chunk is refetched elsewhere, but do not retire anything.
			// A snubbed tunnel is alive and gets its one-chunk probe back after the hold.
			g.snubbed.Store(true)
			abortStream(st)
		case <-g.done:
		}
	}()

	return g
}

// meterOf returns the meter of a tunnel in the current set, or nil.
func (c *Client) meterOf(sess *yamux.Session) *tunnelMeter {
	c.sessionsMu.Lock()
	defer c.sessionsMu.Unlock()
	return c.recvStamp[sess]
}

// stop releases the watcher and the tunnel's outstanding-work count, exactly once however
// often the guard is released.
func (g *tunnelGuard) stop() {
	g.once.Do(func() {
		close(g.done)
		g.m.endWork()
	})
}

// abandoned reports, without releasing the watcher, that this client took the stream away.
// yamux still serves reads then, so a status seen on it is no verdict on the chunk.
func (g *tunnelGuard) abandoned() bool {
	if g == nil {
		return false
	}
	if g.snubbed.Load() || (g.m != nil && g.m.isSnubbed()) {
		return true
	}
	return g.fired.Load() || g.sess.IsClosed()
}

// err releases the watcher and turns an error on a dead tunnel into errSessionClosed.
// It rechecks the session, as yamux often unblocks the read before the watcher runs.
func (g *tunnelGuard) err(err error) error {
	g.stop()
	if err == nil {
		return err
	}
	// Check the snub before the death, since both can be true and a snub must not retire a
	// live tunnel.
	if g.snubbed.Load() || (g.m != nil && g.m.isSnubbed()) {
		return fmt.Errorf("%w: %v", errTunnelSnubbed, err)
	}
	// A tunnelStream may have seen the conn fail before the session says so.
	connFailed := errors.Is(err, errSessionClosed)
	if !g.fired.Load() && !g.sess.IsClosed() && !connFailed {
		return err
	}
	// Retire here too, as stop() and the close can race in the watcher's select.
	// retireTunnel runs once per tunnel, so it cannot double-promote.
	if g.c != nil {
		g.c.retireTunnel(g.sess, "tunnel closed under a range fetch")
	}
	if connFailed {
		return err
	}

	return fmt.Errorf("%w: %v", errSessionClosed, err)
}

// rsRescueIdleTimeout is the per-read progress window of a sequential rescue stream. A
// slow tail runs to completion while a silent stream fails within one window.
const rsRescueIdleTimeout = 60 * time.Second

// streamTailOnce makes one attempt to stream [start, total) to w, unbuffered, under an
// idle timeout. It returns the bytes written so the caller resumes at start+written.
func (c *Client) streamTailOnce(w net.Conn, req *http.Request, host, validator string, start, total int64, pl *spreadPlanner) (n int64, err error) {
	sess, st, err := c.openChunkStreamFor(chunkPlacement{pl: pl}, 0, pickLone)
	if err != nil {
		return 0, err
	}
	// The rescue's bytes count toward the object's shares like any others; it
	// is one stream, so they are booked as they are delivered.
	defer func() { pl.charge(sess, n) }()
	defer st.Close() //nolint:errcheck,gosec
	g := c.guardTunnel(sess, st)
	defer func() { err = g.err(err) }()

	_ = st.SetDeadline(time.Now().Add(rsProbeTimeout)) //nolint:errcheck
	if err := c.exitConnect(st, host, c.rangePlainPort()); err != nil {
		return 0, err
	}
	if _, err := st.Write(buildRangedGet(req, host, validator, start, total-1)); err != nil {
		return 0, err
	}
	resp, err := http.ReadResponse(bufio.NewReader(st), req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusPartialContent {
		return 0, fmt.Errorf("tail %d-%d: status %d (validator changed?)", start, total-1, resp.StatusCode)
	}
	if !contentRangeMatches(textproto.MIMEHeader(resp.Header), start, total-1) {
		return 0, fmt.Errorf("tail %d-%d: the origin sent %q", start, total-1, resp.Header.Get("Content-Range"))
	}
	return copyWithIdleTimeout(w, resp.Body, st, total-start, rsRescueIdleTimeout)
}

// relayResponse relays a non-206 reply byte for byte and returns when the response ends,
// not on the stream's FIN, which some exits never send. Every read is bounded by idle.
func relayResponse(conn, stream net.Conn, br *bufio.Reader, statusLine string, req *http.Request, idle time.Duration) error {
	tee := io.TeeReader(io.MultiReader(strings.NewReader(statusLine), br), conn)
	rbr := bufio.NewReader(tee)
	for {
		_ = stream.SetReadDeadline(time.Now().Add(idle)) //nolint:errcheck
		resp, err := http.ReadResponse(rbr, req)
		if err != nil {
			// Not a reply net/http can frame: whatever was read is already out,
			// so relay the rest until the exit ends it or goes idle.
			return drainIdle(tee, stream, idle)
		}
		if err := drainIdle(resp.Body, stream, idle); err != nil {
			return err
		}
		// A 1xx is interim: the final response follows on the same stream.
		if resp.StatusCode < 200 && resp.StatusCode != http.StatusSwitchingProtocols {
			continue
		}
		return nil
	}
}

// drainIdle reads r to its end under a rolling idle deadline on under. What it
// reads is discarded: relayResponse's tee has already delivered it.
func drainIdle(r io.Reader, under net.Conn, idle time.Duration) error {
	_, err := copyWithIdleTimeout(io.Discard, r, under, math.MaxInt64, idle)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// copyWithIdleTimeout copies up to limit bytes, refreshing the read deadline before every
// read. It returns the bytes written, the caller's resume offset.
func copyWithIdleTimeout(dst io.Writer, body io.Reader, under net.Conn, limit int64, idle time.Duration) (int64, error) {
	var written int64
	// A reader stuck returning (0, nil) would spin this loop, so a long streak fails the
	// attempt.
	zeroReads := 0
	const maxZeroReads = 64
	buf := make([]byte, 32<<10)
	for written < limit {
		_ = under.SetReadDeadline(time.Now().Add(idle)) //nolint:errcheck
		room := int64(len(buf))
		if rem := limit - written; rem < room {
			room = rem
		}
		n, err := body.Read(buf[:room])
		if n > 0 {
			zeroReads = 0
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return written, werr
			}
			written += int64(n)
		} else if err == nil {
			if zeroReads++; zeroReads >= maxZeroReads {
				return written, fmt.Errorf("reader stuck: %d consecutive zero-byte reads with no error", zeroReads)
			}
		}
		if err != nil {
			if err == io.EOF && written >= limit {
				return written, nil
			}
			return written, err
		}
	}
	return written, nil
}

// fetchChunk fetches [start, end] into buf (len end-start+1) over a new exit stream.
// It returns the bytes delivered even on failure, and onRead (may be nil) sees progress.
func (c *Client) fetchChunk(req *http.Request, host, validator string, start, end int64, buf []byte, onRead func(filled int), p chunkPlacement) (n int64, err error) {
	size := end - start + 1
	sess, st, err := c.openChunkStreamFor(p, size, pickSibling)
	if err != nil {
		return 0, err
	}
	// The ledger booked the whole chunk, so correct it to what this attempt actually carried.
	defer func() { p.pl.settle(sess, size, n) }()
	defer st.Close() //nolint:errcheck,gosec
	// A dying or snubbed tunnel fails the fetch at once so the chunk is refetched elsewhere.
	// The guard also books the chunk as outstanding work on the tunnel.
	g := c.guardChunkTunnel(sess, st)
	defer func() { err = g.err(err) }()
	// A duplicate that loses the endgame race has its stream closed under it.
	w := watchLost(st, p.lost)
	defer w.stop()

	_ = st.SetDeadline(time.Now().Add(rsProbeTimeout)) //nolint:errcheck
	// Send the greeting, CONNECT and ranged GET back to back, then read the three replies.
	// Waiting on each reply would cost three round trips per chunk.
	if err := c.exitConnectPipelined(st, host, c.rangePlainPort(), buildRangedGet(req, host, validator, start, end)); err != nil {
		return 0, err
	}
	resp, err := http.ReadResponse(bufio.NewReader(st), req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusPartialContent {
		return 0, fmt.Errorf("chunk %d-%d: status %d (validator changed?)", start, end, resp.StatusCode)
	}
	if !contentRangeMatches(textproto.MIMEHeader(resp.Header), start, end) {
		return 0, fmt.Errorf("chunk %d-%d: the origin sent %q", start, end, resp.Header.Get("Content-Range"))
	}
	// The body deadline rolls per read so only a stalled stream fails, not a slow one. The
	// meter stamps each byte per tunnel as progress evidence for the snub.
	got, rerr := readChunkBodyProgress(g.deadliner(st, p.lost), meteredBody{r: resp.Body, m: c.meterOf(sess)}, buf[:end-start+1], setChunkIdleTimeout(), onRead)
	return int64(got), rerr
}

// readDeadliner is the rolling read deadline readChunkBody needs, an interface so the loop
// is testable without a yamux session.
type readDeadliner interface {
	SetReadDeadline(t time.Time) error
}

// readChunkBody fills buf under a rolling idle deadline and returns the count filled, to
// resume from. A (0, nil) streak fails it, or it would spin and stall all paths.
func readChunkBody(st readDeadliner, body io.Reader, buf []byte, idle time.Duration) (int, error) {
	return readChunkBodyProgress(st, body, buf, idle, nil)
}

// readChunkBodyProgress is readChunkBody that calls onRead (may be nil) with the bytes
// filled so far, so writeInOrder can stream the frontier chunk.
func readChunkBodyProgress(st readDeadliner, body io.Reader, buf []byte, idle time.Duration, onRead func(filled int)) (int, error) {
	got := 0
	zeroReads := 0
	const maxZeroReads = 64
	for got < len(buf) {
		_ = st.SetReadDeadline(time.Now().Add(idle)) //nolint:errcheck
		n, rerr := body.Read(buf[got:])
		got += n
		if n > 0 {
			zeroReads = 0
			if onRead != nil {
				onRead(got)
			}
		} else if rerr == nil {
			if zeroReads++; zeroReads >= maxZeroReads {
				return got, fmt.Errorf("chunk body stuck: %d consecutive zero-byte reads with no error", zeroReads)
			}
		}
		if rerr != nil {
			if got == len(buf) && rerr == io.EOF {
				break
			}
			return got, rerr
		}
	}
	return got, nil
}

// socks5Greeting is the no-auth method greeting. buildSocks5Connect returns it followed by
// CONNECT, so the two can be written together or one at a time.
var socks5Greeting = []byte{0x05, 0x01, 0x00}

// buildSocks5Connect returns the SOCKS5 greeting and a CONNECT to host:port with
// ATYP=domain, so the exit resolves the name.
func buildSocks5Connect(host string, port int) ([]byte, error) {
	if len(host) > 255 {
		return nil, fmt.Errorf("host too long: %d", len(host))
	}
	out := make([]byte, 0, len(socks5Greeting)+5+len(host)+2)
	out = append(out, socks5Greeting...)
	out = append(out, 0x05, 0x01, 0x00, 0x03, byte(len(host))) //nolint:gosec // len(host)<=255 checked above
	out = append(out, host...)
	out = append(out, byte(port>>8), byte(port&0xff)) //nolint:gosec // port is 80 or 443, well within a byte pair
	return out, nil
}

// readSocks5Handshake reads the method-selection reply and then the CONNECT
// reply, in the order the exit's SOCKS5 server emits them.
func readSocks5Handshake(st net.Conn) error {
	method := make([]byte, 2)
	if _, err := io.ReadFull(st, method); err != nil {
		return err
	}
	if method[0] != 0x05 || method[1] != 0x00 {
		return fmt.Errorf("exit selected non-no-auth method %v", method)
	}
	_, err := readSocks5Reply(st)
	return err
}

// exitConnect does the SOCKS5 handshake and CONNECT, waiting for the method reply first,
// for when nothing can be pipelined, as before wrapping the stream in TLS.
func (c *Client) exitConnect(st net.Conn, host string, port int) error {
	head, err := buildSocks5Connect(host, port)
	if err != nil {
		return err
	}
	greeting, connect := head[:len(socks5Greeting)], head[len(socks5Greeting):]
	if _, err := st.Write(greeting); err != nil {
		return err
	}
	method := make([]byte, 2)
	if _, err := io.ReadFull(st, method); err != nil {
		return err
	}
	if method[0] != 0x05 || method[1] != 0x00 {
		return fmt.Errorf("exit selected non-no-auth method %v", method)
	}
	if _, err := st.Write(connect); err != nil {
		return err
	}
	_, err = readSocks5Reply(st)
	return err
}

// exitConnectPipelined writes greeting, CONNECT and payload (may be nil) in one write,
// then reads both replies. On failure the caller closes the stream.
func (c *Client) exitConnectPipelined(st net.Conn, host string, port int, payload []byte) error {
	if err := c.exitWriteConnect(st, host, port, payload); err != nil {
		return err
	}
	return readSocks5Handshake(st)
}

// exitWriteConnect is the write half of exitConnectPipelined, so the striped upload can
// write its body while reading the replies. The exit reads in order and then splices.
func (c *Client) exitWriteConnect(st net.Conn, host string, port int, payload []byte) error {
	head, err := buildSocks5Connect(host, port)
	if err != nil {
		return err
	}
	_, err = st.Write(append(head, payload...))
	return err
}

// splicePrefixed is the original two-way splice, optionally replaying bytes already
// read from the browser to the exit first (so the exit sees an identical stream).
func (c *Client) splicePrefixed(conn, stream net.Conn, clientPrefix []byte) {
	var src io.Reader = conn
	if len(clientPrefix) > 0 {
		src = io.MultiReader(bytes.NewReader(clientPrefix), conn)
	}
	c.spliceFrom(src, conn, stream)
}

// spliceFrom is splicePrefixed with src as the client's side of the upload.
func (c *Client) spliceFrom(src io.Reader, conn, stream net.Conn) {
	var browserDone atomic.Bool
	go func() {
		_, err := io.Copy(stream, src)
		if err != nil {
			// The client's side broke rather than finished. Nothing is left to
			// read the reply, so end the whole transaction.
			if c.appCl != nil {
				c.appCl.Log().Debugf("Copy error: %v", err)
			}
			conn.Close()   //nolint:errcheck,gosec
			stream.Close() //nolint:errcheck,gosec
			return
		}
		// A clean EOF is a half close and the client still waits for the reply. Closing here would
		// truncate it to nothing, as for nc -N, so forward the end of data only.
		halfCloseWrite(stream)
		// Not forever, as an exit that never sends FIN would hold the pair open. From here the
		// download runs under a rolling idle deadline.
		browserDone.Store(true)
		_ = stream.SetReadDeadline(time.Now().Add(setChunkIdleTimeout())) //nolint:errcheck
	}()

	// The download direction owns the lifetime: when the exit has finished,
	// the transaction is over and closing conn also unblocks the copy above.
	if err := spliceDown(conn, stream, &browserDone); err != nil && c.appCl != nil {
		c.appCl.Log().Debugf("Copy error: %v", err)
	}
	conn.Close()   //nolint:errcheck,gosec
	stream.Close() //nolint:errcheck,gosec
}

// spliceDown copies the exit's reply to the client. Once browserDone is set it ends after
// chunk.idle_timeout of silence, while a flowing reply is never cut.
func spliceDown(conn, stream net.Conn, browserDone *atomic.Bool) error {
	buf := make([]byte, 32<<10)
	for {
		n, err := stream.Read(buf)
		if n > 0 {
			if _, werr := conn.Write(buf[:n]); werr != nil {
				return werr
			}
			if browserDone.Load() {
				_ = stream.SetReadDeadline(time.Now().Add(setChunkIdleTimeout())) //nolint:errcheck
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// halfCloseWrite ends our sending direction only. A yamux stream has no CloseWrite, but
// its Close sends FIN and stays readable.
func halfCloseWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		cw.CloseWrite() //nolint:errcheck,gosec // best effort signal
		return
	}
	c.Close() //nolint:errcheck,gosec // yamux: FIN, still readable
}

// --- small HTTP/SOCKS5 helpers ---

// socks5OKReply is the success reply (BND 0.0.0.0:0). Only BIND uses BND, so the splitter
// can send it before the exit has spoken.
var socks5OKReply = []byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}

// rsBadGatewayBody is the reason of last resort: a 502 whose caller had no
// error to name.
const rsBadGatewayBody = "skysocks: the exit could not reach the origin"

// rsReasonMax caps the reason line. It is a header value and a body, and an
// error carrying a whole sink response would make it neither readable nor safe.
const rsReasonMax = 512

// badGatewayReason flattens err into one header-safe line, with control characters turned
// to spaces and the length capped at rsReasonMax.
func badGatewayReason(err error) string {
	if err == nil {
		return ""
	}
	flat := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, err.Error())
	flat = strings.TrimSpace(strings.Join(strings.Fields(flat), " "))
	if len(flat) > rsReasonMax {
		flat = flat[:rsReasonMax] + "…"
	}
	return flat
}

// writeBadGateway answers an already read request with a 502 giving err in X-Upload-Error
// and the body, for use after CONNECT succeeded. A nil err sends rsBadGatewayBody.
func writeBadGateway(conn net.Conn, err error) {
	reason := badGatewayReason(err)
	if reason == "" {
		reason = rsBadGatewayBody
	}
	body := reason + "\n"
	_, _ = fmt.Fprintf(conn, "HTTP/1.1 502 Bad Gateway\r\nContent-Type: text/plain; charset=utf-8\r\nX-Upload-Error: %s\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", //nolint:errcheck
		reason, len(body), body)
}

// connectFailure names why step 4 of rangeSplitInner gave up, which is an unread reply, a
// SOCKS5 refusal or a pipelined GET that never got out.
func connectFailure(host string, reply []byte, readErr, injectErr error) error {
	switch {
	case readErr != nil:
		return fmt.Errorf("connect %s: the exit's reply could not be read: %w", host, readErr)
	case len(reply) >= 2 && reply[1] != 0x00:
		return fmt.Errorf("connect %s: the exit refused it (socks5 reply %d)", host, reply[1])
	case injectErr != nil:
		return fmt.Errorf("connect %s: the pipelined request could not be written: %w", host, injectErr)
	default:
		return fmt.Errorf("connect %s: the exit's reply was malformed (%d bytes)", host, len(reply))
	}
}

// readSocks5Reply reads one SOCKS5 reply (VER REP RSV ATYP ADDR PORT) and returns
// its raw bytes.
func readSocks5Reply(r io.Reader) ([]byte, error) {
	h := make([]byte, 4)
	if _, err := io.ReadFull(r, h); err != nil {
		return nil, err
	}
	if h[0] != 0x05 {
		return nil, fmt.Errorf("bad socks5 reply ver %d", h[0])
	}
	var addrLen int
	switch h[3] {
	case 0x01:
		addrLen = 4
	case 0x03:
		l := make([]byte, 1)
		if _, err := io.ReadFull(r, l); err != nil {
			return nil, err
		}
		out := append(h, l...)
		rest := make([]byte, int(l[0])+2)
		if _, err := io.ReadFull(r, rest); err != nil {
			return nil, err
		}
		return append(out, rest...), nil
	case 0x04:
		addrLen = 16
	default:
		return nil, fmt.Errorf("bad socks5 atyp %d", h[3])
	}
	rest := make([]byte, addrLen+2)
	if _, err := io.ReadFull(r, rest); err != nil {
		return nil, err
	}
	return append(h, rest...), nil
}

// httpMethodTokens are the request-method prefixes (with the trailing space) used
// to decide whether a :80 stream carries HTTP, without waiting for a full line.
var httpMethodTokens = []string{"GET ", "POST ", "PUT ", "HEAD ", "DELETE ", "OPTIONS ", "PATCH ", "TRACE ", "CONNECT "}

// classifyHTTP reports whether buf starts an HTTP request. decided=false means buf is
// empty or still a prefix of a method, so read more.
func classifyHTTP(buf []byte) (decided, httpReq bool) {
	s := string(buf)
	prefixOfSome := false
	for _, m := range httpMethodTokens {
		if strings.HasPrefix(s, m) {
			return true, true
		}
		if len(s) < len(m) && strings.HasPrefix(m, s) {
			prefixOfSome = true
		}
	}
	if prefixOfSome {
		return false, false
	}
	return true, false
}

// peekRequestHead reads enough to capture an HTTP head, else returns httpReq=false with
// the bytes to replay. late means range.classify_timeout hit and it may still be HTTP.
func peekRequestHead(conn net.Conn, limit int) (head []byte, httpReq, late bool) {
	return continueRequestHead(conn, nil, limit)
}

// continueRequestHead is peekRequestHead resumed over bytes already read.
func continueRequestHead(conn net.Conn, prefix []byte, limit int) (head []byte, httpReq, late bool) {
	buf := append(make([]byte, 0, 1024), prefix...)
	tmp := make([]byte, 1024)

	_ = conn.SetReadDeadline(time.Now().Add(setRangeClassifyTimeout())) //nolint:errcheck
	for {
		if decided, ok := classifyHTTP(buf); decided {
			if !ok {
				return buf, false, false
			}
			break
		}
		n, err := conn.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
		}
		if err != nil {
			return buf, false, isTimeout(err)
		}
	}

	_ = conn.SetReadDeadline(time.Now().Add(rsHeadReadTimeout)) //nolint:errcheck
	term := []byte("\r\n\r\n")
	for !bytes.Contains(buf, term) {
		if len(buf) >= limit {
			return buf, false, false
		}
		n, err := conn.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
		}
		if err != nil {
			return buf, false, false
		}
	}
	if bytes.Index(buf, term)+4 < len(buf) {
		return buf, false, false // bytes trail the header block (pipelined) — do not split
	}
	return buf, true, false
}

// looksHTTP reports whether buf opens with an HTTP method: the client speaks
// HTTP even when its head was too slow, too big or pipelined to split.
func looksHTTP(buf []byte) bool {
	decided, ok := classifyHTTP(buf)
	return decided && ok
}

// splittableRequest reports whether req is a plain GET we can range-split.
func splittableRequest(req *http.Request) bool {
	if req == nil || req.Method != http.MethodGet {
		return false
	}
	if req.ProtoMajor != 1 {
		return false
	}
	if req.Header.Get("Range") != "" {
		return false
	}
	if req.Header.Get("Upgrade") != "" {
		return false
	}
	return true
}

// injectRange inserts a single Range header (bytes=0-end, the probe for the
// first chunk) before the blank line of an HTTP head.
func injectRange(head []byte, end int64) []byte {
	if !bytes.HasSuffix(head, []byte("\r\n\r\n")) {
		return head
	}
	prefix := head[:len(head)-2] // drop the terminating blank line's CRLF
	line := fmt.Sprintf("Range: bytes=0-%d\r\n\r\n", end)
	out := make([]byte, 0, len(prefix)+len(line))
	out = append(out, prefix...)
	out = append(out, line...)
	return out
}

// buildRangedGet reconstructs a GET carrying the original request's headers (minus
// hop-by-hop and range headers) plus Range, If-Range and Connection: close.
func buildRangedGet(req *http.Request, host, validator string, start, end int64) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "GET %s HTTP/1.1\r\n", req.URL.RequestURI())
	fmt.Fprintf(&b, "Host: %s\r\n", req.Host)
	for k, vs := range req.Header {
		switch textproto.CanonicalMIMEHeaderKey(k) {
		case "Range", "Connection", "Proxy-Connection", "Keep-Alive", "If-Range", "Content-Length", "Transfer-Encoding":
			continue
		}
		for _, v := range vs {
			fmt.Fprintf(&b, "%s: %s\r\n", k, v)
		}
	}
	fmt.Fprintf(&b, "Range: bytes=%d-%d\r\n", start, end)
	if validator != "" {
		fmt.Fprintf(&b, "If-Range: %s\r\n", validator)
	}
	b.WriteString("Connection: close\r\n\r\n")
	_ = host
	return []byte(b.String())
}

// writeSynth200 writes a 200 response header derived from stream0's 206 headers,
// with the full Content-Length and Content-Range dropped.
func writeSynth200(conn net.Conn, hdr textproto.MIMEHeader, total int64) error {
	var b strings.Builder
	b.WriteString("HTTP/1.1 200 OK\r\n")
	for k, vs := range hdr {
		switch textproto.CanonicalMIMEHeaderKey(k) {
		case "Content-Range", "Content-Length", "Connection", "Keep-Alive", "Transfer-Encoding":
			continue
		}
		for _, v := range vs {
			fmt.Fprintf(&b, "%s: %s\r\n", k, v)
		}
	}
	fmt.Fprintf(&b, "Content-Length: %d\r\n", total)
	b.WriteString("Connection: close\r\n\r\n")
	_, err := conn.Write([]byte(b.String()))
	return err
}

// ifRangeValidator returns a strong ETag if present, else Last-Modified, for use
// as an If-Range value so a resource that changes mid-download aborts cleanly.
func ifRangeValidator(hdr textproto.MIMEHeader) string {
	if et := hdr.Get("Etag"); et != "" && !strings.HasPrefix(et, "W/") {
		return et
	}
	return hdr.Get("Last-Modified")
}

// statusCode parses the numeric code from an HTTP status line.
func statusCode(line string) int {
	f := strings.Fields(line)
	if len(f) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(f[1]) //nolint:errcheck // a non-numeric status yields 0, handled by callers
	return n
}

// rsMaxObject is the largest object that is split. The size is the origin's claim,
// and a chunk plan is built from it before any byte arrives.
const rsMaxObject = 1 << 40

// parseContentRangeTotal extracts the total size from "bytes start-end/total".
func parseContentRangeTotal(cr string) (int64, bool) {
	i := strings.LastIndex(cr, "/")
	if i < 0 {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(cr[i+1:]), 10, 64)
	if err != nil || n <= 0 || n > rsMaxObject {
		return 0, false
	}
	return n, true
}

func numChunks(total, chunkSize int64) int64 {
	return (total + chunkSize - 1) / chunkSize
}

// meteredBody stamps the tunnel's byte clock as a chunk body arrives. The snub treats any
// chunk's bytes as progress for the whole tunnel.
type meteredBody struct {
	r io.Reader
	m *tunnelMeter
}

func (b meteredBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if n > 0 && b.m != nil {
		b.m.noteChunkByte(time.Now())
	}
	return n, err
}
