// Package api pkg/deployment/ar/api/dial_assist_log.go c3-net-discovery
//
// Rate accounting for SUDPH dial-assist skipped because the peer is not connected, which
// is routine. Aggregating keeps the rate without a log line per attempt.
package api

import (
	"bytes"
	"cmp"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
)

// dialAssistSummaryInterval is the window over which skipped dial-assist
// requests are counted before one summary line is emitted.
const dialAssistSummaryInterval = time.Minute

// dialAssistTopPeers is how many of the worst offenders the summary names.
const dialAssistTopPeers = 5

// dialAssistFailures counts skipped dial-assists and returns a summary each interval.
// The next failure closes the window, so there is no timer goroutine.
type dialAssistFailures struct {
	mu       sync.Mutex
	interval time.Duration
	since    time.Time
	count    int
	peers    map[cipher.PubKey]int
}

// dialAssistSummary is one closed window's worth of skipped dial-assists.
type dialAssistSummary struct {
	// Window is the elapsed time the counts cover.
	Window time.Duration
	// Count is the number of skipped dial-assist requests.
	Count int
	// Peers is the number of distinct peers they were addressed to.
	Peers int
	// TopPeers names the worst offenders as "<pk>=<count>", full keys.
	TopPeers []string
}

func newDialAssistFailures(interval time.Duration) *dialAssistFailures {
	return &dialAssistFailures{
		interval: interval,
		peers:    make(map[cipher.PubKey]int),
	}
}

// record notes one skipped dial-assist for peer. It returns a summary of the
// window that just closed, or nil when the window is still open.
func (d *dialAssistFailures) record(now time.Time, peer cipher.PubKey) *dialAssistSummary {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.since.IsZero() {
		d.since = now
	}
	d.count++
	d.peers[peer]++

	if now.Sub(d.since) < d.interval {
		return nil
	}

	summary := &dialAssistSummary{
		Window:   now.Sub(d.since),
		Count:    d.count,
		Peers:    len(d.peers),
		TopPeers: topPeers(d.peers, dialAssistTopPeers),
	}

	d.since = now
	d.count = 0
	d.peers = make(map[cipher.PubKey]int)

	return summary
}

// topPeers renders the n highest counts as "<pk>=<count>". Keys are never abbreviated
// so an operator can paste one into `skywire cli`.
func topPeers(counts map[cipher.PubKey]int, n int) []string {
	type entry struct {
		pk cipher.PubKey
		n  int
	}
	entries := make([]entry, 0, len(counts))
	for pk, c := range counts {
		entries = append(entries, entry{pk: pk, n: c})
	}
	slices.SortFunc(entries, func(a, b entry) int {
		return cmp.Or(
			cmp.Compare(b.n, a.n),
			bytes.Compare(a.pk[:], b.pk[:]),
		)
	})
	if len(entries) > n {
		entries = entries[:n]
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.pk.Hex()+"="+strconv.Itoa(e.n))
	}
	return out
}
