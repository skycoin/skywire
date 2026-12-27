// Package group pkg/skychat/group/gossip_path.go c3-app-chat
package group

import (
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/skycoin/skywire/pkg/cxo/treestore"
)

// gossipSeq numbers one family of records on this session's own feed.
type gossipSeq struct {
	decision atomic.Uint64
	repeat   atomic.Uint64
}

// next returns the path and number of a record. State repeated at every start
// reuses its own paths, so it neither replaces a decision nor grows the feed.
func (g *gossipSeq) next(prefix string, repeat bool) (string, uint64) {
	if repeat {
		seq := g.repeat.Add(1)
		return fmt.Sprintf("%s/s%05d", prefix, seq), seq
	}
	seq := g.decision.Add(1)
	return fmt.Sprintf("%s/%05d", prefix, seq), seq
}

// resume continues after the highest number pub already holds under prefix.
func (g *gossipSeq) resume(pub *treestore.Publisher, prefix string) {
	var highest uint64
	pub.Walk(prefix, func(path string, _ []byte) bool {
		if n, err := strconv.ParseUint(strings.TrimPrefix(path, prefix+"/"), 10, 64); err == nil {
			highest = max(highest, n)
		}
		return true
	})
	g.decision.Store(highest)
}

// gossipSeqResume makes every family continue where the stored feed ends.
func (s *Session) gossipSeqResume() {
	s.rosterSeq.resume(s.pub, RosterPathPrefix)
	s.adminSeq.resume(s.pub, AdminPathPrefix)
	s.modSeq.resume(s.pub, ModerationPathPrefix)
	s.keySeq.resume(s.pub, KeyPathPrefix)
}
