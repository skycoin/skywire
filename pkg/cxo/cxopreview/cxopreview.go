// Package cxopreview pkg/cxo/cxopreview/cxopreview.go c2-net-cxo
//
// Point reads of a remote CXO treestore feed without subscribing to it. Cost depends on
// the tree shape, and it is slower than a held copy, so measure the feed before using it.
package cxopreview

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	skycipher "github.com/skycoin/skycoin/src/cipher"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/node"
	cxotransport "github.com/skycoin/skywire/pkg/cxo/node/transport"
	"github.com/skycoin/skywire/pkg/cxo/skyobject"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
)

// ErrBudget is returned when a lookup exhausts its object or deadline budget.
var ErrBudget = errors.New("cxopreview: object budget exhausted")

// DefaultMaxObjects caps the objects one lookup may pull, so a bad or hostile Root
// cannot turn a lookup into a feed download.
const DefaultMaxObjects = 64

// DefaultResponseTimeout replaces the node's 59s default, which would pin a dial path on
// a silent peer long after the caller gave up.
const DefaultResponseTimeout = 5 * time.Second

// Stats reports what one lookup actually cost, which is the number worth
// reporting when comparing this against a subscription or an HTTP round-trip.
type Stats struct {
	// Objects is how many objects were fetched from the peer.
	Objects int
	// Bytes is their total encoded size — everything the reader touched, none
	// of which it kept.
	Bytes int
	// Elapsed is the wall time of the whole lookup, dial excluded.
	Elapsed time.Duration
}

// WalkFunc inspects the previewed tree and must not retain its arguments. It can run
// after Lookup returns, so publish its results only when Lookup returns a nil error.
type WalkFunc func(pack registry.Pack, root *treestore.TreeNode) error

// Config tunes a Reader.
type Config struct {
	Logger *logging.Logger
	// MaxObjects bounds one lookup; zero means DefaultMaxObjects.
	MaxObjects int
	// ResponseTimeout bounds a single request to the peer; zero means
	// DefaultResponseTimeout.
	ResponseTimeout time.Duration
	// DataDir, when set, backs the container with a directory instead of memory. Only the
	// schema registry is written there, not previewed objects.
	DataDir string
}

// Reader owns a CXO node used ONLY for previewing. It never subscribes to a
// feed, so its container holds nothing but the treestore schema registry.
type Reader struct {
	log  *logging.Logger
	node *node.Node
	port uint16

	maxObjects int

	// tcpAddr maps a peer PK to its TCP address for the native-TCP variant. It is an address
	// book, not a connection cache, since TCP.Connect is idempotent.
	mu      sync.Mutex
	tcpAddr map[cipher.PubKey]string
}

// NewDMSG builds a dmsg Reader on the publisher's listen port, such as
// skyenv.DmsgARBindingsCXOPort.
func NewDMSG(dmsgC *dmsg.Client, sk cipher.SecKey, port uint16, conf Config) (*Reader, error) {
	if dmsgC == nil {
		return nil, errors.New("cxopreview: nil dmsg client")
	}
	cxoNode, maxObjects, err := newNode(sk, conf)
	if err != nil {
		return nil, err
	}
	if err := cxoNode.EnableDMSG(cxotransport.NewDMSGFactory(dmsgC, port)); err != nil {
		_ = cxoNode.Close() //nolint:errcheck
		return nil, err
	}
	return &Reader{
		log:        conf.Logger,
		node:       cxoNode,
		port:       port,
		maxObjects: maxObjects,
	}, nil
}

