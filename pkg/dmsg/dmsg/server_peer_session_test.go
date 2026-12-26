// Tests that the outbound peer loop's cleanup cannot evict an inbound session that replaced
// it in peerSessions.
package dmsg

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

// peerCleanupDelete repeats maintainPeerConnection's cleanup, so it can be tested without a
// TCP link.
func peerCleanupDelete(s *Server, pk cipher.PubKey, ses *SessionCommon) {
	s.peerSessionsMx.Lock()
	if s.peerSessions[pk] == ses {
		delete(s.peerSessions, pk)
	}
	s.peerSessionsMx.Unlock()
}

// TestMaintainPeerConnection_CleanupIdentityChecked checks cleanup does not delete a session
// it no longer owns.
func TestMaintainPeerConnection_CleanupIdentityChecked(t *testing.T) {
	s := newTestServer(t)
	peerPK, _ := cipher.GenerateKeyPair()

	// Outbound dial files its session.
	outbound := &SessionCommon{rPK: peerPK}
	s.peerSessionsMx.Lock()
	s.peerSessions[peerPK] = outbound
	s.peerSessionsMx.Unlock()

	// An inbound PeerAnnounce from the same PK replaces the entry, as addAcceptedPeerSession
	// does.
	inbound := &SessionCommon{rPK: peerPK}
	s.addAcceptedPeerSession(peerPK, inbound)

	s.peerSessionsMx.Lock()
	cur := s.peerSessions[peerPK]
	s.peerSessionsMx.Unlock()
	require.Same(t, inbound, cur, "inbound announce must take the map slot")

	// The outbound cleanup must not evict the live inbound successor.
	peerCleanupDelete(s, peerPK, outbound)

	s.peerSessionsMx.Lock()
	cur, ok := s.peerSessions[peerPK]
	s.peerSessionsMx.Unlock()
	require.True(t, ok, "live inbound successor must survive the stale outbound cleanup")
	require.Same(t, inbound, cur)

	// When the inbound session itself later closes, an identity-checked
	// delete for it does remove the entry.
	peerCleanupDelete(s, peerPK, inbound)
	s.peerSessionsMx.Lock()
	_, ok = s.peerSessions[peerPK]
	s.peerSessionsMx.Unlock()
	require.False(t, ok, "owning session may delete its own entry")
}

// TestMaintainPeerConnection_CleanupNoSuccessor checks that with no replacement the cleanup
// deletes its own entry.
func TestMaintainPeerConnection_CleanupNoSuccessor(t *testing.T) {
	s := newTestServer(t)
	peerPK, _ := cipher.GenerateKeyPair()

	outbound := &SessionCommon{rPK: peerPK}
	s.peerSessionsMx.Lock()
	s.peerSessions[peerPK] = outbound
	s.peerSessionsMx.Unlock()

	peerCleanupDelete(s, peerPK, outbound)

	s.peerSessionsMx.Lock()
	_, ok := s.peerSessions[peerPK]
	s.peerSessionsMx.Unlock()
	require.False(t, ok, "outbound cleanup must remove its own entry when unreplaced")
}
