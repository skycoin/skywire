// Package node pkg/cxo/node/node.go c2-net-cxo
package node

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cxo/node/log"
	"github.com/skycoin/skywire/pkg/cxo/node/transport"
	"github.com/skycoin/skywire/pkg/cxo/skyobject"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/statutil"
)

// Node is the P2P transport that sends, receives and relays CX objects. It only cares
// about the newest Root of a feed's active head (skyobject.Index.ActiveHead).
type Node struct {
	mx sync.Mutex // lock

	log.Logger                      // logger
	c          *skyobject.Container // related Container

	idpk cipher.PubKey // node identity public key
	idsk cipher.SecKey // node identity secret key

	// feeds and connections

	fs *nodeFeeds // feeds

	// conns holds pending and active Conns by address, sharded to avoid accept-path
	// contention (see connmap.go).
	conns *addrConnMap
	// pkConns is the sharded pk → Conn map. Sibling to conns.
	pkConns *pkConnMap

	ss map[cipher.PubKey]*Swarm // swarms

	// transports

	// listen and connect
	tcp  *TCP
	udp  *UDP
	dmsg *DMSG // optional DMSG transport

	// other

	config             *Config // keep config
	maxFillingParallel int     // copy of c.Config().MaxFillingParallel
	rollAvgSamples     int     //nolint:unused // copy of c.Config().RollAvgSamples

	// callbackMu guards the callback fields that treestore's Subscriber chains onto after
	// construction, which would otherwise race onRootFilled.
	callbackMu sync.RWMutex

	// objBodies shares encoded large objects across the requests that fetch
	// them (see objectBodyCache).
	objBodies objectBodyCache

	// stat

	fillavg *statutil.Duration // filling average

	// sendMsgTimeoutCount counts conns closed because their send queue stayed full for
	// sendMsgQueueTimeout. Surfaced via PublisherStats.
	sendMsgTimeoutCount atomic.Uint64

	// objectRequests counts RqObject requests served, deltas aside.
	objectRequests atomic.Uint64

	// noDelta makes the node act like one from before RqDelta (tests).
	noDelta bool

	// deadConnsClosed counts conns closed by the send timeout path. It is kept separate so
	// other auto-close paths can be counted later.
	deadConnsClosed atomic.Uint64

	// rpc

	rpc *rpcServer

	// closing

	await  sync.WaitGroup // wait for goroutines
	closeo sync.Once      // close once
	closed atomic.Bool    // set first by Close

	// reaperStop stops the shared idle-conn reaper. It is closed once, in Close().
	reaperStop chan struct{}
}

// NewNode creates a Node from conf, or from defaults if conf is nil (see NewConfig).
func NewNode(conf *Config) (n *Node, err error) {

	if conf == nil {
		conf = NewConfig() // use defaults
	}

	if conf.Config == nil {
		conf.Config = skyobject.NewConfig() // use defaults
	}

	if err = conf.Validate(); err != nil {
		return nil, err // invalid
	}

	// The container's stat goroutines feed only RPC, so without an RPC listener do not start
	// them. Every in-visor CXO node sets conf.RPC = "".
	if conf.RPC == "" {
		conf.Config.TrackRollingAverages = false
	}

	var c *skyobject.Container

	if c, err = skyobject.NewContainer(conf.Config); err != nil {
		return nil, err
	}

	return NewNodeContainer(conf, c)
}

