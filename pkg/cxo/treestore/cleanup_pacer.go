// Package treestore pkg/cxo/treestore/cleanup_pacer.go c2-net-cxo
package treestore

import "time"

// cleanupDutyFactor limits cleanup sweeps to about 1/N of the time. After a sweep of T,
// the next nudged one waits until N*T after it started. The forced sweep is not paced.
const cleanupDutyFactor = 20

// cleanupPacer remembers when the last sweep started and how long it took.
type cleanupPacer struct {
	lastStart time.Time
	lastTook  time.Duration
}

// ran records a completed sweep.
func (c *cleanupPacer) ran(start time.Time, took time.Duration) {
	c.lastStart, c.lastTook = start, took
}

// holdFor returns how much longer a nudge arriving at now must wait before
// the next sweep may start; zero means run now.
func (c *cleanupPacer) holdFor(now time.Time) time.Duration {
	if c.lastStart.IsZero() {
		return 0
	}
	next := c.lastStart.Add(c.lastTook * cleanupDutyFactor)
	if d := next.Sub(now); d > 0 {
		return d
	}
	return 0
}
