// Package group pkg/skychat/group/gossip_path_test.go c3-app-chat
package group

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skycoin/skywire/pkg/cipher"
)

// A restart keeps the records members still have to read, and repeats the
// roster without growing the feed.
func TestGossipSeqAfterRestart(t *testing.T) {
	s := testPublisherSession(t)
	gone, stays := mustPK(t), mustPK(t)
	s.cfg.Record.Members = []cipher.PubKey{s.cfg.MyPK, stays}
	first, err := s.PublishRosterMutation(RosterOpRemove, gone, 0)
	require.NoError(t, err)
	before := pubReadable(t, s.pub, pathFor(RosterPathPrefix, first))
	leaves := func() (n int) {
		s.pub.Walk(RosterPathPrefix, func(string, []byte) bool { n++; return true })
		return n
	}
	s.BroadcastRoster()
	size := leaves()
	require.Greater(t, size, 1, "the roster was not repeated")

	s = &Session{cfg: s.cfg, pub: s.pub, log: s.log}
	s.gossipSeqResume()
	s.BroadcastRoster()
	require.Equal(t, size, leaves(), "each start adds the roster once more")
	next, err := s.PublishRosterMutation(RosterOpAdd, gone, 0)
	require.NoError(t, err)
	require.Equal(t, first+1, next)
	require.Equal(t, before, pubReadable(t, s.pub, pathFor(RosterPathPrefix, first)), "the removal was overwritten")
}
