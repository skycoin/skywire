// Package arpreview pkg/deployment/ar/arpreview/arpreview.go c3-net-discovery
//
// Preview-backed lookups in the AR's CXO feed (#4584), a fast path that falls back to
// HTTP /resolve. Long-running visors should subscribe instead.
package arpreview

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxoaggregate"
	"github.com/skycoin/skywire/pkg/cxo/cxopreview"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/deployment/ar/arfeed"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgcxo"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// ErrNoEntry means the feed has no binding of that type. The feed lags the store, so
// callers should fall through rather than treat it as absent.
var ErrNoEntry = errors.New("arpreview: no binding in the AR feed")

// Resolver reads one peer's bindings out of the AR's CXO feed.
type Resolver struct {
	log    *logging.Logger
	reader *cxopreview.Reader
	arPK   cipher.PubKey

	// lastStats is diagnostic only, but Bindings is safe to call from several
	// goroutines (a dial path is), so the write needs guarding.
	mu        sync.Mutex
	lastStats cxopreview.Stats
}

// Config tunes a Resolver.
type Config struct {
	Logger *logging.Logger
	// Port is the AR's bindings-feed dmsg port; zero means
	// skyenv.DmsgARBindingsCXOPort.
	Port uint16
	// MaxObjects bounds one lookup. A correctly-shaped bucket walk needs
	// single digits; zero takes the cxopreview default.
	MaxObjects int
}

// New builds a Resolver for the AR at arPK, with the visor's own sk. It does not dial, so
// call Connect at setup, as dialing during a lookup defeats the fast path.
func New(dmsgC *dmsg.Client, sk cipher.SecKey, arPK cipher.PubKey, conf Config) (*Resolver, error) {
	if dmsgC == nil {
		return nil, errors.New("arpreview: nil dmsg client")
	}
	if arPK == (cipher.PubKey{}) {
		return nil, errors.New("arpreview: zero address-resolver public key")
	}
	if conf.Logger == nil {
		conf.Logger = logging.MustGetLogger("ar-preview")
	}
	port := conf.Port
	if port == 0 {
		port = skyenv.DmsgARBindingsCXOPort
	}
	reader, err := cxopreview.NewDMSG(dmsgcxo.Network{Client: dmsgC}, sk, port, cxopreview.Config{
		Logger:     conf.Logger,
		MaxObjects: conf.MaxObjects,
	})
	if err != nil {
		return nil, err
	}
	return NewWithReader(reader, arPK, conf.Logger), nil
}

// NewWithReader builds a Resolver over an existing preview reader, for callers that
// already own one or use native TCP.
func NewWithReader(reader *cxopreview.Reader, arPK cipher.PubKey, log *logging.Logger) *Resolver {
	if log == nil {
		log = logging.MustGetLogger("ar-preview")
	}
	return &Resolver{log: log, reader: reader, arPK: arPK}
}

// Reader exposes the underlying preview reader — for setup (dialing over a
// non-dmsg transport) and for assertions about what it is holding.
func (r *Resolver) Reader() *cxopreview.Reader { return r.reader }

// Connect opens the CXO connection to the address resolver, and keeps it open.
func (r *Resolver) Connect(ctx context.Context) error {
	return r.reader.Connect(ctx, r.arPK)
}

// Connected reports whether the connection to the AR is up.
func (r *Resolver) Connected() bool { return r.reader.Connected(r.arPK) }

// Close releases the reader's CXO node.
func (r *Resolver) Close() error { return r.reader.Close() }

// Bindings returns every binding the feed holds for pk and the lookup cost. It fetches
// only pk's bucket and retains nothing.
func (r *Resolver) Bindings(ctx context.Context, pk cipher.PubKey) (*arfeed.PeerBindings, cxopreview.Stats, error) {
	var rec *arfeed.PeerBindings
	stats, err := r.reader.Lookup(ctx, r.arPK, r.arPK, func(pack registry.Pack, root *treestore.TreeNode) error {
		segs, indices := arfeed.Segments(pk), arfeed.Indices(pk)
		node, blob := root, []byte(nil)
		for lvl, seg := range segs {
			leaf, sub, ok := cxoaggregate.ChildByIndex(pack, node, indices[lvl], seg)
			if !ok {
				// The level is not dense, from an older publisher or unreadable objects. Binary search
				// works on any sorted level at O(log N) fetches.
				leaf, sub, ok = cxoaggregate.ChildByNameSorted(pack, node, seg)
				if !ok {
					return ErrNoEntry
				}
			}
			if lvl == len(segs)-1 {
				if len(leaf) == 0 {
					return ErrNoEntry
				}
				blob = leaf
				break
			}
			if sub == nil {
				return ErrNoEntry
			}
			node = sub
		}
		peers, derr := arfeed.DecodeBucket(blob)
		if derr != nil {
			return fmt.Errorf("decode bucket %s: %w", arfeed.BucketPath(pk), derr)
		}
		got, found := peers[pk.Hex()]
		if !found || got.Empty() {
			return ErrNoEntry
		}
		rec = got
		return nil
	})
	r.mu.Lock()
	r.lastStats = stats
	r.mu.Unlock()
	if err != nil {
		return nil, stats, err
	}
	return rec, stats, nil
}

// Resolve returns one transport type's binding for pk, matching the shape of
// addrresolver.APIClient.Resolve so it can sit in front of it.
func (r *Resolver) Resolve(ctx context.Context, tType string, pk cipher.PubKey) (addrresolver.VisorData, error) {
	rec, _, err := r.Bindings(ctx, pk)
	if err != nil {
		return addrresolver.VisorData{}, err
	}
	vd := rec.Get(types.Type(tType))
	if vd == nil {
		return addrresolver.VisorData{}, ErrNoEntry
	}
	return *vd, nil
}

// LastStats reports the cost of the most recent lookup. Diagnostic only.
func (r *Resolver) LastStats() cxopreview.Stats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastStats
}

// LookupTimeout is the dial-path lookup budget, matching dmsg's resolverTimeout. A slow
// resolver must lose to the fallback, not delay it.
const LookupTimeout = 500 * time.Millisecond
