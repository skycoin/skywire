// Package node pkg/cxo/node/head.go c2-net-cxo
package node

import (
	"container/list"
	"slices"
	"sync"
	"time"

	"github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cxo/node/msg"
	"github.com/skycoin/skywire/pkg/cxo/skyobject"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/statutil"
)

// nodeHead methods are called only from the nodeFeeds loop. handle runs only while a
// Root fills, and exits under TryLock so it never leaves mid-handoff.
type nodeHead struct {
	n *nodeFeed // back reference

	delcq chan *Conn    // delete connection
	rrq   chan connRoot // received roots
	errq  chan error    // close with error (max heads limit)

	mu      sync.Mutex
	running bool      // handle goroutine is running
	f       *fillHead // owned by handle while running, else by holders of mu

	// closing
	await  sync.WaitGroup // wait goroutines
	closeo sync.Once      // close once
	closeq chan struct{}  // terminate
}

func newNodeHead(nf *nodeFeed) (n *nodeHead) {

	n = new(nodeHead)

	n.n = nf

	n.delcq = make(chan *Conn)
	n.rrq = make(chan connRoot)

	n.errq = make(chan error)
	n.closeq = make(chan struct{})

	n.f = &fillHead{
		nodeHead: n,
		cs:       make(knownRoots),
		favg:     n.node().fillavg, // reference

		ff: make(chan error), // filling error or nil (success)

		successq: make(chan doneRequest),   // release connection
		failureq: make(chan failedRequest), // failed requests
		deltaq:   make(chan deltaReply),
	}

	return
}

// startIfFilling starts handle when the head, updated under mu, began a fill.
func (n *nodeHead) startIfFilling() {
	if n.running || n.f.f == nil {
		return
	}
	select {
	case <-n.closeq:
		return
	default:
	}
	n.running = true
	n.await.Add(1)
	go n.handle()
}

// delConn runs on the nodeFeeds loop, so it must drain brorq while waiting on delcq, or
// it deadlocks with the head loop parked in broadcastRoot.
func (n *nodeHead) delConn(c *Conn) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.running {
		n.f.handleDelConn(c)
		return
	}
	fs := n.n.fs
	for {
		select {
		case n.delcq <- c:
			return
		case <-n.closeq:
			return
		case bcr := <-fs.brorq:
			fs.handleBroadcastRoot(bcr)
		}
	}
}

// (api)
func (n *nodeHead) receivedRoot(cr connRoot) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.running {
		n.f.onLoop = true
		n.f.handleReceivedRoot(cr)
		n.f.onLoop = false
		n.startIfFilling()
		return
	}

	// Drain brorq while handing off to rrq. A bare send deadlocks, since the head loop may
	// be blocked sending to brorq, which only this goroutine drains.
	fs := n.n.fs
	for {
		select {
		case n.rrq <- cr:
			return
		case <-n.closeq:
			return
		case bcr := <-fs.brorq:
			fs.handleBroadcastRoot(bcr)
		}
	}

}

// (api) evict hands a running head ErrMaxHeadsLimit, draining brorq while it
// waits (see receivedRoot), and then closes the head.
func (n *nodeHead) evict() {
	n.mu.Lock()
	if n.running {
		fs := n.n.fs
	evict:
		for {
			select {
			case n.errq <- ErrMaxHeadsLimit:
				break evict
			case <-n.closeq:
				break evict
			case bcr := <-fs.brorq:
				fs.handleBroadcastRoot(bcr)
			case <-fs.closeq:
				break evict
			}
		}
	}
	n.mu.Unlock()
	n.close()
}

// (api)
func (n *nodeHead) close() {
	n.closeo.Do(func() {
		close(n.closeq)
	})
	n.await.Wait()
}

// code readability
func (n *nodeHead) node() *Node {
	return n.n.fs.n
}

type failedRequest struct {
	c    *Conn         // connection
	fill uint64        // filler that made the request
	seq  uint64        // seq of the filling Root
	key  cipher.SHA256 // requested object
	err  error         // failed if the err is not nil
}

type doneRequest struct {
	c    *Conn  // connection
	fill uint64 // filler that made the request
}

