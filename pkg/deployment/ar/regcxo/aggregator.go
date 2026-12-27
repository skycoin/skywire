// Package regcxo pkg/deployment/ar/regcxo/aggregator.go c3-net-discovery
//
// AR side of bind over CXO. It subscribes to each visor's bind feed and passes the leaves
// to the Sink, sharing pkg/cxo/cxoaggregate. HTTP/UDP stays authoritative.
package regcxo

import (
	"context"
	"encoding/json"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxoaggregate"
	"github.com/skycoin/skywire/pkg/cxo/node"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
	"github.com/skycoin/skywire/pkg/cxo/sysfeed"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/deployment/ar/arfeed"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/transport/network/addrresolver"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// logTag prefixes this aggregator's log lines.
const logTag = "ar-bind-cxo aggregator"

// cxoBindLeaf maps a CXO leaf name to its transport type. The name is the type's wire
// string and matches what the visor publishes (init_ar_bind_cxo.go).
type cxoBindLeaf struct {
	name string
	t    types.Type
}

// cxoBindLeaves is the fixed set of per-type leaves the AR-bind feed carries.
var cxoBindLeaves = []cxoBindLeaf{
	{"stcpr", types.STCPR},
	{"sudph", types.SUDPH},
	{"squicr", types.QUIC},
	{"swtr", types.WT},
}

// reachLeaf is the leaf a visor states its own reachability in (see
// arfeed.ReachDecl). Not a binding: it carries no address.
const reachLeaf = "reach"

// Sink ingests bindings replicated from visor AR-bind feeds. The AR API
// satisfies it via (*api.API).IngestBindFromCXO.
type Sink interface {
	IngestBindFromCXO(ctx context.Context, reporter cipher.PubKey, tpType types.Type, la addrresolver.LocalAddresses)
	// IngestReachFromCXO takes the visor's own reachability declaration, the
	// "reach" leaf of the same feed.
	IngestReachFromCXO(reporter cipher.PubKey, d arfeed.ReachDecl)
}

// Config tunes the aggregator, with defaults for zero values. The SecKey is a required
// argument of New, because omitting it gets every subscribe refused (#4569).
type Config struct {
	ReconcileInterval time.Duration
	CleanupInterval   time.Duration
	MaxFillingTime    time.Duration
	Logger            *logging.Logger
	InMemoryDB        bool
	DataDir           string
	// Node, when set, is the host's CXO node on this port to attach to
	// (see cxoaggregate.Options.Node).
	Node *node.Node
}

// Aggregator receives visor AR-bind feeds. It is the shared
// cxoaggregate.Core plus this feed's per-type leaf decoding.
type Aggregator struct {
	core *cxoaggregate.Core
	sink Sink
	log  *logging.Logger
}

// New builds an Aggregator that forwards bind leaves to sink. sk must be the AR's secret
// key, since visors allowlist that PK from transport.address_resolver_dmsg.
func New(dmsgC *dmsg.Client, sk cipher.SecKey, sink Sink, conf Config) (*Aggregator, error) {
	if conf.Logger == nil {
		conf.Logger = logging.MustGetLogger("ar-bind-cxo")
	}
	a := &Aggregator{sink: sink, log: conf.Logger}

	core, err := cxoaggregate.New(dmsgC, sk, skyenv.DmsgVisorARBindCXOPort, cxoaggregate.Options{
		ReconcileInterval: conf.ReconcileInterval,
		CleanupInterval:   conf.CleanupInterval,
		MaxFillingTime:    conf.MaxFillingTime,
		Logger:            conf.Logger,
		LogTag:            logTag,
		InMemoryDB:        conf.InMemoryDB,
		DataDir:           conf.DataDir,
		Node:              conf.Node,
		OnRootFilled:      a.handleRootFilled,
		OnFillingBreaks: func(r *registry.Root, reason error) {
			a.log.WithError(reason).WithField("visor", cipher.PubKey(r.Pub)).
				Debug(logTag + ": root filling broke")
		},
	})
	if err != nil {
		return nil, err
	}
	a.core = core
	return a, nil
}

// Run starts the reconcile + cleanup loops. Returns immediately; the loop runs
// until ctx is canceled or Close is called. Idempotent.
func (a *Aggregator) Run(ctx context.Context) { a.core.Run(ctx) }

// Close stops the loops and tears down the CXO node. Idempotent.
func (a *Aggregator) Close() error { return a.core.Close() }

// FeedPK returns the aggregator's own CXO node identity — the AR's service PK.
func (a *Aggregator) FeedPK() cipher.PubKey { return a.core.FeedPK() }

// handleRootFilled forwards each bind leaf of a filled Root to the Sink, stored under
// r.Pub, the publishing visor.
func (a *Aggregator) handleRootFilled(r *registry.Root) {
	if r == nil || len(r.Refs) == 0 {
		return
	}
	reporter := cipher.PubKey(r.Pub)
	if reporter == (cipher.PubKey{}) {
		a.log.Debug(logTag + ": dropping root with zero publisher PK")
		return
	}
	pack, err := a.core.Container().Pack(r, treestore.Registry)
	if err != nil {
		a.log.WithError(err).Debug(logTag + ": get pack failed")
		return
	}
	var rootNode treestore.TreeNode
	if err := r.Refs[0].Value(pack, &rootNode); err != nil {
		a.log.WithError(err).Debug(logTag + ": decode root TreeNode failed")
		return
	}

	consume(a.sink, a.log, reporter, cxoaggregate.PackLeaves(pack, &rootNode))
}

// NewFeedConsumer ingests bindings from a visor's system feed, for an AR in the same
// process as TPD (see cxoaggregate.RegisterFeedConsumer).
func NewFeedConsumer(sink Sink, log *logging.Logger) cxoaggregate.FeedConsumer {
	return cxoaggregate.FeedConsumer{
		Service: sysfeed.AddressResolver,
		Consume: func(reporter cipher.PubKey, leaf cxoaggregate.Leaves) { consume(sink, log, reporter, leaf) },
	}
}

// consume decodes the per-type bind leaves and the reach leaf and ingests
// them under reporter, the visor whose feed carried them.
func consume(sink Sink, log *logging.Logger, reporter cipher.PubKey, get cxoaggregate.Leaves) {
	for _, bl := range cxoBindLeaves {
		leaf, ok := get(bl.name)
		if !ok || len(leaf) == 0 {
			continue
		}
		var la addrresolver.LocalAddresses
		if err := json.Unmarshal(leaf, &la); err != nil {
			log.WithError(err).WithField("visor", reporter).WithField("type", bl.t).
				Debug(logTag + ": bind leaf decode failed")
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		sink.IngestBindFromCXO(ctx, reporter, bl.t, la)
		cancel()
	}

	if leaf, ok := get(reachLeaf); ok && len(leaf) > 0 {
		var d arfeed.ReachDecl
		if err := json.Unmarshal(leaf, &d); err != nil {
			log.WithError(err).WithField("visor", reporter).Debug(logTag + ": reach leaf decode failed")
		} else {
			sink.IngestReachFromCXO(reporter, d)
		}
	}
}

// Ingest applies a Root the host published itself, on the node it lent this
// aggregator (see cxoaggregate.Core.Ingest).
func (a *Aggregator) Ingest(r *registry.Root) { a.core.Ingest(r) }

// Stats reports the aggregator's current state.
func (a *Aggregator) Stats() cxoaggregate.Stats { return a.core.Stats() }
