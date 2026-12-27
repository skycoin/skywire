// Package regcxo pkg/deployment/sd/regcxo/aggregator.go c3-net-discovery
//
// SD side of registration over CXO. It subscribes to each visor's feed and passes entries to
// the Sink. HTTP stays authoritative, so ingest is idempotent and no-clobber.
package regcxo

import (
	"context"
	"encoding/json"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxoaggregate"
	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	"github.com/skycoin/skywire/pkg/cxo/node"
	"github.com/skycoin/skywire/pkg/cxo/skyobject/registry"
	"github.com/skycoin/skywire/pkg/cxo/sysfeed"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/servicedisc"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// logTag prefixes this aggregator's log lines.
const logTag = "sd-reg-cxo aggregator"

// servicesLeafPath is the single leaf holding a visor's whole live service set. It must match
// the visor publisher (pkg/visor/init_sd_reg_cxo.go).
const servicesLeafPath = "services"

// servicesBatchVersion is the wire version byte of the leaf body. A Root with another version
// is skipped, and the visor's HTTP registration keeps it discoverable.
const servicesBatchVersion = 1

// ingestTimeout bounds one entry's store round trip, so a slow store skips keepalives
// instead of wedging the CXO event loop.
const ingestTimeout = 10 * time.Second

// Sink ingests service entries replicated from visor SD-registration feeds.
// The SD API satisfies it via (*api.API).IngestServiceFromCXO.
type Sink interface {
	IngestServiceFromCXO(ctx context.Context, reporter cipher.PubKey, se servicedisc.Service)
}

// Config tunes the aggregator, with defaults for zero values. The SecKey is a required
// argument of New, as an optional field was once omitted and visors refused (#4569).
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

// Aggregator receives visor SD-registration feeds. It is the shared
// cxoaggregate.Core plus this feed's batched-leaf decoding.
type Aggregator struct {
	core *cxoaggregate.Core
	sink Sink
	log  *logging.Logger
}

// New builds a CXO Node on DmsgVisorSDRegCXOPort that forwards entries to sink. sk must be
// the SD's key, so the node PK is the one gated visors allowlist.
func New(dmsgC *dmsg.Client, sk cipher.SecKey, sink Sink, conf Config) (*Aggregator, error) {
	if conf.Logger == nil {
		conf.Logger = logging.MustGetLogger("sd-reg-cxo")
	}
	a := &Aggregator{sink: sink, log: conf.Logger}

	core, err := cxoaggregate.New(dmsgC, sk, skyenv.DmsgVisorSDRegCXOPort, cxoaggregate.Options{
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

// Run starts the reconcile + cleanup loops. Returns immediately; the loop
// runs until ctx is canceled or Close is called. Idempotent.
func (a *Aggregator) Run(ctx context.Context) { a.core.Run(ctx) }

// Close stops the loops and tears down the CXO node. Idempotent.
func (a *Aggregator) Close() error { return a.core.Close() }

// FeedPK returns the aggregator's own CXO node identity — the SD's service PK.
func (a *Aggregator) FeedPK() cipher.PubKey { return a.core.FeedPK() }

// handleRootFilled decodes a filled Root's services leaf and forwards each entry to the Sink,
// with r.Pub, the visor, as reporter.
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

// NewFeedConsumer ingests service entries from a visor's system feed, for an SD in the same
// process as TPD (see cxoaggregate.RegisterFeedConsumer).
func NewFeedConsumer(sink Sink, log *logging.Logger) cxoaggregate.FeedConsumer {
	return cxoaggregate.FeedConsumer{
		Service: sysfeed.ServiceDiscovery,
		Consume: func(reporter cipher.PubKey, leaf cxoaggregate.Leaves) { consume(sink, log, reporter, leaf) },
	}
}

// consume decodes the batched services leaf and ingests every entry under
// reporter, the visor whose feed carried it.
func consume(sink Sink, log *logging.Logger, reporter cipher.PubKey, get cxoaggregate.Leaves) {
	leaf, ok := get(servicesLeafPath)
	if !ok || len(leaf) == 0 {
		// A visor with no live services publishes no leaf at all — its
		// entries are meant to lapse on the store TTL. Nothing to do.
		return
	}
	entries, ok := decodeServicesBatch(leaf)
	if !ok {
		log.WithField("visor", reporter).Debug(logTag + ": services leaf decode failed")
		return
	}
	for i := range entries {
		ctx, cancel := context.WithTimeout(context.Background(), ingestTimeout)
		sink.IngestServiceFromCXO(ctx, reporter, entries[i])
		cancel()
	}
}

// decodeServicesBatch unframes, gunzips and decodes the leaf. An unknown version returns
// ok=false, so an older SD skips it instead of misparsing.
func decodeServicesBatch(body []byte) ([]servicedisc.Service, bool) {
	version, payload, ok := cxoutils.UnframeGzip(body)
	if !ok || version != servicesBatchVersion {
		return nil, false
	}
	var out []servicedisc.Service
	if err := json.Unmarshal(payload, &out); err != nil {
		return nil, false
	}
	return out, true
}

// Ingest applies a Root the host published itself, on the node it lent this
// aggregator (see cxoaggregate.Core.Ingest).
func (a *Aggregator) Ingest(r *registry.Root) { a.core.Ingest(r) }

// Stats reports the aggregator's current state.
func (a *Aggregator) Stats() cxoaggregate.Stats { return a.core.Stats() }
