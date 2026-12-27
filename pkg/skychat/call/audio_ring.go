// Package call pkg/skychat/call/audio_ring.go c3-app-chat
//
// sampleRing is the bounded int16 FIFO of all audio backends. It has no build constraint,
// since the Bridge has none.
package call

import "sync"

// sampleRing drops the oldest samples on overflow. popSilence never blocks and pads with
// silence, or a quiet side trips the peer's dmsg idle read timeout.
type sampleRing struct {
	mu  sync.Mutex
	buf []int16
	max int
}

func newSampleRing(max int) *sampleRing { return &sampleRing{max: max} }

func (r *sampleRing) push(s []int16) {
	r.mu.Lock()
	r.buf = append(r.buf, s...)
	if len(r.buf) > r.max {
		r.buf = append(r.buf[:0], r.buf[len(r.buf)-r.max:]...)
	}
	r.mu.Unlock()
}

// popSilence fills dst with whatever is buffered, padding the tail with silence,
// never blocking.
func (r *sampleRing) popSilence(dst []int16) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.drainLocked(dst)
}

func (r *sampleRing) drainLocked(dst []int16) int {
	n := copy(dst, r.buf)
	r.buf = append(r.buf[:0], r.buf[n:]...)
	for i := n; i < len(dst); i++ {
		dst[i] = 0
	}
	return len(dst)
}

// close releases the buffer; a source's Read simply returns silence afterward.
func (r *sampleRing) close() {
	r.mu.Lock()
	r.buf = nil
	r.mu.Unlock()
}
