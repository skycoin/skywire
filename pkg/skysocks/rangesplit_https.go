// Package skysocks pkg/skysocks/rangesplit_https.go c4-app-proxy — HTTPS (TLS-terminating)
//
// HTTPS range-splitting by terminating TLS with a leaf from an unconstrained local root.
// Off by default, as that root can forge any host. The origin is still verified.
package skysocks

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/textproto"
	"path/filepath"
	"time"

	"github.com/skycoin/skywire/pkg/skynetca"
)

// mitmCACommonName names the unconstrained root in the browser's cert manager so an
// operator can find (and later remove) exactly what they trusted.
const mitmCACommonName = "Skywire Range-Split MITM CA"

// isPort443 reports whether target ("host:port") is HTTPS.
func isPort443(target string) bool {
	_, port, err := net.SplitHostPort(target)
	if err != nil {
		return false
	}
	return port == "443"
}

// LoadOrCreateMITMCA loads or creates the unconstrained root in dir. Import dir/ca.crt
// into the browser, and dir/ca.key is its private key (0600).
func LoadOrCreateMITMCA(dir string) (*x509.Certificate, skynetca.LeafMinter, error) {
	certPath := filepath.Join(dir, "ca.crt")
	keyPath := filepath.Join(dir, "ca.key")

	cert, key, err := skynetca.LoadCA(certPath, keyPath)
	if err != nil {
		if !errors.Is(errCause(err), fs.ErrNotExist) {
			// A present-but-unreadable CA is a real error — do not silently mint a
			// second root over it.
			return nil, nil, fmt.Errorf("load MITM CA: %w", err)
		}
		cert, key, err = skynetca.GenerateCA(skynetca.CAOptions{
			CommonName:    mitmCACommonName,
			Unconstrained: true,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("generate MITM CA: %w", err)
		}
		if err := skynetca.SaveCA(cert, key, certPath, keyPath); err != nil {
			return nil, nil, fmt.Errorf("save MITM CA: %w", err)
		}
	}
	return cert, newUnconstrainedMinter(cert, key), nil
}

// newUnconstrainedMinter permits any host, since the empty suffix matches every non-empty
// hostname (see CachedMinter.permitted).
func newUnconstrainedMinter(cert *x509.Certificate, key *ecdsa.PrivateKey) skynetca.LeafMinter {
	return skynetca.NewMinter(cert, key, skynetca.LeafOptions{PermittedSuffixes: []string{""}})
}

// errCause unwraps to the innermost error so os.IsNotExist sees the syscall error
// through skynetca's fmt.Errorf wrapping.
func errCause(err error) error {
	for {
		u, ok := err.(interface{ Unwrap() error })
		if !ok || u.Unwrap() == nil {
			return err
		}
		err = u.Unwrap()
	}
}

// mitmCACertPEM returns the PEM encoding of the MITM root, for the operator to
// import into a browser. ok is false when HTTPS range-splitting is not configured.
func (c *Client) mitmCACertPEM() ([]byte, bool) {
	if c.rs.caCert == nil {
		return nil, false
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.rs.caCert.Raw}), true
}

// originTLSConfig is the TLS config for the real origin. It verifies against originRoots
// (nil means system roots), which tests override.
func (c *Client) originTLSConfig(host string) *tls.Config {
	return &tls.Config{
		ServerName: host,
		RootCAs:    c.rs.originRoots,
		MinVersion: tls.VersionTLS12,
	}
}

// serveHTTPSRangeSplit terminates the browser's TLS and splits a suitable GET, else does a
// plaintext MITM splice. It always closes both ends.
func (c *Client) serveHTTPSRangeSplit(conn, stream net.Conn, target string) {
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		host = target
	}

	// 1. Read the exit's SOCKS5 reply (stream is now a raw pipe to host:443) and
	//    relay it to the browser so it proceeds to send its TLS ClientHello.
	_ = stream.SetReadDeadline(time.Now().Add(rsProbeTimeout)) //nolint:errcheck
	reply, err := readSocks5Reply(stream)
	if err != nil {
		closeBoth(conn, stream)
		return
	}
	if _, err := conn.Write(reply); err != nil {
		closeBoth(conn, stream)
		return
	}
	clearDeadlines(conn, stream)

	// 2. Mint a leaf for host. If we cannot (no minter / bad host), fall back to a
	//    verbatim splice: the browser's TLS goes straight to the origin unchanged.
	leaf, err := c.rs.minter.For(host)
	if err != nil {
		if c.appCl != nil {
			c.appCl.Log().Debugf("https range-split: no leaf for %s: %v; splicing", host, err)
		}
		c.splicePrefixed(conn, stream, nil)
		return
	}

	// 3. Terminate the browser TLS and open a verified TLS client to the origin. Either
	// handshake failing is fatal, as we are committed to interposing.
	btls := tls.Server(conn, &tls.Config{
		Certificates: []tls.Certificate{*leaf},
		MinVersion:   tls.VersionTLS12,
	})
	_ = conn.SetDeadline(time.Now().Add(rsProbeTimeout))   //nolint:errcheck
	_ = stream.SetDeadline(time.Now().Add(rsProbeTimeout)) //nolint:errcheck
	if err := btls.Handshake(); err != nil {
		closeBoth(btls, stream)
		return
	}
	otls := tls.Client(stream, c.originTLSConfig(host))
	if err := otls.Handshake(); err != nil {
		if c.appCl != nil {
			c.appCl.Log().Debugf("https range-split: origin %s handshake failed: %v", host, err)
		}
		closeBoth(btls, otls)
		return
	}
	clearDeadlines(conn, stream)

	// 4. Read the browser's first plaintext request. Non-HTTP or non-splittable
	//    traffic becomes a plaintext MITM splice, replaying what we read to the origin.
	reqHead, httpReq, _ := peekRequestHead(btls, rsHeadLimit)
	clearDeadlines(btls)
	if !httpReq {
		c.splicePrefixed(btls, otls, reqHead)
		return
	}
	req, perr := http.ReadRequest(bufio.NewReader(bytes.NewReader(reqHead)))
	if perr != nil || !splittableRequest(req) {
		c.splicePrefixed(btls, otls, reqHead)
		return
	}

	// 5. Drive the split over the terminated browser conn (btls) and origin conn (otls).
	//    drive() owns both ends from here and closes them on every path.
	c.httpsRangeSplitDrive(btls, otls, req, reqHead, host)
}