// handle local "fields" of the nodeHead
type fillHead struct {
	*nodeHead

	r  connRoot           // filling Root
	f  *skyobject.Filler  // filler of the r
	rq chan cipher.SHA256 // request objects (parallelism bounded by filler limit)
	ff chan error         // filler failure

	ft       *time.Timer      // fill STALL timeout (reset on each fetched object)
	tc       <-chan time.Time // ------------
	stallDur time.Duration    // the stall window ft is (re)armed with

	hardT  *time.Timer      // hard total-fill ceiling (never reset)
	hardTc <-chan time.Time // ------------

	tp   time.Time          // start point (start filling, for stat)
	favg *statutil.Duration // average filling time

	p connRoot // waits to be filled

	cs knownRoots // conn -> known root objects (seq)

	successq chan doneRequest   // succeeded requests
	failureq chan failedRequest // failed requests
	deltaq   chan deltaReply    // RqDelta replies

	delta bool                     // an RqDelta is in flight, requests wait
	pre   map[cipher.SHA256][]byte // objects of the delta not yet wanted

	rqo *list.List // request objects (cipher.SHA256)
	fc  *list.List // connections to fill from (*Conn), each listed once

	busy  map[*Conn]int // running requests of this fill per connection
	limit map[*Conn]int // lowered request limit of a connection, see handleRequestFailure

	requesting int  // number of running requests
	inflight   int  // request goroutines not yet heard from, across fills
	onLoop     bool // running inline on the nodeFeeds loop, which drains brorq

	// fill identifies the current filler. A reply to an earlier one must not
	// touch requesting or fc, which closeFiller already reset.
	fill uint64
}

func (n *nodeHead) handle() {

	defer n.await.Done()

	var (
		delcq  = n.delcq  //
		rrq    = n.rrq    //
		closeq = n.closeq //
		errq   = n.errq   //

		f = n.f

		key cipher.SHA256
		c   *Conn
		dr  doneRequest
		cr  connRoot
		fc  failedRequest
		err error // fillign failure or nil
	)

	for {
		select {
		case key = <-f.rq:

			f.handleRequest(key)

		case dr = <-f.successq:

			f.handleSuccess(dr)

		case fc = <-f.failureq:

			f.handleRequestFailure(fc)

		case dr := <-f.deltaq:

			f.handleDelta(dr)

		case err = <-f.ff:

			f.handleFillingResult(err)

		case cr = <-rrq: // root received

			f.handleReceivedRoot(cr)

		case c = <-delcq: // delete connection

			f.handleDelConn(c)

		case <-f.tc: // fill stalled (no object fetched within MaxFillingTime)

			if f.f != nil {
				f.f.Fail(ErrTimeout)
			}

		case <-f.hardTc: // hard total-fill ceiling hit (MaxTotalFillTime)

			if f.f != nil {
				f.f.Fail(ErrTimeout)
			}

		case err = <-errq:

			f.p = connRoot{} // remove pending Root
			if f.f != nil {
				f.f.Close() //nolint:errcheck,gosec
				f.handleFillingResult(err)
			}
			f.terminate()
			return

		case <-closeq: // terminate

			f.terminate()
			return

		}

		// Idle: no filler and no request goroutine left to report back. The
		// feeds loop holds mu while it hands us a message, so keep serving then.
		if f.f == nil && f.inflight == 0 && n.mu.TryLock() {
			n.running = false
			n.mu.Unlock()
			return
		}
	}

}

func (f *fillHead) handleRequest(key cipher.SHA256) {
	f.node().Debugln(FillPin, "[fill] handleRequest", key.Hex()[:7])

	// closeFiller nils f.rqo, and late Filler requests can still arrive, so drop them.
	if f.rqo == nil {
		return
	}
	if !f.delta && f.servePre(key) {
		return
	}
	f.rqo.PushBack(key)
	f.triggerRequest()
}

func (f *fillHead) handleSuccess(dr doneRequest) {
	f.inflight--
	f.node().Debugln(FillPin, "[fill] handleSuccess", dr.c.String())

	if dr.fill != f.fill || f.fc == nil {
		// Same closeFiller race as handleRequest, which would panic at the PushBack below.
		return
	}
	f.requesting--
	f.busy[dr.c]--
	f.rearmStall() // progress: an object arrived, re-arm the stall timer
	f.triggerRequest()
}

// rearmStall restarts the MaxFillingTime timer after progress. Only the handle()
// goroutine calls it, so no lock is needed.
func (f *fillHead) rearmStall() {
	if f.ft == nil {
		return
	}
	if !f.ft.Stop() {
		select {
		case <-f.tc:
		default:
		}
	}
	f.ft.Reset(f.stallDur)
}

