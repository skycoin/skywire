// Package visor pkg/visor/forward_peers.go c3-vis-core
package visor

import (
	"cmp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// forwardPeersMax bounds the keys remembered per forwarded port.
const forwardPeersMax = 256

// forwardPeers records which keys use each forwarded port. It is kept in
// memory only. The zero value is ready to use.
type forwardPeers struct {
	mu    sync.Mutex
	ports map[int]map[cipher.PubKey]*visorapi.ForwardedPortPeer
}

// opened counts a connection of pk to port and returns what ends it.
func (f *forwardPeers) opened(port int, pk cipher.PubKey) (closed func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ports == nil {
		f.ports = make(map[int]map[cipher.PubKey]*visorapi.ForwardedPortPeer)
	}
	peers := f.ports[port]
	if peers == nil {
		peers = make(map[cipher.PubKey]*visorapi.ForwardedPortPeer)
		f.ports[port] = peers
	}
	p := peers[pk]
	if p == nil {
		if len(peers) >= forwardPeersMax {
			forwardPeersEvict(peers)
		}
		p = &visorapi.ForwardedPortPeer{PK: pk}
		peers[pk] = p
	}
	p.Conns++
	p.LastSeen = time.Now()
	return sync.OnceFunc(func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		p.Conns--
		p.LastSeen = time.Now()
	})
}

// forwardPeersEvict drops the key without a connection seen longest ago.
func forwardPeersEvict(peers map[cipher.PubKey]*visorapi.ForwardedPortPeer) {
	var oldest *visorapi.ForwardedPortPeer
	for _, p := range peers {
		if p.Conns == 0 && (oldest == nil || p.LastSeen.Before(oldest.LastSeen)) {
			oldest = p
		}
	}
	if oldest != nil {
		delete(peers, oldest.PK)
	}
}

// list returns port's peers, connected ones first, then the last seen.
func (f *forwardPeers) list(port int) []visorapi.ForwardedPortPeer {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []visorapi.ForwardedPortPeer
	for _, p := range f.ports[port] {
		out = append(out, *p)
	}
	slices.SortFunc(out, func(a, b visorapi.ForwardedPortPeer) int {
		return cmp.Or(cmp.Compare(min(b.Conns, 1), min(a.Conns, 1)), b.LastSeen.Compare(a.LastSeen), strings.Compare(a.PK.Hex(), b.PK.Hex()))
	})
	return out
}

// forget drops what is known about port.
func (f *forwardPeers) forget(port int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.ports, port)
}