// httpsRangeSplitDrive probes on otls and reassembles the body onto btls. It owns both and
// closes them. reqHead is the raw request and req its parsed form.
func (c *Client) httpsRangeSplitDrive(btls, otls net.Conn, req *http.Request, reqHead []byte, host string) {
	// Probe: original request + Range: bytes=0-(chunk-1). A non-range origin ignores
	// it and returns its normal 200, kept byte-identical by the relay path below.
	if _, err := otls.Write(injectRange(reqHead, c.probeChunkBytes()-1)); err != nil {
		closeBoth(btls, otls)
		return
	}
	_ = otls.SetReadDeadline(time.Now().Add(setRelayQuietTimeout())) //nolint:errcheck
	br := bufio.NewReader(otls)
	statusLine, err := br.ReadString('\n')
	if err != nil {
		closeBoth(btls, otls)
		return
	}
	if statusCode(statusLine) != 206 {
		// Origin ignored Range (200) or returned redirect/error: relay verbatim so the
		// browser sees exactly what its unmodified GET would have produced.
		if err := relayResponse(btls, otls, br, statusLine, req, setRelayQuietTimeout()); err != nil && c.appCl != nil {
			c.appCl.Log().Debugf("https range-split: %s relay: %v", host, err)
		}
		closeBoth(btls, otls)
		return
	}

	tp := textproto.NewReader(br)
	hdr, err := tp.ReadMIMEHeader()
	if err != nil {
		closeBoth(btls, otls)
		return
	}
	clearDeadlines(otls)
	total, usable := c.probeReplyTotal(hdr)
	if !usable {
		otls.Close() //nolint:errcheck,gosec
		c.spliceWhole(btls, host, 443, reqHead)
		return
	}
	validator := ifRangeValidator(hdr)

	if err := writeSynth200(btls, hdr, total); err != nil {
		closeBoth(btls, otls)
		return
	}

	// Start the remaining chunks NOW, so their streams (and the TLS handshakes
	// behind them) overlap chunk0's delivery to the browser.
	chunk0Len := min(total, c.probeChunkBytes())
	// The object's spread ledger. HTTPS has no endgame, as a duplicate also costs a TLS
	// handshake to the origin and that trade is not measured.
	pl := c.newSpreadPlanner(spreadDown)
	pl.ensureRoutes()

	var pending *chunkFetches
	if total > chunk0Len {
		chunkSize := c.planChunkSize(total, chunk0Len)
		chunks := 1 + numChunks(total-chunk0Len, chunkSize)
		if c.appCl != nil {
			c.appCl.Log().Debugf("https range-split: %s %d bytes → %d chunks of %d bytes × %d streams",
				host, total, chunks, chunkSize, c.chunkAdmission(pl))
		}
		c.rsSplits.Add(1)
		c.rsChunks.Add(uint64(chunks)) //nolint:gosec // chunks>=2 here (total>chunk0Len)
		c.rsBytes.Add(uint64(total))   //nolint:gosec // total>0 checked above
		c.rsActive.Add(1)
		// No progress sink, since fetchChunkTLSRetry restarts a failed chunk from its first byte,
		// so a streamed prefix could not be honored.
		pending = c.startChunkFetchesPlanned(chunk0Len, total, chunkSize, pl, func(start, end int64, _ rsProgress, p chunkPlacement) ([]byte, error) {
			return c.fetchChunkTLSRetry(req, host, validator, start, end, p)
		})
	}

	// chunk0 body straight from the probe response.
	if err := firstChunkRelay(btls, br, otls, chunk0Len, func(start, end int64) ([]byte, error) {
		return c.fetchChunkTLSRetry(req, host, validator, start, end, chunkPlacement{})
	}); err != nil {
		if pending != nil {
			pending.abort()
			c.rsActive.Add(-1)
		}
		closeBoth(btls, otls)
		return
	}
	otls.Close() //nolint:errcheck,gosec // origin stream0 done; remaining chunks use fresh TLS streams
	if pending == nil {
		btls.Close() //nolint:errcheck,gosec
		return
	}

	pending.writeInOrder(btls, func(w net.Conn, start int64) (int64, error) {
		return c.streamTailTLSOnce(w, req, host, validator, start, total, pl)
	})
	c.rsActive.Add(-1)
	c.logSpread("https range-split", host, total, pl)
	btls.Close() //nolint:errcheck,gosec
}