func (f *fillHead) handleRequestFailure(fr failedRequest) {
	f.inflight--
	f.node().Debugln(FillPin, "[fill] handleRequestFailure", fr.c.String(),
		fr.key.Hex()[:7])

	switch fr.err {
	case ErrInvalidResponse:

		// close connections that sends invalid responses
		f.n.node().Errorf(fr.err, "[%s]", fr.c.Address())
		go fr.c.Close()    //nolint:errcheck,gosec
		delete(f.cs, fr.c) // remove connection

	case ErrClosed:

		// closed
		delete(f.cs, fr.c) // remove connection

	case ErrTimeout, ErrNotHeld:

		// probably don't have object we're requesting anymore
		f.cs.removeKnown(fr.c, fr.seq)

	default:

		// skyobject.ErrTerminated or other error

	}

	if fr.fill != f.fill || f.rqo == nil {
		return // closeFiller race; see handleRequest
	}
	f.requesting--
	f.busy[fr.c]--
	if fr.err == errServesBusy {
		// The peer serves too many requests at once, so send it fewer.
		f.limit[fr.c] = max(1, f.busy[fr.c]/2)
	} else {
		f.sourceRemove(fr.c)
	}
	f.rqo.PushFront(fr.key) // shift
	f.triggerRequest()

}

func (f *fillHead) handleReceivedRoot(cr connRoot) {
	f.node().Debugln(FillPin, "[fill] handleReceivedRoot",
		cr.c.String(), cr.r.Short())

	// there are a filling Root

	if f.r.r != nil {

		if cr.r.Seq < f.r.r.Seq {
			return // ignore the old Root
		}

		f.cs.addKnown(cr.c, cr.r.Seq) // add to known

		if cr.r.Seq == f.r.r.Seq {
			if f.fc == nil {
				return // closeFiller race
			}
			f.sourceAdd(cr.c)
			f.triggerRequest()
			return
		}

		if f.p.r == nil {

			// callback
			if reject := f.node().onRootReceived(cr.c, cr.r); reject != nil {
				return // rejected
			}

			f.p = cr // next to be filled
			return
		}

		// else -> f.p.r != nil

		if f.p.r.Seq < cr.r.Seq {

			// callback
			if reject := f.node().onRootReceived(cr.c, cr.r); reject != nil {
				return // rejected
			}

			f.p = cr // replace the next with newer one
		}

		return
	}

	// else -> the f.r.r is nil (there aren't)

	f.cs.addKnown(cr.c, cr.r.Seq) // add connection to known

	// callback
	if reject := f.node().onRootReceived(cr.c, cr.r); reject != nil {
		return // rejected
	}

	f.createFiller(cr) // fill the Root

}

// maxParallel is the per-Filler parallelism cap. A zero config falls back to
// skyobject.MaxFillingParallel, since a big cap piles up parked goroutines.
func (f *fillHead) maxParallel() (mp int) {
	if mp = f.node().maxFillingParallel; mp <= 0 {
		mp = skyobject.MaxFillingParallel // documented default = 10
	}
	return
}

// maxRequestsPerConn is how many objects are requested from one connection at once.
// Half of what a peer serves leaves room for other feeds on the same connection.
func (f *fillHead) maxRequestsPerConn() int {
	return min(f.maxParallel(), maxObjectServes/2)
}

// sourceAdd adds c to the connections of the running fill, unless it is listed.
func (f *fillHead) sourceAdd(c *Conn) {
	for e := f.fc.Front(); e != nil; e = e.Next() {
		if e.Value.(*Conn) == c {
			return
		}
	}
	f.fc.PushBack(c)
}

// sourceRemove stops the running fill from requesting more from c.
func (f *fillHead) sourceRemove(c *Conn) {
	for e := f.fc.Front(); e != nil; e = e.Next() {
		if e.Value.(*Conn) == c {
			f.fc.Remove(e)
			return
		}
	}
}