// NewNodeContainer use provided Container.
// Configurations related to Container ignored.
func NewNodeContainer(
	conf *Config,
	c *skyobject.Container,
) (
	n *Node,
	err error,
) {

	if conf == nil {
		conf = NewConfig() // use defaults
	}

	if err = conf.Validate(); err != nil {
		return n, err // invalid
	}

	n = new(Node)

	// Generate random keypair or derive from provided secret key
	var defSK cipher.SecKey
	if conf.SecKey == defSK {
		n.idpk, n.idsk = cipher.GenerateKeyPair()
	} else {
		if err := conf.SecKey.Verify(); err != nil {
			return nil, fmt.Errorf("invalid secret key - %s", err)
		}
		n.idsk = conf.SecKey
		n.idpk, err = cipher.PubKeyFromSecKey(conf.SecKey)
		if err != nil {
			return nil, fmt.Errorf("failed to derive public key - %s", err)
		}
	}

	n.c = c
	n.fs = newNodeFeeds(n)

	n.conns = newAddrConnMap()
	n.pkConns = newPkConnMap()
	n.reaperStop = make(chan struct{})

	n.ss = make(map[cipher.PubKey]*Swarm)

	n.config = conf
	n.config.Config = c.Config() // actual

	n.fillavg = statutil.NewDuration(conf.Config.RollAvgSamples)

	// create

	// logger

	n.Logger = log.NewLogger(conf.Logger) // logger

	// listen

	if conf.TCP.Listen != "" {
		if err = n.TCP().Listen(conf.TCP.Listen); err != nil {
			n.Close() //nolint:errcheck,gosec
			return n, err
		}
	}

	if conf.UDP.Listen != "" {
		if err = n.UDP().Listen(conf.UDP.Listen); err != nil {
			n.Close() //nolint:errcheck,gosec
			return n, err
		}
	}

	// DMSG transport (set externally via SetDMSG before or after node creation)
	// The DMSG factory and listener are managed by the caller who owns the dmsg.Client.

	// rpc

	if conf.RPC != "" {

		n.rpc = n.newRPC()

		if err = n.rpc.Listen(conf.RPC); err != nil {
			n.Close() //nolint:errcheck,gosec
			return n, err
		}

	}

	// Pings are handled at node level; per-connection pings would improve health granularity.

	// One idle-conn reaper per Node, on n.await so that Close() reaps it.
	n.await.Add(1)
	go n.connReaper()

	return n, err
}

// ID returns the Node's unique random identifier, used to avoid cross-connections.
func (n *Node) ID() (id cipher.PubKey) {
	return n.idpk
}

// Config returns the Node's Config, which must not be modified. With NewNodeContainer it
// is the config of the given Container.
func (n *Node) Config() (conf *Config) {
	return n.config // copy
}

// Container returns related Container instance
func (n *Node) Container() (c *skyobject.Container) {
	return n.c
}

// Publish sends a new Root to the subscribers of its feed. Call it for each update, but
// not for Roots saved before the subscription.
func (n *Node) Publish(r *registry.Root) {
	n.fs.broadcastRoot(connRoot{nil, r})
}

// ConnectionsOfFeed returns the conns of a feed. A blank key returns the conns that do
// not share a feed.
func (n *Node) ConnectionsOfFeed(feed cipher.PubKey) (cs []*Conn) {
	return n.fs.connectionsOfFeed(feed)
}

// Connections returns all established connections. Snapshots the
// sharded active map; no Node-wide lock held during the walk.
func (n *Node) Connections() (cs []*Conn) {
	cs = make([]*Conn, 0, n.conns.activeLen())
	n.conns.rangeActive(func(c *Conn) {
		cs = append(cs, c)
	})
	return
}

// PublisherStats is a snapshot of publisher health for `cli visor doctor`. A non-zero
// SendMsgTimeouts means the fanout is shedding stuck subscribers.
type PublisherStats struct {
	SendMsgTimeouts   uint64 `json:"sendmsg_timeouts"`
	DeadConnsClosed   uint64 `json:"dead_conns_closed"`
	ActiveConnections int    `json:"active_connections"`
	ActiveFeeds       int    `json:"active_feeds"`
}