// newNode builds the preview-only CXO node shared by both constructors.
func newNode(sk cipher.SecKey, conf Config) (*node.Node, int, error) {
	if conf.Logger == nil {
		conf.Logger = logging.MustGetLogger("cxo-preview")
	}
	cfg := node.NewConfig()
	cfg.Config = skyobject.NewConfig()
	cfg.Config.InMemoryDB = conf.DataDir == ""
	if conf.DataDir != "" {
		cfg.Config.DataDir = conf.DataDir
	}
	// Dial-only, since a listener would collide with the visor's other CXO nodes. TCP's
	// factory is still created (Listen "") so the TCP variant can dial.
	cfg.TCP.Listen = ""
	cfg.UDP.Listen = ""
	cfg.RPC = ""
	rt := conf.ResponseTimeout
	if rt <= 0 {
		rt = DefaultResponseTimeout
	}
	cfg.TCP.ResponseTimeout = rt
	cfg.UDP.ResponseTimeout = rt
	if !sk.Null() {
		cfg.SecKey = skycipher.SecKey(sk)
	}

	cxoNode, err := node.NewNode(cfg)
	if err != nil {
		return nil, 0, err
	}

	maxObjects := conf.MaxObjects
	if maxObjects <= 0 {
		maxObjects = DefaultMaxObjects
	}
	return cxoNode, maxObjects, nil
}

// NewTCP is a dial-only reader over native TCP, for in-process tests. Production readers
// use NewDMSG.
func NewTCP(sk cipher.SecKey, conf Config) (*Reader, error) {
	cxoNode, maxObjects, err := newNode(sk, conf)
	if err != nil {
		return nil, err
	}
	return &Reader{
		log:        conf.Logger,
		node:       cxoNode,
		maxObjects: maxObjects,
		tcpAddr:    make(map[cipher.PubKey]string),
	}, nil
}

// ConnectTCP dials a publisher by address and returns its public key, which is
// then the handle for Lookup.
func (r *Reader) ConnectTCP(address string) (cipher.PubKey, error) {
	tcp := r.node.TCP()
	if tcp == nil {
		return cipher.PubKey{}, errors.New("cxopreview: node has no tcp transport")
	}
	c, err := tcp.Connect(address)
	if err != nil {
		return cipher.PubKey{}, err
	}
	pk := cipher.PubKey(c.PeerID())
	r.mu.Lock()
	r.tcpAddr[pk] = address
	r.mu.Unlock()
	return pk, nil
}

// Node exposes the underlying CXO node, for tests that need to assert the
// reader really is holding nothing.
func (r *Reader) Node() *node.Node { return r.node }

// Close releases the node and every connection it holds.
func (r *Reader) Close() error {
	if r == nil || r.node == nil {
		return nil
	}
	return r.node.Close()
}

// Connect opens or reuses the connection to a publisher. Call it at setup, since Preview
// is only cheap when the connection is already open.
func (r *Reader) Connect(ctx context.Context, peerPK cipher.PubKey) error {
	_, err := r.conn(ctx, peerPK)
	return err
}

// conn returns a live connection to peerPK. ConnectPK reuses or re-dials, so no cache is
// kept here.
func (r *Reader) conn(ctx context.Context, peerPK cipher.PubKey) (*node.Conn, error) {
	if d := r.node.DMSG(); d != nil {
		return d.ConnectPK(ctx, peerPK)
	}
	r.mu.Lock()
	addr := r.tcpAddr[peerPK]
	r.mu.Unlock()
	if addr == "" {
		return nil, fmt.Errorf("cxopreview: no route to %s (call ConnectTCP first)", peerPK)
	}
	// TCP.Connect returns the existing conn for an address it already holds.
	return r.node.TCP().Connect(addr)
}

// Connected reports whether the node already holds a connection to peerPK.
func (r *Reader) Connected(peerPK cipher.PubKey) bool {
	if d := r.node.DMSG(); d != nil {
		return slices.Contains(d.Connections(), peerPK)
	}
	r.mu.Lock()
	_, ok := r.tcpAddr[peerPK]
	r.mu.Unlock()
	return ok
}

// Lookup previews feed on peerPK's conn and never subscribes. It retries an idle-closed
// conn or a Root collected mid-walk, and returns as soon as ctx expires.
func (r *Reader) Lookup(ctx context.Context, peerPK, feed cipher.PubKey, walk WalkFunc) (Stats, error) {
	var total Stats
	for attempt := 0; ; attempt++ {
		stats, retry, err := r.lookupOnce(ctx, peerPK, feed, walk)
		total.Objects += stats.Objects
		total.Bytes += stats.Bytes
		total.Elapsed += stats.Elapsed
		if retry == retryNone || attempt >= lookupAttempts-1 || ctx.Err() != nil {
			return total, err
		}
		if retry == retryRedial {
			// Drop the dead conn so ConnectPK dials a fresh one rather than
			// handing back the same corpse.
			if d := r.node.DMSG(); d != nil {
				_ = d.CloseConn(peerPK) //nolint:errcheck
			}
		}
	}
}

