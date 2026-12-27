// Package skysocks pkg/skysocks/rangesplit_first.go c4-app-proxy
package skysocks

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"strings"
	"time"
)

// contentRangeMatches reports whether a 206 carries the bytes start to end.
func contentRangeMatches(hdr textproto.MIMEHeader, start, end int64) bool {
	var first, last int64
	n, err := fmt.Sscanf(strings.ToLower(hdr.Get("Content-Range")), "bytes %d-%d/", &first, &last)
	return n == 2 && err == nil && first == start && last == end
}

// probeReplyTotal returns the object's size when the reply to the range probe can
// be the first chunk as it is. A chunked one has its chunk sizes in the body.
func (c *Client) probeReplyTotal(hdr textproto.MIMEHeader) (int64, bool) {
	total, ok := parseContentRangeTotal(hdr.Get("Content-Range"))
	if !ok || hdr.Get("Transfer-Encoding") != "" {
		return 0, false
	}
	return total, contentRangeMatches(hdr, 0, min(total, c.probeChunkBytes())-1)
}

// spliceWhole sends the browser's own request again on a new stream, for an origin
// whose 206 cannot be used. Nothing has been written to the browser yet.
func (c *Client) spliceWhole(conn net.Conn, host string, port int, reqHead []byte) {
	st, err := c.requestStream(host, port, reqHead)
	if err != nil {
		writeBadGateway(conn, err)
		conn.Close() //nolint:errcheck,gosec
		return
	}
	c.splicePrefixed(conn, st, nil)
}

// requestStream opens a stream to the origin and sends reqHead, over TLS on 443.
func (c *Client) requestStream(host string, port int, reqHead []byte) (net.Conn, error) {
	_, st, err := c.openChunkStream()
	if err != nil {
		return nil, err
	}
	_ = st.SetDeadline(time.Now().Add(rsProbeTimeout)) //nolint:errcheck
	out := st
	if port == 443 {
		if err = c.exitConnectPipelined(st, host, port, nil); err == nil {
			out = tls.Client(st, c.originTLSConfig(host))
			_, err = out.Write(reqHead)
		}
	} else {
		err = c.exitConnectPipelined(st, host, port, reqHead)
	}
	if err != nil {
		st.Close() //nolint:errcheck,gosec
		return nil, err
	}
	clearDeadlines(st)
	return out, nil
}

// firstChunkRelay copies the probe's body to the browser. When its stream stalls or
// breaks, fetch gets the bytes that are missing.
func firstChunkRelay(conn net.Conn, body io.Reader, stream net.Conn, size int64, fetch func(start, end int64) ([]byte, error)) error {
	w := &writeErrorKeeper{Writer: conn}
	n, err := copyWithIdleTimeout(w, body, stream, size, setChunkIdleTimeout())
	if err == nil || w.err != nil {
		return err
	}
	rest, err := fetch(n, size-1)
	if err != nil {
		return err
	}
	_, err = conn.Write(rest)
	return err
}

// writeErrorKeeper tells a failed write from a failed read in a copy.
type writeErrorKeeper struct {
	io.Writer
	err error
}

func (w *writeErrorKeeper) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if err != nil {
		w.err = err
	}
	return n, err
}