// Stats returns the publisher counters and gauges. It takes no shard mutex.
func (n *Node) Stats() PublisherStats {
	return PublisherStats{
		SendMsgTimeouts:   n.sendMsgTimeoutCount.Load(),
		DeadConnsClosed:   n.deadConnsClosed.Load(),
		ActiveConnections: n.conns.activeLen(),
		ActiveFeeds:       len(n.fs.list()),
	}
}

// getTCP returns the TCP transport or nil, without creating one.
func (n *Node) getTCP() (t *TCP) {
	n.mx.Lock()
	defer n.mx.Unlock()

	return n.tcp
}

// TCP returns TCP transport of the Node
func (n *Node) TCP() (tcp *TCP) {

	n.mx.Lock()
	defer n.mx.Unlock()

	n.createTCP()

	return n.tcp
}

// UDP returns UDP transport of the Node
func (n *Node) UDP() (tcp *UDP) {

	n.mx.Lock()
	defer n.mx.Unlock()

	n.createUDP()

	return n.udp
}

// call under lock of the mx
func (n *Node) createTCP() {

	if n.tcp != nil {
		return // already created
	}

	n.tcp = newTCP(n)

}

// call under lock of the mx
func (n *Node) createUDP() {

	if n.udp != nil {
		return // alrady created
	}

	n.udp = newUDP(n)

}

// DMSG returns the DMSG transport of the Node, or nil if not configured.
func (n *Node) DMSG() *DMSG {
	n.mx.Lock()
	defer n.mx.Unlock()
	return n.dmsg
}

// SetDMSG sets the DMSG transport for this node.
// Must be called before Listen/Connect operations on the DMSG transport.
func (n *Node) SetDMSG(d *DMSG) {
	n.mx.Lock()
	defer n.mx.Unlock()
	n.dmsg = d
}

// EnableDMSG creates and starts a DMSG transport on this node using the given
// DMSG factory. It starts listening for incoming CXO connections over DMSG.
func (n *Node) EnableDMSG(factory *transport.DMSGFactory) error {
	d := newDMSG(n, factory)
	if err := d.Listen(); err != nil {
		return err
	}
	n.SetDMSG(d)
	n.Debugf(NewInConnPin, "CXO DMSG transport enabled on %s", d.Address())
	return nil
}

func (n *Node) onConnect(c *Conn) error {
	n.callbackMu.RLock()
	occ := n.config.OnConnect
	n.callbackMu.RUnlock()
	if occ != nil {
		if err := occ(c); err != nil {
			return err
		}
	}

	n.Debugf(ConnEstPin, "[%s] established", c.String())

	return nil
}

func (n *Node) onDisconnect(c *Conn, reason error) {
	if odc := n.config.OnDisconnect; odc != nil {
		odc(c, reason)
	}

	if reason != nil {
		n.Debugf(CloseConnPin, "[%s] closed: %v", c.String(), reason)
	} else {
		n.Debugf(CloseConnPin, "[%s] closed", c.String())
	}
}

func (n *Node) connCap() int {
	count := n.conns.pendingLen() + n.conns.activeLen()
	if count >= n.config.MaxConnections {
		return 0
	}
	return n.config.MaxConnections - count
}

func (n *Node) pendingConnCap() int {
	count := n.conns.pendingLen()
	if count >= n.config.MaxPendingConnections {
		return 0
	}
	return n.config.MaxPendingConnections - count
}

