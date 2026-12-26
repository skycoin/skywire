package pty

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

func TestPeerSessionsEnd(t *testing.T) {
	removed, _ := cipher.GenerateKeyPair()
	other, _ := cipher.GenerateKeyPair()
	var sessions PeerSessions
	ended := make(chan string, 4)
	sessions.Add(removed, func() { ended <- "open" })
	sessions.Add(removed, func() { ended <- "forgotten" })()
	forgetOther := sessions.Add(other, func() { ended <- "other" })
	require.Equal(t, 1, sessions.End(removed))
	require.Equal(t, "open", <-ended)
	forgetOther()
	require.Zero(t, sessions.End(other))
	require.Len(t, sessions.open, 1)

	var none *PeerSessions
	none.Add(removed, func() {})()
	require.Zero(t, none.End(removed))
}

// TestHostEndsConnOfRemovedKey removes a key while its connection is open, and
// checks that one accepted before the removal is not served after it.
func TestHostEndsConnOfRemovedKey(t *testing.T) {
	pk, _ := cipher.GenerateKeyPair()
	whitelist := NewMemoryWhitelist()
	require.NoError(t, whitelist.Add(pk))
	host := NewHost(nil, whitelist)
	sessions := new(PeerSessions)
	host.PeerSessionsSet(sessions)
	mux := dmsgEndpoints(host)
	serve := func() net.Conn {
		here, peer := net.Pipe()
		go host.serveConn(withRemotePK(context.Background(), pk), host.log(), &mux, here)
		require.NoError(t, peer.SetReadDeadline(time.Now().Add(5*time.Second)))
		return peer
	}
	peer := serve()
	// The host answers a request only after it recorded the session.
	require.NoError(t, writeRequest(peer, PtyURI))
	_, err := io.ReadFull(peer, make([]byte, 1))
	require.NoError(t, err)
	require.NoError(t, whitelist.Remove(pk))
	require.Equal(t, 1, sessions.End(pk))
	_, err = io.Copy(io.Discard, peer)
	require.NoError(t, err)
	_, err = peer.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)

	_, err = serve().Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)
}
