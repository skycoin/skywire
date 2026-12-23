// Package dmsg pkg/dmsg/dmsg/client_only_servers_test.go c1-net-dmsg
package dmsg

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
)

func onlyServersTestServer(t *testing.T, dc disc.APIClient, seed string) *disc.Entry {
	t.Helper()
	pk, sk := GenKeyPair(t, seed)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := lis.Addr().String()
	srv := NewServer(pk, sk, dc, &ServerConfig{MaxSessions: 20}, nil)
	entry := disc.NewServerEntry(pk, 0, addr, 20)
	require.NoError(t, entry.Sign(sk))
	require.NoError(t, dc.PostEntry(context.Background(), entry))
	go func() { _ = srv.Serve(lis, addr) }() //nolint:errcheck
	t.Cleanup(func() { _ = srv.Close() })    //nolint:errcheck
	return entry
}

// A client held to a list of servers opens no session to another one, not even
// to reach a peer that is only there, and ignores the discovery's addresses.
func TestOnlyServersAreDialed(t *testing.T) {
	dc := disc.NewMock(0)
	listed := onlyServersTestServer(t, dc, "only-listed")
	other := onlyServersTestServer(t, dc, "only-other")

	peerPK, peerSK := GenKeyPair(t, "only-peer")
	peer := NewClient(peerPK, peerSK, dc, &Config{MinSessions: 1, OnlyServers: []*disc.Entry{other}})
	go peer.Serve(context.Background())
	t.Cleanup(func() { _ = peer.Close() }) //nolint:errcheck
	<-peer.Ready()

	pk, sk := GenKeyPair(t, "only-client")
	c := NewClient(pk, sk, dc, &Config{MinSessions: 0, OnlyServers: []*disc.Entry{listed}})
	go c.Serve(context.Background())
	t.Cleanup(func() { _ = c.Close() }) //nolint:errcheck
	<-c.Ready()

	_, err := c.EnsureAndObtainSession(context.Background(), other.Static)
	require.ErrorIs(t, err, ErrServerNotListed)

	require.Eventually(t, func() bool {
		e, err := dc.Entry(context.Background(), peerPK)
		return err == nil && e.Client != nil && len(e.Client.DelegatedServers) == 1
	}, 10*time.Second, 50*time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = c.DialStream(ctx, Addr{PK: peerPK, Port: 80})
	require.Error(t, err)

	_, err = c.ConnectToAllServers(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{listed.Static.String()}, connectedServerPKs(c))

	moved := *listed
	moved.Server = &disc.Server{Address: "203.0.113.1:1"}
	got, err := c.listedServer(&moved)
	require.NoError(t, err)
	require.Equal(t, listed.Server.Address, got.Server.Address)
}

func connectedServerPKs(c *Client) []string {
	var pks []string
	for _, s := range c.AllSessions() {
		pks = append(pks, s.RemotePK().String())
	}
	return pks
}

// An empty list allows no server. Relays reached over a route still pass.
func TestOnlyServersEmptyList(t *testing.T) {
	pk, sk := GenKeyPair(t, "only-empty")
	c := NewClient(pk, sk, disc.NewMock(0), &Config{OnlyServers: []*disc.Entry{}})
	srvPK, _ := cipher.GenerateKeyPair()
	_, err := c.listedServer(&disc.Entry{Static: srvPK, Server: &disc.Server{Address: "203.0.113.1:1"}})
	require.ErrorIs(t, err, ErrServerNotListed)
	_, err = c.listedServer(&disc.Entry{Static: srvPK, Server: &disc.Server{Address: SkynetAddr(srvPK, 70)}})
	require.NoError(t, err)
}
