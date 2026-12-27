// Package node pkg/cxo/node/feed.go c2-net-cxo
package node

import (
	"github.com/skycoin/skycoin/src/cipher"
)

// feed of the Node
type nodeFeed struct {
	fs *nodeFeeds // back reference

	this cipher.PubKey // this feed (to c.Unsubscribe)

	cs map[*Conn]struct{}   // connections of the feed
	hs map[uint64]*nodeHead // heads of the feed
	ho []uint64             // heads order (max heads limit)
}

func newNodeFeed(nf *nodeFeeds, pk cipher.PubKey) (n *nodeFeed) {

	n = new(nodeFeed)
	n.fs = nf
	n.this = pk
	n.cs = make(map[*Conn]struct{})
	n.hs = make(map[uint64]*nodeHead)

	return
}

func (n *nodeFeed) addConn(c *Conn) {
	n.cs[c] = struct{}{}
}

func (n *nodeFeed) delConn(c *Conn) {
	delete(n.cs, c)

	for _, nh := range n.hs {
		nh.delConn(c)
	}

}

func (n *nodeFeed) hasConn(c *Conn) (ok bool) {
	_, ok = n.cs[c]
	return
}

func (n *nodeFeed) node() *Node {
	return n.fs.n
}

func (n *nodeFeed) receivedRoot(cr connRoot) {

	// do we have the connection?

	if _, ok := n.cs[cr.c]; ok == false { //nolint:staticcheck
		return // the connection is not subscribed to the feed
	}

	var nh, ok = n.hs[cr.r.Nonce]

	if ok == false { //nolint:staticcheck

		// max heads limit
		if mh := n.node().config.MaxHeads; mh > 0 && len(n.ho) == mh {

			// Using slice; container/list would allow O(1) removal.

			// max heads
			var torm = n.ho[0]             // to remove
			copy(n.ho, n.ho[1:])           // shift all
			n.ho[len(n.ho)-1] = cr.r.Nonce // push

			n.hs[torm].evict() // wait
			delete(n.hs, torm) // remove

		} else {
			n.ho = append(n.ho, cr.r.Nonce)
		}

		nh = newNodeHead(n)
		n.hs[cr.r.Nonce] = nh
	}

	nh.receivedRoot(cr)

}

func (n *nodeFeed) close() {

	if n.this == (cipher.PubKey{}) {
		return // special blank feed
	}

	for _, nh := range n.hs {
		nh.close() // close head
	}

	for c := range n.cs {
		c.unsubscribe(n.this) // send Unsub messege to peer
	}

}

func (n *nodeFeed) broadcastRoot(cr connRoot) {

	// Encode once and fan out on another goroutine. This is the single feeds loop that
	// drains the unbuffered brorq, so encoding here would block all producers.
	if len(n.cs) == 0 {
		return
	}
	conns := make([]*Conn, 0, len(n.cs))
	for c := range n.cs {
		if c == cr.c {
			continue
		}
		conns = append(conns, c)
	}
	if len(conns) == 0 {
		return
	}

	r := cr.r
	go func() {
		body := encodeRootBody(r)
		for _, c := range conns {
			// nextSeq is atomic, so it is safe off the event loop.
			go c.sendSharedBody(c.nextSeq(), 0, body) //nolint:errcheck
		}
	}()

}
