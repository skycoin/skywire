// Package skysocks pkg/skysocks/pool_auto.go c4-app-proxy
//
// Auto-sizing of the standby pool (--standby-pool -1), which follows the visor's count of
// disjoint routes to the exit and never passes pool.size_cap.
package skysocks

// poolCeilingLocked is how many tunnels the pool may hold right now, active
// ones included. 0 disables the pool. Callers hold c.redialMu.
func (c *Client) poolCeilingLocked() int {
	if !c.poolAuto {
		return c.poolMax
	}
	limit := setPoolSizeCap()
	if c.poolRouteBound > 0 && c.poolRouteBound < limit {
		return c.poolRouteBound
	}
	return limit
}

// applyRouteBound sets the visor's disjoint-route count, where 0 (not counted yet) keeps
// the old one. A count that raises the ceiling re-arms a settled fill.
func (c *Client) applyRouteBound(n int) {
	if n <= 0 {
		return
	}
	c.redialMu.Lock()
	before := c.poolCeilingLocked()
	c.poolRouteBound = n
	raised := c.poolAuto && c.poolCeilingLocked() > before
	c.redialMu.Unlock()
	if raised {
		c.armPoolFillAfter(0)
	}
}
