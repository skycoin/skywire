package visor

import (
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

func TestUDPPeerAllowed(t *testing.T) {
	listed, _ := cipher.GenerateKeyPair()
	other, _ := cipher.GenerateKeyPair()
	whitelist := []cipher.PubKey{listed}
	require.True(t, udpPeerAllowed(nil, routing.Addr{PubKey: other}))
	require.True(t, udpPeerAllowed(whitelist, routing.Addr{PubKey: listed}))
	require.False(t, udpPeerAllowed(whitelist, routing.Addr{PubKey: other}))
	require.False(t, udpPeerAllowed(whitelist, &net.UDPAddr{}))
}

// TestSilentForwardClosed checks that a peer that never names a port does not
// hold its stream.
func TestSilentForwardClosed(t *testing.T) {
	old := forwardRequestTimeout
	forwardRequestTimeout = 50 * time.Millisecond
	defer func() { forwardRequestTimeout = old }()
	here, peer := net.Pipe()
	done := make(chan struct{})
	go func() { handleServerConn(logging.MustGetLogger("test"), here, &Visor{}); close(done) }()
	require.NoError(t, peer.SetDeadline(time.Now().Add(5*time.Second)))
	ready := make([]byte, 1)
	_, err := io.ReadFull(peer, ready)
	require.NoError(t, err)
	_, err = peer.Read(ready)
	require.ErrorIs(t, err, io.EOF)
	<-done
}

// TestRemoteVisorKeysWhileVisorsConnect needs -race or a lucky run to fail.
func TestRemoteVisorKeysWhileVisorsConnect(t *testing.T) {
	v := &Visor{remoteVisors: map[cipher.PubKey]Conn{}}
	v.hvInstance = &Hypervisor{mu: new(sync.RWMutex)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 200 {
			pk, _ := cipher.GenerateKeyPair()
			v.hvInstance.mu.Lock()
			v.remoteVisors[pk] = Conn{Addr: dmsg.Addr{PK: pk}}
			v.hvInstance.mu.Unlock()
		}
	}()
	for range 200 {
		v.remoteVisorKeys()
	}
	<-done
	require.Len(t, v.remoteVisorKeys(), 200)
}

// TestRemoveAllHypervisorsDropsTrust checks that a removed hypervisor cannot
// dial back in before the next restart.
func TestRemoveAllHypervisorsDropsTrust(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	hvPK, _ := cipher.GenerateKeyPair()
	conf := &visorconfig.V1{Common: &visorconfig.Common{PK: pk}, Hypervisors: []cipher.PubKey{hvPK}}
	v := &Visor{conf: conf, initLock: new(sync.RWMutex), peerWhitelist: newPeerWhitelist(conf)}
	require.True(t, whitelisted(t, v.peerWhitelist, hvPK))
	_, err := v.RemoveAllHypervisors()
	require.NoError(t, err)
	require.False(t, whitelisted(t, v.peerWhitelist, hvPK))
	require.True(t, whitelisted(t, v.peerWhitelist, pk), "the visor still trusts itself")
}