// sourceNext returns the next connection with room for a request and moves it to the
// back, so requests spread over all of them. It is nil when none has room.
func (f *fillHead) sourceNext() *Conn {
	var next *list.Element
	for e := f.fc.Front(); e != nil; e = next {
		next = e.Next()
		c := e.Value.(*Conn)
		if _, ok := f.cs[c]; !ok {
			f.fc.Remove(e) // the head dropped it, see handleDelConn
			continue
		}
		limit := f.maxRequestsPerConn()
		if lowered, ok := f.limit[c]; ok {
			limit = min(limit, lowered)
		}
		if f.busy[c] < limit {
			f.fc.MoveToBack(e)
			return c
		}
	}
	return nil
}

// sourceOf finds another connection that announced the Root when the one that sent
// it has closed, which handleDelConn marks with nil.
func (f *fillHead) sourceOf(cr connRoot) connRoot {
	if cr.c == nil {
		if l := f.cs.buildConnsList(cr.r.Seq); l.Len() > 0 {
			cr.c = l.Front().Value.(*Conn)
		}
	}
	return cr
}

func (f *fillHead) createFiller(cr connRoot) {
	cr = f.sourceOf(cr)
	if cr.c == nil {
		f.node().Debugln(FillPin, "[fill] createFiller: source connection gone, skipping",
			cr.r.Short())
		return
	}
	f.node().Debugln(FillPin, "[fill] createFiller", cr.c.String(),
		cr.r.Short())

	// broadcast the Root we are going to fill
	if f.onLoop {
		f.nodeHead.n.fs.handleBroadcastRoot(cr)
	} else {
		f.nodeHead.n.fs.broadcastRoot(cr)
	}

	f.tp = time.Now() // time point

	// Treat <= 0 as the default, not disabled, or a flapping peer pins the wanted objects
	// until the conn closes (#3562).
	ft := f.node().config.MaxFillingTime
	if ft <= 0 {
		ft = MaxFillingTime
	}
	// The total cap must exceed the stall window or it pre-empts the stall timer. Fall back
	// to the default, or 4x the stall if that is still too small.
	htime := f.node().config.MaxTotalFillTime
	if htime <= ft {
		htime = MaxTotalFillTime
		if htime <= ft {
			htime = ft * 4
		}
	}
	f.stallDur = ft
	f.ft = time.NewTimer(ft)
	f.tc = f.ft.C
	f.hardT = time.NewTimer(htime)
	f.hardTc = f.hardT.C

	f.r = cr
	f.fill++
	f.rq = make(chan cipher.SHA256, f.maxParallel())
	f.f = f.node().c.Fill(cr.r, f.rq, f.maxParallel())

	f.rqo = list.New()                   // create list of keys
	f.fc = f.cs.buildConnsList(cr.r.Seq) // create list of connections
	f.busy, f.limit = make(map[*Conn]int), make(map[*Conn]int)
	f.startDelta(cr)

	f.await.Add(1)
	go f.runFiller(f.f)
}

// (async)
func (f *fillHead) runFiller(fill *skyobject.Filler) {
	defer f.await.Done()

	select {
	case f.ff <- fill.Run():
	case <-f.closeq:
		fill.Close() // since, the result ignored
	}
}

func (f *fillHead) closeFiller() {

	if f.f == nil {
		return
	}

	if f.ft != nil {
		f.ft.Stop()
	}
	if f.hardT != nil {
		f.hardT.Stop()
	}

	f.f.Close() //nolint:errcheck,gosec
	f.f = nil

	f.rqo, f.fc, f.rq, f.busy, f.limit = nil, nil, nil, nil, nil
	f.delta, f.pre = false, nil
	f.tc, f.hardTc = nil, nil

	f.r = connRoot{}
	f.requesting = 0

}

func (f *fillHead) handleFillingResult(err error) {

	f.node().Debugf(FillPin, "handleFillingResult %s: %v", f.r.r.Short(), err)

	if err == nil {
		f.node().onRootFilled(f.r.r)     // callback
		f.favg.Add(time.Now().Sub(f.tp)) //nolint:staticcheck // average time
		f.cs.moveForward(f.r.r.Seq + 1)  // move forward
	} else {
		f.node().onFillingBreaks(f.r.r, err) // callback
	}

	f.closeFiller() // close the filler and wait it's goroutines

	// is there a pending Root to be filled?

	// no

	if f.p == (connRoot{}) {
		return
	}

	// yes

	f.createFiller(f.p)
	f.p = connRoot{}

}