// initConn initializes new connection.
func (n *Node) initConn(
	ctx context.Context, fc *transport.Connection, incoming bool) (_ *Conn, err error) {

	stop := context.AfterFunc(ctx, func() { fc.Close() }) //nolint:errcheck,gosec // ends the handshake
	defer func() {
		if !stop() && err == nil && ctx.Err() != nil {
			err = ctx.Err()
		}
	}()

	var (
		addr    = fc.GetRemoteAddr().String()
		connStr = connString(incoming, fc.TCP(), addr)
	)

	n.Debugf(ConnHskPin, "[%s] init connection", connStr)

	// Get existing connection or create new one.
	c, created, pending, err := n.onNewConn(fc, incoming)
	if err != nil {
		return nil, err
	}

	switch {
	// In case of existing connection return it.
	case !created && !pending:
		// c already exists, so close the duplicate fc here. The caller closes it only on error,
		// and DMSG.acceptConn does not pre-guard duplicates, so it would leak.
		fc.Close() //nolint:errcheck,gosec
		return c, nil

	// While a conn is pending, a new incoming one from the address fails and an outgoing one
	// waits for its handshake and returns it.
	case !created && pending:
		if incoming {
			return nil, errors.New("already have incoming pending connection")
		}
		// Only wait and propagate the error. The handshaking goroutine publishes the failure,
		// and calling onConnInitErr here as well once double-closed initq.
		if err = c.waitForInit(ctx); err != nil {
			return nil, err
		}
		// c is the in-flight conn, so close the unused duplicate fc or its transport leaks.
		fc.Close() //nolint:errcheck,gosec
		return c, nil

	// In case of new connection perform/accept handshake.
	case created:
		if err = c.handshake(); err != nil {
			err = fmt.Errorf("handshake failed: %s", err)
			n.onConnInitErr(c, err)
			return nil, err
		}

		n.onConnInit(c)
		go c.run()
		if n.closed.Load() { // Close may have listed the connections before this one
			c.Close() //nolint:errcheck,gosec
			return nil, ErrClosed
		}

		return c, nil

	default:
		panic("onNewConn return invalid values")
	}
}

// onNewConn atomically returns the existing conn for an address or creates one. Caps are
// checked under the shard lock, so they see concurrent removals.
func (n *Node) onNewConn(
	fc *transport.Connection, incoming bool) (c *Conn, created, pending bool, err error) {

	addr := fc.GetRemoteAddr().String()
	c = n.newConnection(fc, incoming)

	maxConns := n.config.MaxConnections
	maxPending := n.config.MaxPendingConnections
	capCheck := func() error {
		if n.conns.pendingLen()+n.conns.activeLen() >= maxConns {
			return ErrConnLimit
		}
		if n.conns.pendingLen() >= maxPending {
			return ErrPendConnLimit
		}
		return nil
	}

	existing, pending, fresh, capErr := n.conns.reservePending(addr, c, capCheck)
	if capErr != nil {
		return nil, false, false, capErr
	}
	if !fresh {
		return existing, false, pending, nil
	}
	return c, true, false, nil
}

// onConnInitErr removes the pending conn and signals failure. The atomic initClosed
// makes a second call a no-op, so initq closes once.
func (n *Node) onConnInitErr(c *Conn, initErr error) {
	if !c.initClosed.CompareAndSwap(false, true) {
		return
	}
	n.conns.removePending(c.Address(), c)
	c.initErr = initErr
	close(c.initq)
}

// onConnInit moves the pending conn to the cache and signals success. Like
// onConnInitErr it checks c.initClosed, so initq closes once.
func (n *Node) onConnInit(c *Conn) {
	if !c.initClosed.CompareAndSwap(false, true) {
		return
	}
	addr := c.Address()
	n.conns.promote(addr, c)
	n.pkConns.set(c.peerID, c)
	close(c.initq)
}

// removeConn removes c only from slots that still point at it, so a late remove of an
// evicted conn cannot strand its live replacement.
func (n *Node) removeConn(c *Conn) {
	n.conns.removeActive(c.Address(), c)
	n.pkConns.remove(c.peerID, c)

	// Remove from feed tracking
	n.fs.delConn(c)
}

// Share starts sharing a feed, adding it to the Container. It does not subscribe any
// connection, so call (*Conn).Subscribe for that.
func (n *Node) Share(feed cipher.PubKey) (err error) {

	if feed == (cipher.PubKey{}) {
		return ErrBlankFeed
	}

	// add to the Container
	if err = n.c.AddFeed(feed); err != nil {
		return
	}

	n.fs.addFeed(feed)

	return
}

