// Package netutil pkg/netutil/join.go c0-com-util
package netutil

import (
	"io"
	"net"
	"sync/atomic"
	"time"
)

// JoinReplyWait is how long Join waits for more of a reply by default.
const JoinReplyWait = 5 * time.Second

// joinCloseWriter is a conn that can end one direction alone, as TCP does.
type joinCloseWriter interface {
	CloseWrite() error
}

// Join copies both ways and closes both at the end. A server without CloseWrite is not told
// that client has finished, so Join waits until it sends nothing for replyWait.
func Join(client, server net.Conn, replyWait time.Duration) (sendErr, replyErr error) {
	if replyWait == 0 { // a negative value has no limit
		replyWait = JoinReplyWait
	}
	send := joinDirection{dst: server, src: client, done: make(chan struct{})}
	reply := joinDirection{dst: client, src: server, done: make(chan struct{})}
	go send.copy()
	go reply.copy()

	select {
	case <-send.done:
		if send.err != nil && !send.refused {
			break // the client is gone and nobody reads the reply
		}
		if cw, ok := server.(joinCloseWriter); ok && send.err == nil && cw.CloseWrite() == nil {
			<-reply.done
		} else {
			reply.wait(replyWait)
		}
	case <-reply.done:
		// Closing a TCP conn with unread input can drop the end of the reply, so let
		// the client close first.
		if cw, ok := client.(joinCloseWriter); ok && reply.err == nil && cw.CloseWrite() == nil {
			send.wait(JoinReplyWait)
		}
	}
	_ = client.Close() //nolint:errcheck,gosec
	_ = server.Close() //nolint:errcheck,gosec
	<-send.done
	<-reply.done
	return send.err, reply.err
}

type joinDirection struct {
	dst, src net.Conn
	done     chan struct{}
	err      error
	refused  bool // dst took no more, so src may still be alive
	bytes    atomic.Int64
	writing  atomic.Bool
}

func (d *joinDirection) copy() {
	defer close(d.done)
	d.err = copyPooled(joinWriter{d}, joinReader{d.src})
}

// joinReader and joinWriter hide ReaderFrom and WriterTo, which would copy without
// counting.
type joinReader struct{ io.Reader }

type joinWriter struct{ d *joinDirection }

func (w joinWriter) Write(p []byte) (int, error) {
	w.d.writing.Store(true)
	n, err := w.d.dst.Write(p)
	w.d.bytes.Add(int64(n))
	w.d.writing.Store(false)
	w.d.refused = err != nil
	return n, err
}

// wait returns when d ends or has copied nothing for idle.
func (d *joinDirection) wait(idle time.Duration) {
	if idle < 0 {
		<-d.done
		return
	}
	for {
		before := d.bytes.Load()
		select {
		case <-d.done:
			return
		case <-time.After(idle):
		}
		// A receiver that is slow to read is not an idle sender.
		if d.bytes.Load() == before && !d.writing.Load() {
			return
		}
	}
}
