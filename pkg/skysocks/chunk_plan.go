// Package skysocks pkg/skysocks/chunk_plan.go c4-app-proxy — chunk granularity for a
//
// Chunk sizing for range-split downloads and striped uploads. About two chunks per active
// tunnel, at least 1 MiB, with the configured chunk size as the ceiling.
package skysocks

const (
	// rsMinChunkBytes is the smallest planned chunk. Below about 1 MiB the per-chunk stream
	// open, handshake and GET cost more than parallelism gains.
	rsMinChunkBytes = 1 << 20
	// rsChunksPerTunnel is the chunks aimed at each active tunnel. Two keeps a tunnel busy
	// while the previous chunk's tail drains.
	rsChunksPerTunnel = 2
	// rsProbeChunkBytes is chunk0's size, also the size probe and no-split threshold. It is
	// small because it is requested before the total is known.
	rsProbeChunkBytes = 2 << 20
)

// probeChunkBytes returns chunk0's range size, the chunk.probe_bytes knob or a lower
// operator chunk ceiling.
func (c *Client) probeChunkBytes() int64 {
	n := setChunkProbeBytes()
	if ceil := c.rsChunkSize(); ceil > 0 && ceil < n {
		n = ceil
	}
	return n
}

// activeTunnels is how many tunnels can carry a chunk right now — the held
// sessions minus the standby pool. Never less than 1.
func (c *Client) activeTunnels() int {
	held, standby, _, _, _ := c.StandbyPoolState()
	if n := held - standby; n > 0 {
		return n
	}
	return 1
}

// chunkTarget returns total/(chunk.per_tunnel x tunnels), clamped to [chunk.min_bytes,
// ceiling].
func chunkTarget(total int64, tunnels int, ceiling int64) int64 {
	return chunkTargetPer(total, tunnels, ceiling, setChunkPerTunnel())
}

// chunkTargetPer is chunkTarget with the per-tunnel depth supplied, so it is read once per
// download, at admission.
func chunkTargetPer(total int64, tunnels int, ceiling int64, per int) int64 {
	if ceiling <= 0 {
		ceiling = defaultRSChunkSize
	}
	if tunnels < 1 {
		tunnels = 1
	}
	if per < 1 {
		per = rsChunksPerTunnel
	}
	size := total / int64(per*tunnels)
	if floor := setChunkMinBytes(); size < floor {
		size = floor
	}
	if size > ceiling {
		size = ceiling
	}
	return size
}

// evenChunkSize rounds target up so remaining splits into equal chunks, avoiding a tiny
// last chunk that pays a full prelude and holds everything up.
func evenChunkSize(remaining, target int64) int64 {
	if remaining <= 0 || target <= 0 {
		return target
	}
	n := max((remaining+target-1)/target, 1)
	return (remaining + n - 1) / n
}

// planChunkSize is the chunk size after chunk0, from the active tunnel count, dividing the
// remainder evenly.
func (c *Client) planChunkSize(total, chunk0Len int64) int64 {
	ceiling := c.rsChunkSize()
	// The depth is read once here, at the plan: a value that moved mid-object
	// would re-cut chunks the fetches are already addressing by byte offset.
	per := c.tunnelDepth(ceiling, false, setChunkPerTunnel())
	return evenChunkSize(total-chunk0Len, chunkTargetPer(total, c.activeTunnels(), ceiling, per))
}

// planUploadChunk is the striped upload chunk size, planned as for downloads but with no
// probe. It never exceeds ceiling (upload.chunk_bytes).
func planUploadChunk(total int64, tunnels int, ceiling int64) int64 {
	if total <= 0 {
		return ceiling
	}
	return evenChunkSize(total, chunkTarget(total, tunnels, ceiling))
}