// DontShare unsubscribes all conns from a feed but keeps it in the Container. Call it
// before removing a feed from the Container.
func (n *Node) DontShare(feed cipher.PubKey) (err error) {

	n.fs.delFeed(feed)

	return
}

func (n *Node) onSubscribeRemote(c *Conn, feed cipher.PubKey) (reject error) {

	if osr := n.config.OnSubscribeRemote; osr != nil {
		reject = osr(c, feed)
	}

	return
}

func (n *Node) onUnsubscribeRemote(c *Conn, feed cipher.PubKey) { //nolint:unused

	if ousr := n.config.OnUnsubscribeRemote; ousr != nil {
		ousr(c, feed)
	}

}

// Feeds the Node share. The reply is read-only
func (n *Node) Feeds() (feeds []cipher.PubKey) {
	return n.fs.list()
}

// Sharing returns true if the Node is sharing given feed
func (n *Node) Sharing(feed cipher.PubKey) (ok bool) {
	return n.fs.hasFeed(feed)
}

func (n *Node) onRootReceived(c *Conn, r *registry.Root) (err error) {

	n.callbackMu.RLock()
	orr := n.config.OnRootReceived
	n.callbackMu.RUnlock()
	if orr != nil {
		err = orr(c, r)
	}

	return
}

func (n *Node) onRootFilled(r *registry.Root) {

	n.callbackMu.RLock()
	orf := n.config.OnRootFilled
	n.callbackMu.RUnlock()
	if orf != nil {
		orf(n, r)
	}

}

// CallbacksChange lets change replace callbacks of a running node, each with one
// that may call what it found there.
func (n *Node) CallbacksChange(change func(cfg *Config)) {
	n.callbackMu.Lock()
	defer n.callbackMu.Unlock()
	change(n.config)
}

// SwapOnRootFilled atomically replaces OnRootFilled and returns the old one, so callers
// can chain handlers without racing onRootFilled.
func (n *Node) SwapOnRootFilled(next func(*Node, *registry.Root)) (prev func(*Node, *registry.Root)) {
	n.callbackMu.Lock()
	defer n.callbackMu.Unlock()
	prev = n.config.OnRootFilled
	n.config.OnRootFilled = next
	return prev
}

func (n *Node) onFillingBreaks(r *registry.Root, reason error) {

	n.callbackMu.RLock()
	brk := n.config.OnFillingBreaks
	n.callbackMu.RUnlock()
	if brk != nil {
		brk(n, r, reason)
	}

}

// SwapOnFillingBreaks atomically replaces the OnFillingBreaks callback
// and returns the previous value. Mirror of SwapOnRootFilled.
func (n *Node) SwapOnFillingBreaks(next func(*Node, *registry.Root, error)) (prev func(*Node, *registry.Root, error)) {
	n.callbackMu.Lock()
	defer n.callbackMu.Unlock()
	prev = n.config.OnFillingBreaks
	n.config.OnFillingBreaks = next
	return prev
}

// has connection to peer with given id (pk)
func (n *Node) hasPeer(id cipher.PubKey) (c *Conn, yep bool) { //nolint:unparam
	return n.pkConns.get(id)
}

// evictStalePeer closes the Conn a rejoining peer replaces, without waiting
// for its teardown, which the dialer would time out on (removeConn is identity checked).
func (n *Node) evictStalePeer(existing *Conn, id cipher.PubKey) {
	if existing == nil {
		return
	}
	n.Debugf(ConnHskPin, "[%s] evicting stale Conn for peer %s on rejoin",
		existing.String(), id.Hex())
	existing.Close() //nolint:errcheck,gosec
}

// A Stat represents Node stat
type Stat struct {
	*skyobject.Stat
	Fillavg time.Duration
}

