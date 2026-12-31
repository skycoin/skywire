// Package skysocks pkg/skysocks/exit_open_hedge.go c4-app-proxy
package skysocks

import (
	"net"
	"time"

	"github.com/0magnet/yamux"
)

// exitOpenHedgeAfter is how long the exit may leave an open unanswered before a second tunnel
// is tried too. A healthy exit answers in one round trip.
const exitOpenHedgeAfter = time.Second

type exitOpenResult struct {
	stream net.Conn
	err    error
}

// openExitHedged opens br on stream, and also on another tunnel when the first stays silent or
// fails. It returns the stream that answered first. No page data is sent before that.
func (c *Client) openExitHedged(stream net.Conn, br browserRequest) (net.Conn, error) {
	started := time.Now()
	// Buffered for both opens, so the slower one never blocks after the return.
	results := make(chan exitOpenResult, 2)
	open := func(s net.Conn) {
		results <- exitOpenResult{s, c.openExitPipelined(s, br.greeting, br.req)}
	}
	go open(stream)

	hedge := time.NewTimer(c.exitOpenHedgeDelay(stream))
	defer hedge.Stop()
	var second net.Conn
	tried, pending := false, 1
	trySecond := func() {
		if tried {
			return
		}
		tried = true
		if second = c.openStreamBeside(sessionOf(stream)); second != nil {
			pending++
			go open(second)
		}
	}
	for {
		select {
		case <-hedge.C:
			c.benchSilent(stream, started)
			trySecond()
		case r := <-results:
			pending--
			if r.err == nil {
				// Closing the other stream ends its open, or the exit's connection if it won late.
				if other := second; other != nil {
					if r.stream == second {
						other = stream
					}
					other.Close() //nolint:errcheck,gosec
				}
				return r.stream, nil
			}
			r.stream.Close() //nolint:errcheck,gosec
			trySecond()
			if pending == 0 {
				return nil, r.err
			}
		}
	}
}

// exitOpenHedgeDelay is exitOpenHedgeAfter, or longer on a tunnel with a long round trip.
func (c *Client) exitOpenHedgeDelay(stream net.Conn) time.Duration {
	delay := exitOpenHedgeAfter
	if m, _ := c.tunnelOf(stream); m != nil {
		if rtt, ok := m.rtt(); ok {
			delay = max(delay, time.Duration(float64(setExitOpenRTTFactor())*rtt*float64(time.Millisecond)))
		}
	}
	return delay
}

// benchSilent benches the stream's tunnel when it has received nothing since started. A tunnel
// that is only slow still receives.
func (c *Client) benchSilent(stream net.Conn, started time.Time) {
	m, _ := c.tunnelOf(stream)
	if m == nil || c.lastRecvTime(sessionOf(stream)).After(started) {
		return
	}
	m.bench(time.Now())
}

// openStreamBeside opens a stream on the best live tunnel other than used, an active one before
// a standby. It returns nil when there is none.
func (c *Client) openStreamBeside(used *yamux.Session) net.Conn {
	now := time.Now()
	c.sessionsMu.Lock()
	var best *yamux.Session
	bestStandby, bestScore := false, 0.0
	for _, s := range c.sessions {
		if s == nil || s == used || s.IsClosed() {
			continue
		}
		m := c.recvStamp[s]
		if m == nil || m.onBench(now) || m.snubSitOut() {
			continue
		}
		rtt, ok := m.rtt()
		if !ok {
			continue // never answered a ping, so nothing says it works
		}
		standby, score := c.standby[s], rtt*float64(s.NumStreams()+1)
		if best == nil || (bestStandby && !standby) || (bestStandby == standby && score < bestScore) {
			best, bestStandby, bestScore = s, standby, score
		}
	}
	c.sessionsMu.Unlock()
	if best == nil {
		return nil
	}
	st, err := best.Open()
	if err != nil {
		return nil
	}
	return st
}
