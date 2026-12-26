// Package visor pkg/visor/svc_fetch_cache.go c3-vis-core
package visor

import (
	"context"
	"sync"
	"time"
)

// svcFetchCache holds recent service-discovery replies and runs one fetch at a time per key,
// because a fetch over dmsg can take ten seconds or more. The zero value is ready to use.
type svcFetchCache struct {
	mu       sync.Mutex
	entries  map[string]svcFetchEntry
	inflight map[string]chan struct{}
}

type svcFetchEntry struct {
	body []byte
	at   time.Time
}

// get returns the fresh cached body or runs fetch, one at a time per key with shared result.
// A failed fetch returns a stale copy, if within svcFetchStaleFor, instead of the error.
func (c *svcFetchCache) get(ctx context.Context, key string, fetch func() ([]byte, error)) ([]byte, error) {
	for {
		c.mu.Lock()
		if e, ok := c.entries[key]; ok && time.Since(e.at) < svcFetchFreshFor {
			c.mu.Unlock()
			return e.body, nil
		}
		wait := c.inflight[key]
		if wait == nil {
			break
		}
		c.mu.Unlock()
		// Another caller is fetching this list; its result is ours too.
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	done := make(chan struct{})
	if c.inflight == nil {
		c.inflight = make(map[string]chan struct{})
	}
	c.inflight[key] = done
	c.mu.Unlock()

	body, err := fetch()

	c.mu.Lock()
	delete(c.inflight, key)
	if err == nil {
		if c.entries == nil {
			c.entries = make(map[string]svcFetchEntry)
		}
		c.entries[key] = svcFetchEntry{body: body, at: time.Now()}
	} else if e, ok := c.entries[key]; ok && time.Since(e.at) < svcFetchStaleFor {
		body, err = e.body, nil
	}
	c.mu.Unlock()
	close(done)
	return body, err
}
