// Package router pkg/router/fec_flush.go c2-net-routing — idle-flush policy for the packet-mux
//
// FEC tail flush (#4270). A partial last block gets no repair, so after idle the sender
// fills it with empty frames, which the receiver filters out, with no wire change.
package router

import "time"

// fecDefaultIdleFlush is the idle gap before a partial block is flushed, well above normal
// frame spacing so a bursty stream is not cut mid-block.
const fecDefaultIdleFlush = 50 * time.Millisecond

// hasPartialBlock reports whether a block is currently mid-fill (1..K-1 slots),
// i.e. whether there is a tail for the flush to protect. Cheap; safe to poll.
func (s *fecStriper) hasPartialBlock() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.filled > 0 && s.filled < s.k
}

// fecShouldFlush reports whether a pending block has been idle at least idle. idle<=0
// disables it. It takes now so it is deterministic in tests.
func fecShouldFlush(now, lastAdd time.Time, idle time.Duration, pending bool) bool {
	if !pending || idle <= 0 {
		return false
	}
	return now.Sub(lastAdd) >= idle
}
