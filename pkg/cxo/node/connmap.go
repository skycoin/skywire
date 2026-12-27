// Package node pkg/cxo/node/connmap.go c2-net-cxo
//
// Sharded connection maps, so that accept, init and remove for different peers do not
// serialize on one mutex. Atomic counts keep cap checks lock-free.

package node

import (
	"sync"
	"sync/atomic"

	"github.com/skycoin/skycoin/src/cipher"
)

// connMapShards is the shard count. It scales with peers rather than CPUs, and must be a
// power of two so the modulo becomes a mask.
const connMapShards = 32

// addrShardIndex hashes an address to a shard with an inline djb2, to avoid allocating
// in the accept hot path.
func addrShardIndex(addr string) uint32 {
	var h uint32 = 5381
	for i := 0; i < len(addr); i++ {
		h = h*33 + uint32(addr[i])
	}
	return h & (connMapShards - 1)
}

// pkShardIndex uses the first 4 bytes of the pubkey, which are already uniformly random.
func pkShardIndex(pk cipher.PubKey) uint32 {
	return (uint32(pk[0])<<24 | uint32(pk[1])<<16 | uint32(pk[2])<<8 | uint32(pk[3])) & (connMapShards - 1)
}

// addrConnShard holds pending and active conns under one mutex, so lookup-then-insert is
// one lock acquire.
type addrConnShard struct {
	mu      sync.Mutex
	pending map[string]*Conn
	active  map[string]*Conn
}

// addrConnMap replaces Node.pendConns + Node.addrToConn. Sharded by
// remote address; per-shard mutex; atomic counters for cap reads.
type addrConnMap struct {
	shards      [connMapShards]addrConnShard
	pendCount   atomic.Int64
	activeCount atomic.Int64
}

func newAddrConnMap() *addrConnMap {
	m := &addrConnMap{}
	for i := range m.shards {
		m.shards[i].pending = make(map[string]*Conn)
		m.shards[i].active = make(map[string]*Conn)
	}
	return m
}

func (m *addrConnMap) shardFor(addr string) *addrConnShard {
	return &m.shards[addrShardIndex(addr)]
}

// reservePending returns the existing conn for addr or inserts c as pending. capCheck,
// if set, runs under the shard lock and can veto the insert.
func (m *addrConnMap) reservePending(addr string, c *Conn, capCheck func() error) (existing *Conn, pending, created bool, err error) {
	s := m.shardFor(addr)
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.active[addr]; ok {
		return e, false, false, nil
	}
	if e, ok := s.pending[addr]; ok {
		return e, true, false, nil
	}
	if capCheck != nil {
		if err := capCheck(); err != nil {
			return nil, false, false, err
		}
	}
	s.pending[addr] = c
	m.pendCount.Add(1)
	return nil, false, true, nil
}

// promote moves addr's pending entry to active only if it holds c, so an evicted Conn
// cannot overwrite a live one.
func (m *addrConnMap) promote(addr string, c *Conn) {
	s := m.shardFor(addr)
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.pending[addr]; ok && existing == c {
		delete(s.pending, addr)
		m.pendCount.Add(-1)
	}
	if _, ok := s.active[addr]; !ok {
		m.activeCount.Add(1)
	}
	s.active[addr] = c
}

// removePending deletes the pending entry for addr if it points at
// c. Identity-checked — same reason as promote.
func (m *addrConnMap) removePending(addr string, c *Conn) {
	s := m.shardFor(addr)
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.pending[addr]; ok && existing == c {
		delete(s.pending, addr)
		m.pendCount.Add(-1)
	}
}

// removeActive deletes addr's active entry only if it is c, so an evicted Conn cannot
// remove its replacement.
func (m *addrConnMap) removeActive(addr string, c *Conn) {
	s := m.shardFor(addr)
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.active[addr]; ok && existing == c {
		delete(s.active, addr)
		m.activeCount.Add(-1)
	}
}

func (m *addrConnMap) pendingLen() int { return int(m.pendCount.Load()) }
func (m *addrConnMap) activeLen() int  { return int(m.activeCount.Load()) }

// rangeActive calls fn for each active Conn outside the shard lock, so a slow fn cannot
// stall accepts.
func (m *addrConnMap) rangeActive(fn func(*Conn)) {
	for i := range m.shards {
		s := &m.shards[i]
		s.mu.Lock()
		snap := make([]*Conn, 0, len(s.active))
		for _, c := range s.active {
			snap = append(snap, c)
		}
		s.mu.Unlock()
		for _, c := range snap {
			fn(c)
		}
	}
}

// closePending closes every pending Conn. Used by Node.Close.
func (m *addrConnMap) closePending() {
	for i := range m.shards {
		s := &m.shards[i]
		s.mu.Lock()
		snap := make([]*Conn, 0, len(s.pending))
		for _, c := range s.pending {
			snap = append(snap, c)
		}
		s.mu.Unlock()
		for _, c := range snap {
			c.Close() //nolint:errcheck,gosec
		}
	}
}

// pkConnShard mirrors addrConnShard but keyed by cipher.PubKey.
type pkConnShard struct {
	mu sync.Mutex
	m  map[cipher.PubKey]*Conn
}

// pkConnMap replaces Node.pkToConn. Sharded by peer pubkey.
type pkConnMap struct {
	shards [connMapShards]pkConnShard
}

func newPkConnMap() *pkConnMap {
	m := &pkConnMap{}
	for i := range m.shards {
		m.shards[i].m = make(map[cipher.PubKey]*Conn)
	}
	return m
}

func (m *pkConnMap) shardFor(pk cipher.PubKey) *pkConnShard {
	return &m.shards[pkShardIndex(pk)]
}

func (m *pkConnMap) set(pk cipher.PubKey, c *Conn) {
	s := m.shardFor(pk)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[pk] = c
}

func (m *pkConnMap) get(pk cipher.PubKey) (*Conn, bool) {
	s := m.shardFor(pk)
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.m[pk]
	return c, ok
}

// remove deletes pk → c if the slot currently holds c. Identity-
// checked for the same evict-then-replace race as addrConnMap.
func (m *pkConnMap) remove(pk cipher.PubKey, c *Conn) {
	s := m.shardFor(pk)
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.m[pk]; ok && existing == c {
		delete(s.m, pk)
	}
}

// closeAll closes every Conn in the map. Used by Node.Close.
func (m *pkConnMap) closeAll() {
	for i := range m.shards {
		s := &m.shards[i]
		s.mu.Lock()
		snap := make([]*Conn, 0, len(s.m))
		for _, c := range s.m {
			snap = append(snap, c)
		}
		s.mu.Unlock()
		for _, c := range snap {
			c.Close() //nolint:errcheck,gosec
		}
	}
}
