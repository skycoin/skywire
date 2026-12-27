// Package api pkg/deployment/sd/api/cxo_replace_test.go c3-net-discovery
package api

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/servicedisc"
)

// The feed follows the store: an expired visor leaves it, one that registered while the
// store was read stays, and LAN addresses are not published unless the visor shows them.
func TestFeedFollowsTheStore(t *testing.T) {
	_, sk := cipher.GenerateKeyPair()
	pub, err := treestore.NewWithTCP("127.0.0.1:0", sk, treestore.PubConfig{InMemoryDB: true})
	require.NoError(t, err)
	p := &ServicesCXOPublisher{pub: pub, log: logging.MustGetLogger("t"), events: make(chan func(), 8), done: make(chan struct{}),
		state: map[string]map[cipher.PubKey][]byte{}, putAt: map[string]map[cipher.PubKey]time.Time{}}
	entry := func() servicedisc.Service {
		pk, _ := cipher.GenerateKeyPair()
		return servicedisc.Service{Addr: servicedisc.NewSWAddr(pk, 3), Type: servicedisc.ServiceTypeVPN, LocalIPs: []string{"192.168.1.2"}}
	}
	feed := func() map[string]servicedisc.Service {
		for len(p.events) > 0 {
			(<-p.events)()
		}
		out := map[string]servicedisc.Service{}
		if len(p.state[servicedisc.ServiceTypeVPN]) == 0 {
			return out
		}
		_, payload, ok := cxoutils.UnframeGzip(encodeServicesBatch(p.state[servicedisc.ServiceTypeVPN]))
		require.True(t, ok)
		var list []servicedisc.Service
		require.NoError(t, json.Unmarshal(payload, &list))
		for _, s := range list {
			require.Empty(t, s.LocalIPs)
			out[s.Addr.PubKey().Hex()] = s
		}
		return out
	}
	gone, stays, fresh := entry(), entry(), entry()
	p.PutEntry(&gone)
	p.PutEntry(&stays)
	require.Len(t, feed(), 2)
	time.Sleep(time.Millisecond)
	readAt := time.Now()
	p.PutEntry(&fresh)
	p.ReplaceType(servicedisc.ServiceTypeVPN, []servicedisc.Service{stays}, readAt)
	got := feed()
	require.Len(t, got, 2)
	require.NotContains(t, got, gone.Addr.PubKey().Hex())
	require.Contains(t, got, fresh.Addr.PubKey().Hex())

	time.Sleep(time.Millisecond)
	p.ReplaceType(servicedisc.ServiceTypeVPN, nil, time.Now())
	require.Empty(t, feed())
}
