// Package router pkg/router/router_forward.go c2-net-routing
//
// Transit write path. Each next-hop transport has a bounded queue and writer, so one stuck
// peer drops its own frames, not stalls the inbound loop.
package router

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/router/routersettings"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
)

// The named drop reasons. They are counter names, not free text: a bench run
// greps for them and `visor state --select diag` reports them per transport.
const (
	forwardDropQueueFull    = "forward_drop_queue_full"
	forwardDropWriteTimeout = "forward_drop_write_timeout"
	forwardDropWriteError   = "forward_drop_write_error"
)

// MuxEventForwardDrops is recorded once per forward.drop_event_window per next-hop
// transport losing transit frames (LegIndex -1).
const MuxEventForwardDrops = "forward_drops"

// forwardTable holds one writer per next-hop transport. Zero value ready: a
// router built by a test never pays for the map.
type forwardTable struct {
	mu sync.Mutex
	m  map[uuid.UUID]*forwardWriter
}

// forwardFrame is one relayed frame plus the rule whose activity it refreshes
// once it is actually on the wire.
type forwardFrame struct {
	tp  *transport.ManagedTransport
	p   routing.Packet
	key routing.RouteID
}

// forwardWriter is one next-hop transport's queue and writer goroutine. Counters are atomic
// so IntakeStats skips the table lock.
type forwardWriter struct {
	r      *router
	tpID   uuid.UUID
	tpType string
	remote cipher.PubKey
	ch     chan forwardFrame

	queuedBytes       atomic.Int64
	sent              atomic.Uint64
	dropQueueFull     atomic.Uint64
	dropWriteTimeout  atomic.Uint64
	dropWriteError    atomic.Uint64
	lastEventUnixNano atomic.Int64
}

// forwardWrite queues a relayed frame and never blocks. Drops are counted and not logged per
// packet.
func (r *router) forwardWrite(tp *transport.ManagedTransport, p routing.Packet, key routing.RouteID) {
	w := r.forward.enqueue(r, tp, forwardFrame{tp: tp, p: p, key: key})
	if w == nil {
		return
	}
	n := w.dropQueueFull.Add(1)
	w.noteDrops(forwardDropQueueFull, fmt.Sprintf("%d frames queued and undrained", n))
}

// enqueue does a non-blocking send under the table lock so a writer cannot retire meanwhile.
// It returns the refusing writer, nil on success.
func (t *forwardTable) enqueue(r *router, tp *transport.ManagedTransport, f forwardFrame) *forwardWriter {
	t.mu.Lock()
	if t.m == nil {
		t.m = make(map[uuid.UUID]*forwardWriter)
	}
	id := tp.Entry.ID
	w, ok := t.m[id]
	if !ok {
		depth := max(routersettings.ForwardQueueDepth.Int(), 1)
		w = &forwardWriter{
			r:      r,
			tpID:   id,
			tpType: string(tp.Entry.Type),
			remote: tp.Remote(),
			ch:     make(chan forwardFrame, depth),
		}
		t.m[id] = w
		go w.serve()
	}
	// forward.queue_bytes bounds heap use, since queue_depth counts frames. 0 (default) means
	// no byte bound.
	n := int64(len(f.p))
	if max := routersettings.ForwardQueueBytes.Bytes(); max > 0 && w.queuedBytes.Load()+n > max {
		t.mu.Unlock()
		return w
	}
	select {
	case w.ch <- f:
		w.queuedBytes.Add(n)
		t.mu.Unlock()
		return nil
	default:
		t.mu.Unlock()
		return w
	}
}

// retireIfIdle removes an empty writer under enqueue's lock, so no frame is left in it.
func (t *forwardTable) retireIfIdle(w *forwardWriter) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(w.ch) > 0 {
		return false
	}
	if t.m[w.tpID] == w {
		delete(t.m, w.tpID)
	}
	return true
}

// snapshot is the per-transport view IntakeStats reports.
func (t *forwardTable) snapshot() []ForwardQueue {
	t.mu.Lock()
	ws := make([]*forwardWriter, 0, len(t.m))
	for _, w := range t.m {
		ws = append(ws, w)
	}
	t.mu.Unlock()
	out := make([]ForwardQueue, 0, len(ws))
	for _, w := range ws {
		out = append(out, ForwardQueue{
			TpID:              w.tpID,
			TpType:            w.tpType,
			Remote:            w.remote,
			Queue:             len(w.ch),
			Capacity:          cap(w.ch),
			QueuedBytes:       w.queuedBytes.Load(),
			Sent:              w.sent.Load(),
			DropsQueueFull:    w.dropQueueFull.Load(),
			DropsWriteTimeout: w.dropWriteTimeout.Load(),
			DropsWriteError:   w.dropWriteError.Load(),
		})
	}
	return out
}

// serve drains the queue, one frame at a time, for as long as the transport
// keeps relaying.
func (w *forwardWriter) serve() {
	for {
		// A fresh timer per wait, so a live change to forward.writer_idle
		// applies to the next one.
		idle := time.NewTimer(routersettings.ForwardWriterIdle.Duration())
		select {
		case <-w.r.done:
			idle.Stop()
			return
		case f := <-w.ch:
			idle.Stop()
			w.queuedBytes.Add(-int64(len(f.p)))
			w.write(f)
		case <-idle.C:
			if w.r.forward.retireIfIdle(w) {
				return
			}
		}
	}
}

// write sends one frame under forward.write_timeout, so a stuck peer costs only this
// goroutine.
func (w *forwardWriter) write(f forwardFrame) {
	ctx, cancel := context.WithTimeout(context.Background(), routersettings.ForwardWriteTimeout.Duration())
	err := f.tp.WritePacket(ctx, f.p)
	timedOut := ctx.Err() != nil
	cancel()
	if err != nil {
		if timedOut {
			n := w.dropWriteTimeout.Add(1)
			w.noteDrops(forwardDropWriteTimeout, fmt.Sprintf("%d writes hit forward.write_timeout (%v)",
				n, routersettings.ForwardWriteTimeout.Duration()))
			return
		}
		n := w.dropWriteError.Add(1)
		w.noteDrops(forwardDropWriteError, fmt.Sprintf("%d writes failed, last: %v", n, err))
		return
	}
	w.sent.Add(1)
	// Refresh rule activity once the frame is actually on the wire.
	if err := w.r.UpdateRuleActivity(f.key); err != nil && w.r.logger != nil {
		w.r.logger.Debugf("Failed to update activity for forwarded rule with route ID %d: %v", f.key, err)
	}
}

// noteDrops records at most one forward_drops event per transport per
// forward.drop_event_window.
func (w *forwardWriter) noteDrops(reason, detail string) {
	window := routersettings.ForwardDropEventWindow.Duration()
	now := time.Now()
	last := w.lastEventUnixNano.Load()
	if last != 0 && now.Sub(time.Unix(0, last)) < window {
		return
	}
	if !w.lastEventUnixNano.CompareAndSwap(last, now.UnixNano()) {
		return
	}
	if w.r.logger != nil {
		w.r.logger.WithField("tp_id", w.tpID).WithField("remote_pk", w.remote).
			WithField("reason", reason).
			Warnf("Dropping transit frames for a next hop that is not draining: %s", detail)
	}
	w.r.muxEvents.add(MuxEvent{
		At:       now,
		Event:    MuxEventForwardDrops,
		By:       MuxByLocal,
		LegIndex: -1,
		TpID:     w.tpID,
		TpType:   w.tpType,
		Remote:   w.remote,
		Reason:   reason + ": " + detail,
	})
}