// Stat returns statistic of the Node
func (n *Node) Stat() (s *Stat) {

	// Stat returns basic connection summary; could include bandwidth, latency.

	s = new(Stat)
	s.Stat = n.c.Stat()
	s.Fillavg = n.fillavg.Value()

	return
}

// Close closes the Node. Closing conns re-enters Node methods, so it must not hold
// Node.mx meanwhile.
func (n *Node) Close() (err error) {
	n.closeo.Do(func() {
		n.closed.Store(true)

		// Shutdown peer exchange (under n.mx — guards n.ss).
		n.mx.Lock()
		for _, s := range n.ss {
			s.shutdown()
		}
		n.mx.Unlock()

		// Close all conns, draining only shard mutexes so that removeConn can re-enter.
		n.conns.closePending()
		n.pkConns.closeAll()

		// Shutdown all transports (under n.mx — guards transport
		// fields).
		n.mx.Lock()
		tcp, udp, dmsg, rpc := n.tcp, n.udp, n.dmsg, n.rpc
		n.mx.Unlock()
		if tcp != nil {
			tcp.Close() //nolint:errcheck,gosec
		}
		if udp != nil {
			udp.Close() //nolint:errcheck,gosec
		}
		if dmsg != nil {
			dmsg.Close()
		}
		if rpc != nil {
			rpc.Close() //nolint:errcheck,gosec
		}

		// Stop the feeds actor and its feed and head goroutines, which otherwise leak. Do it
		// before closing the DB so per-head flushes see an open container.
		if n.fs != nil {
			n.fs.close()
		}

		// Close database.
		err = n.c.Close() //nolint:errcheck,gosec

		// Stop the shared idle-conn reaper and wait for it (plus any
		// other n.await goroutines) to exit.
		close(n.reaperStop)
		n.await.Wait()

	})

	return err
}

// connReaper is the Node's one idle watchdog, closing conns silent past
// idleWatchdogThreshold so the next ConnectPK re-dials. It runs until reaperStop.
func (n *Node) connReaper() {
	defer n.await.Done()
	t := time.NewTicker(idleWatchdogInterval)
	defer t.Stop()
	for {
		select {
		case <-n.reaperStop:
			return
		case <-t.C:
			n.reapIdle(time.Now())
		}
	}
}

// reapIdle probes conns silent for idleProbeAfter and closes those silent past
// idleWatchdogThreshold. The probe keeps healthy quiet conns alive.
func (n *Node) reapIdle(now time.Time) {
	n.conns.rangeActive(func(c *Conn) {
		last := c.lastActivityNs.Load()
		if last == 0 {
			// lastActivityNs is not seeded yet, so check again next tick.
			return
		}
		idle := now.Sub(time.Unix(0, last))
		if idle < idleProbeAfter {
			return
		}
		if idle < idleWatchdogThreshold {
			c.probe()
			return
		}
		n.Debugf(ConnPin, "[%s] idle watchdog: %s since last inbound, closing", c.String(), idle)
		c.Close() //nolint:errcheck,gosec
	})
}

func (n *Node) JoinSwarm(
	feed cipher.PubKey, cfg SwarmConfig) (*Swarm, error) {

	n.mx.Lock()
	defer n.mx.Unlock()

	if s, ok := n.ss[feed]; ok {
		return s, nil
	}

	s := newSwarm(n, feed, cfg)

	go s.run()

	n.ss[feed] = s

	return s, nil
}

func (n *Node) LeaveSwarm(feed cipher.PubKey) error {
	n.mx.Lock()
	defer n.mx.Unlock()

	s, ok := n.ss[feed]
	if !ok {
		return errors.New("node is not in swarm")
	}

	s.shutdown()

	delete(n.ss, feed)

	return nil
}

func (n *Node) InSwarm(feed cipher.PubKey) (*Swarm, bool) {
	n.mx.Lock()
	defer n.mx.Unlock()

	s, ok := n.ss[feed]

	return s, ok
}