// triggerRequest requests queued objects while a connection has room, and fails the
// fill when no connection is left, neither busy nor idle.
func (f *fillHead) triggerRequest() {
	if f.delta {
		return // waiting for the delta
	}
	for f.rqo.Len() > 0 {
		c := f.sourceNext()
		if c == nil {
			if f.requesting == 0 && f.f != nil {
				f.f.Fail(ErrNoConnectionsToFillFrom)
			}
			return
		}
		key := f.rqo.Remove(f.rqo.Front()).(cipher.SHA256)
		f.requesting++
		f.busy[c]++
		f.inflight++
		f.await.Add(1) // nodeHead.await
		go f.request(c, f.fill, f.r.r.Seq, key)
	}
}

// code readability
func (f *fillHead) node() *Node {
	return f.n.fs.n
}

// (async) request object
func (f *fillHead) request(c *Conn, fill, seq uint64, key cipher.SHA256) {
	defer f.await.Done()

	f.node().Debugf(FillPin, "[fill] request from [%s] %d %s", c.String(), seq,
		key.Hex()[:7])

	var reply, err = c.sendRequest(&msg.RqObject{Key: key})

	// Guard each send with <-f.closeq. handle() stops draining after close, so a bare send
	// would block forever and deadlock nodeHead.close.
	if err != nil {
		select {
		case f.failureq <- failedRequest{c, fill, seq, key, err}:
		case <-f.closeq:
		}
		return
	}

	switch x := reply.(type) {
	case *msg.Object:
		var rk = cipher.SumSHA256(x.Value)

		if rk != key {
			select {
			case f.failureq <- failedRequest{c, fill, seq, key, ErrInvalidResponse}:
			case <-f.closeq:
			}
			return
		}

		// incremented by the Want call(s)
		if _, err := f.node().c.SetWanted(key, x.Value); err != nil {
			// A recoverable DB error fails the request instead of crashing the visor.
			f.node().Errorf(err, "SetWanted for %s failed", key.Hex()[:7])
			select {
			case f.failureq <- failedRequest{c, fill, seq, key, err}:
			case <-f.closeq:
			}
			return
		}

		select {
		case f.successq <- doneRequest{c, fill}:
		case <-f.closeq:
		}

	case *msg.Err:
		// handleRqObject's answer when it cannot serve the object: the peer is
		// no source for this Root, but its connection is fine.
		err = ErrNotHeld
		if x.Err == errServesBusy.Error() {
			err = errServesBusy
		}
		select {
		case f.failureq <- failedRequest{c, fill, seq, key, err}:
		case <-f.closeq:
		}

	default:
		select {
		case f.failureq <- failedRequest{c, fill, seq, key, ErrInvalidResponse}:
		case <-f.closeq:
		}
	}

}

func (f *fillHead) handleDelConn(c *Conn) {
	delete(f.cs, c) // just remove it from list of known

	if f.r.c == c {
		f.r.c = nil // GC
	}

	if f.p.c == c {
		f.p.c = nil // GC
	}

}

func (f *fillHead) terminate() {
	f.closeFiller()
}

type knownRoots map[*Conn][]uint64

func (k knownRoots) addKnown(c *Conn, seq uint64) {

	var known, ok = k[c]

	if ok == false { //nolint:staticcheck
		k[c] = []uint64{seq}
		return
	}

	for i, ks := range known {

		// already have
		if ks == seq {
			return
		}

		// middle
		if ks > seq {
			known = append(known[:i], append([]uint64{seq}, known[i:]...)...)
			k[c] = known
			return
		}

	}

	// tail
	known = append(known, seq)
	k[c] = known

}

// remove known Root object from a connection, from which
// we can't request an object (request failure)
func (k knownRoots) removeKnown(c *Conn, seq uint64) {

	var (
		known = k[c]
		ks    uint64
		i     int
	)

	for i, ks = range known {

		if ks == seq {
			k[c] = append(known[:i], known[i+1:]...)
			return
		}

	}

}

// a Root filled, and we can rid out of old known
// Root objects of all peers
func (k knownRoots) moveForward(seq uint64) {

	for c, known := range k {

		var i int
		for i < len(known) && known[i] < seq {
			i++
		}

		k[c] = known[i:] // addKnown keeps known sorted

	}

}

// build list of connections to fill Root with given seq
func (k knownRoots) buildConnsList(seq uint64) (l *list.List) {

	l = list.New()

	for c, known := range k {

		if slices.Contains(known, seq) {
			l.PushBack(c)
		}
	}

	return
}