// lookupAttempts is the total tries per Lookup. One retry still left about 1.7% false
// misses from stale Roots.
const lookupAttempts = 3

// retryKind says how (and whether) a failed attempt is worth repeating.
type retryKind int

const (
	retryNone   retryKind = iota // the answer is real; repeating costs a round-trip for nothing
	retryReread                  // the Root went stale under us; re-preview on the same conn
	retryRedial                  // the connection is gone; drop it and dial again
)

// lookupOnce is one attempt.
func (r *Reader) lookupOnce(ctx context.Context, peerPK, feed cipher.PubKey, walk WalkFunc) (Stats, retryKind, error) {
	started := time.Now()
	c, err := r.conn(ctx, peerPK)
	if err != nil {
		return Stats{Elapsed: time.Since(started)}, retryRedial, err
	}

	type result struct {
		stats Stats
		err   error
		retry retryKind
	}
	done := make(chan result, 1)

	go func() {
		deadline, ok := ctx.Deadline()
		if !ok {
			deadline = started.Add(DefaultResponseTimeout)
		}
		bg := &boundedGetter{inner: c.Getter(), max: r.maxObjects, deadline: deadline}

		var walkErr error
		perr := c.Preview(skycipher.PubKey(feed), func(_ registry.Pack, root *registry.Root) bool {
			// Deliberately NOT the pack handed in: this one is wrapped in the
			// object/deadline budget, and counts what the lookup cost.
			pack, e := r.node.Container().Preview(root, bg)
			if e != nil {
				walkErr = fmt.Errorf("preview pack: %w", e)
				return false
			}
			if len(root.Refs) == 0 {
				walkErr = errors.New("cxopreview: previewed root has no refs")
				return false
			}
			var rootNode treestore.TreeNode
			if e := root.Refs[0].Value(pack, &rootNode); e != nil {
				walkErr = fmt.Errorf("root node: %w", e)
				return false
			}
			walkErr = walk(pack, &rootNode)
			return false // never subscribe — this is the whole point
		})
		res := result{
			stats: Stats{Objects: bg.count(), Bytes: bg.byteCount(), Elapsed: time.Since(started)},
			err:   walkErr,
		}
		switch {
		case perr != nil:
			res.err, res.retry = perr, retryRedial
		case walkErr != nil && bg.missed() > 0:
			// A fetch failed, so the pinned Root was likely collected and "not found" is untrusted.
			res.retry = retryReread
		}
		done <- res
	}()

	select {
	case res := <-done:
		return res.stats, res.retry, res.err
	case <-ctx.Done():
		return Stats{Elapsed: time.Since(started)}, retryNone, ctx.Err()
	}
}

// boundedGetter caps object count and time. Past either bound every Get fails with
// ErrBudget, which unwinds the walk instead of hanging.
type boundedGetter struct {
	inner    skyobject.Getter
	max      int
	deadline time.Time

	mu     sync.Mutex
	n      int
	bytes  int
	misses int
}

func (g *boundedGetter) Get(key skycipher.SHA256) ([]byte, error) {
	g.mu.Lock()
	over := g.n >= g.max || time.Now().After(g.deadline)
	if !over {
		g.n++
	}
	g.mu.Unlock()
	if over {
		return nil, ErrBudget
	}
	val, err := g.inner.Get(key)
	if err != nil {
		g.mu.Lock()
		g.misses++
		g.mu.Unlock()
		return nil, err
	}
	g.mu.Lock()
	g.bytes += len(val)
	g.mu.Unlock()
	return val, nil
}

func (g *boundedGetter) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.n
}

func (g *boundedGetter) byteCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.bytes
}

// missed counts fetches the peer could not answer. During a failed walk it means the
// Root was collected, not that the record is absent.
func (g *boundedGetter) missed() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.misses
}
