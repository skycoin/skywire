// Package node pkg/cxo/node/head_requests_test.go c2-net-cxo
package node

import (
	"container/list"
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cxo/node/log"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
)

func newTestSource(name string) *Conn {
	c := &Conn{}
	c.str.Store(&name)
	return c
}

// TestFillRequestsAtOnce checks that a fill from one connection keeps several requests
// running, or a feed takes one round trip per object to arrive.
func TestFillRequestsAtOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("CXO root filling is unreliable on Windows CI runners")
	}
	const posts = 60
	fr, onRootFilled := onRootFilledToChannel(100)
	rr, onRootReceived := onRootReceivedToChannel(1)
	sconf, rconf := getTestConfig("sender"), getTestConfig("receiver")
	rconf.TCP.Listen, rconf.UDP.Listen = "", ""
	rconf.OnRootFilled, rconf.OnRootReceived = onRootFilled, onRootReceived
	rconf.OnFillingBreaks = onFillingBreaksTestLog(t)

	sn, err := NewNode(sconf)
	assertNil(t, err)
	t.Cleanup(func() { sn.Close() }) //nolint:errcheck,gosec
	rn, err := NewNode(rconf)
	assertNil(t, err)
	t.Cleanup(func() { rn.Close() }) //nolint:errcheck,gosec
	sn.noDelta, rn.noDelta = true, true

	pk, sk := cipher.GenerateKeyPair()
	assertNil(t, sn.Share(pk))
	assertNil(t, rn.Share(pk))
	sc := sn.Container()
	up, err := sc.Unpack(sk, getTestRegistry())
	assertNil(t, err)
	var feed Feed
	for i := range posts {
		assertNil(t, feed.Posts.AppendValues(up, Post{Head: fmt.Sprintf("Head #%d", i), Body: fmt.Sprintf("Body #%d", i)}))
	}
	r := &registry.Root{Nonce: 9021, Pub: pk, Refs: []registry.Dynamic{dynamicByValue(t, up, "test.Feed", feed)}}
	assertNil(t, sc.Save(up, r))

	c, err := rn.TCP().Connect(sn.TCP().Address())
	assertNil(t, err)
	waitForCondition(t, "sender registered connection", func() bool { return len(sn.Connections()) > 0 })

	most := make(chan int, 1)
	stop := make(chan struct{})
	go func() {
		n := 0
		for {
			select {
			case <-stop:
				most <- n
				return
			default:
				c.mx.RLock()
				n = max(n, len(c.reqs))
				c.mx.RUnlock()
				runtime.Gosched()
			}
		}
	}()
	subscribeWithRetry(t, c, pk, rr, 5)
	select {
	case <-fr:
	case <-time.After(30 * time.Second):
		t.Fatal("timed out waiting for root replication")
	}
	close(stop)
	if n := <-most; n < 3 {
		t.Fatalf("at most %d requests ran at once, want several", n)
	}
}

// TestFillSourceSpread checks that requests spread over the connections, stop at the
// limit of each, and stop for a connection whose request failed.
func TestFillSourceSpread(t *testing.T) {
	a, b := newTestSource("a"), newTestSource("b")
	f := newTestFillHead(&Node{maxFillingParallel: 2, Logger: log.NewLogger(log.NewConfig())})
	f.cs = knownRoots{a: {5}, b: {5}}
	f.fill, f.busy, f.limit = 1, map[*Conn]int{}, map[*Conn]int{}
	f.fc, f.rqo = list.New(), list.New()
	f.sourceAdd(a)
	f.sourceAdd(b)
	f.sourceAdd(a)

	for range 4 {
		c := f.sourceNext()
		if c == nil {
			t.Fatal("no connection with room, want one")
		}
		f.busy[c]++
		f.requesting++
	}
	if f.busy[a] != 2 || f.busy[b] != 2 {
		t.Fatalf("requests per connection = %d and %d, want 2 and 2", f.busy[a], f.busy[b])
	}
	if c := f.sourceNext(); c != nil {
		t.Fatal("a connection at its limit got another request")
	}

	f.delta = true // keep triggerRequest from sending
	f.handleRequestFailure(failedRequest{b, 1, 5, cipher.SHA256{1}, errServesBusy})
	if f.fc.Len() != 2 || f.limit[b] != 1 || f.sourceNext() != nil {
		t.Fatalf("after a busy answer: %d connections, limit %d, want 2 and 1", f.fc.Len(), f.limit[b])
	}
	f.handleRequestFailure(failedRequest{a, 1, 5, cipher.SHA256{1}, ErrNotHeld})
	f.handleSuccess(doneRequest{a, 1})
	if c := f.sourceNext(); c != nil {
		t.Fatal("a connection whose request failed got another one")
	}
	f.handleSuccess(doneRequest{b, 1})
	if c := f.sourceNext(); c != b {
		t.Fatal("the connection with room was not chosen")
	}
}