// fetchChunkTLSRetry fetches one byte range over a fresh TLS-to-origin stream,
// redialing on churn — the HTTPS analog of fetchChunkRetry.
func (c *Client) fetchChunkTLSRetry(req *http.Request, host, validator string, start, end int64, p chunkPlacement) ([]byte, error) {
	return retryCounted(func() ([]byte, error) {
		return c.fetchChunkTLS(req, host, validator, start, end, p)
	}, setChunkRetryBudget(), rsChunkRetryBackoff, rsChunkRetryBackoffMax, &c.rsBackoffs)
}

// fetchChunkTLS returns exactly the bytes [start, end] using a ranged GET with If-Range
// over a new exit stream and a verified TLS client to the origin.
func (c *Client) fetchChunkTLS(req *http.Request, host, validator string, start, end int64, p chunkPlacement) (out []byte, err error) {
	size := end - start + 1
	sess, st, err := c.openChunkStreamFor(p, size, pickSibling)
	if err != nil {
		return nil, err
	}
	// A TLS chunk is all-or-nothing, so the reservation is
	// either kept whole or released whole.
	defer func() {
		if err != nil {
			p.pl.settle(sess, size, 0)
		}
	}()
	defer st.Close() //nolint:errcheck,gosec
	g := c.guardTunnel(sess, st)
	defer func() { err = g.err(err) }()

	_ = st.SetDeadline(time.Now().Add(rsProbeTimeout)) //nolint:errcheck
	// Greeting and CONNECT go together. The ClientHello cannot be queued behind them since the
	// origin exists only once the exit has dialed it.
	if err := c.exitConnectPipelined(st, host, 443, nil); err != nil {
		return nil, err
	}
	tconn := tls.Client(st, c.originTLSConfig(host))
	if err := tconn.Handshake(); err != nil {
		return nil, err
	}
	if _, err := tconn.Write(buildRangedGet(req, host, validator, start, end)); err != nil {
		return nil, err
	}
	resp, err := http.ReadResponse(bufio.NewReader(tconn), req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusPartialContent {
		return nil, fmt.Errorf("chunk %d-%d: status %d (validator changed?)", start, end, resp.StatusCode)
	}
	if !contentRangeMatches(textproto.MIMEHeader(resp.Header), start, end) {
		return nil, fmt.Errorf("chunk %d-%d: the origin sent %q", start, end, resp.Header.Get("Content-Range"))
	}
	buf := make([]byte, end-start+1)
	// The deadline above covers the handshake. The body has one that moves with it.
	if _, err := readChunkBody(g.deadliner(st, p.lost), resp.Body, buf, setChunkIdleTimeout()); err != nil {
		return nil, err
	}
	return buf, nil
}

// streamTailTLSOnce is the HTTPS form of streamTailOnce for the sequential rescue. It
// returns the bytes written so the caller resumes from start+written.
func (c *Client) streamTailTLSOnce(w net.Conn, req *http.Request, host, validator string, start, total int64, pl *spreadPlanner) (n int64, err error) {
	sess, st, err := c.openChunkStreamFor(chunkPlacement{pl: pl}, 0, pickLone)
	if err != nil {
		return 0, err
	}
	defer func() { pl.charge(sess, n) }()
	defer st.Close() //nolint:errcheck,gosec
	g := c.guardTunnel(sess, st)
	defer func() { err = g.err(err) }()

	_ = st.SetDeadline(time.Now().Add(rsProbeTimeout)) //nolint:errcheck
	if err := c.exitConnect(st, host, 443); err != nil {
		return 0, err
	}
	tconn := tls.Client(st, c.originTLSConfig(host))
	if err := tconn.Handshake(); err != nil {
		return 0, err
	}
	if _, err := tconn.Write(buildRangedGet(req, host, validator, start, total-1)); err != nil {
		return 0, err
	}
	resp, err := http.ReadResponse(bufio.NewReader(tconn), req)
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

// closeBoth closes two conns, ignoring errors.
func closeBoth(a, b net.Conn) {
	a.Close() //nolint:errcheck,gosec
	b.Close() //nolint:errcheck,gosec
}
