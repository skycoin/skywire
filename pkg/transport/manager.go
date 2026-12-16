// Package transport pkg/transport/manager.go c2-net-transport
package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cxo/cxoutils"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/netutil"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/transport/network"
	tspec "github.com/skycoin/skywire/pkg/transport/spec"
	types "github.com/skycoin/skywire/pkg/transport/types"
)

// autoTransportPerTypeTimeout bounds each per-type SaveTransport attempt in
// EnsureBestTransport, so one slow/hanging type can't starve the rest.
const autoTransportPerTypeTimeout = 15 * time.Second

const reconnectPhaseDelay = 10 * time.Second
const reconnectRemoteTimeout = 3 * time.Second
const transportReRegisterInterval = 90 * time.Second

// PersistentTransports is the wire-format pinning entry. Aliased
// from pkg/transport/spec so existing callers writing
// `transport.PersistentTransports{...}` keep compiling, while the
// canonical (WASM-clean) definition lives in the spec leaf package.
type PersistentTransports = tspec.PersistentTransports

// ManagerConfig configures a Manager.
type ManagerConfig struct {
	PubKey                    cipher.PubKey
	SecKey                    cipher.SecKey
	DiscoveryClient           DiscoveryClient
	LogStore                  LogStore
	PersistentTransportsCache []PersistentTransports
	PTpsCacheMu               sync.RWMutex
	Version                   string // Visor version for reporting to TPD
	// ARTransportLimit is a static, config-only switch for AR registration:
	//   >= 0 = register with the address resolver (default)
	//   <  0 = never register
	// It is deliberately NOT a runtime load-shed: a running visor must never
	// deregister itself from AR because it hit some transport count — AR
	// discoverability is what lets peers dial it, and dropping it silently
	// breaks reachability. Runtime load-shedding is the public-visor SD drain
	// (PublicVisorConfig.MaxTransports), which pauses SERVICE-DISCOVERY
	// registration on a DISTINCT-PEER count and resumes when it drops — see
	// pkg/app/appdisc PublicVisorUpdater.
	ARTransportLimit int
	// NoDirectTransports, when true, refuses to CREATE (dial out) any DIRECT
	// peer-to-peer transport (stcpr/sudph/stcp/squicr/swsr/swtr/webrtc). DMSG — a
	// relay through a dmsg server, not a direct p2p link — is still created, so
	// the visor keeps its always-available baseline and can still reach peers
	// over existing transports/routes. Gates only OUTBOUND creation; inbound
	// (accepted) transports are unaffected.
	NoDirectTransports bool
	// TransportCreateDeny is an advanced/testing per-type deny list: creating any
	// type listed here is refused, INCLUDING dmsg (so a test can force a
	// pure-direct or fully-offline visor). Applied on top of NoDirectTransports;
	// stored normalized (aliases resolved). Empty (default) denies nothing.
	TransportCreateDeny []types.Type
}

// RouteChecker is called before tearing down an existing transport for re-creation.
// It returns true if any active routing rule references the given transport ID,
// meaning the transport is actively carrying route traffic and must not be torn down.
type RouteChecker func(tpID uuid.UUID) bool

// Manager manages Transports.
type Manager struct {
	Logger *logging.Logger
	Conf   *ManagerConfig
	// hostedEntries returns the local links to the services this visor hosts.
	hostedEntries atomic.Pointer[func() []*Entry]
	tps           map[uuid.UUID]*ManagedTransport
	// dials runs one outbound dial per transport ID at a time.
	dials  dialFlights
	events tpEventRing
	// lastCloses is the last close event per transport id, which — unlike the
	// ring — open churn cannot evict.
	lastCloses tpLastCloseMap
	// dials counts outbound dials per type and keeps the recent failures.
	dialLog dialRecorder
	// lastInbound is when this visor last accepted an inbound transport of
	// each type — its evidence that others can reach it by that type.
	lastInbound inboundTimes
	// inboundGate decides whether a new inbound transport is taken; see
	// SetInboundGate.
	inboundGate atomic.Pointer[InboundGate]
	// restrict narrows outbound creation live, on top of Conf; see
	// SetCreateRestriction.
	restrict atomic.Int32
	// arClient is the address-resolver client (addrresolver.APIClient on native
	// builds). Typed `any` so addrresolver — which pulls net/http — stays out of
	// the TinyGo graph; recover it via the build-tagged ARClient() getter.
	arClient any
	// localMiss holds, per peer, until when EnsureLocalTransport answers
	// ErrNotLocal without asking again.
	localMiss sync.Map
	// ebc is the app-event broadcaster (*appevent.Broadcaster on native builds).
	// Typed `any` so appevent (net/rpc) stays out of the TinyGo graph; it is only
	// stored and forwarded, never method-called here.
	ebc any

	readCh chan routing.Packet
	mx     sync.RWMutex
	wg     sync.WaitGroup
	done   chan struct{}

	readyOnce sync.Once // ensure we only ready once.
	ready     chan struct{}

	factory    network.ClientFactory
	netClients map[types.Type]network.Client
	// clientsDeferred holds the network types whose client starts on the
	// first dial of that type rather than at boot (ClientDeferToDial).
	clientsDeferred map[types.Type]clientDeferred

	// routeChecker is called before tearing down an existing transport for re-creation.
	// If it returns true, the transport has active routes and must not be torn down.
	routeChecker   RouteChecker
	routeCheckerMu sync.RWMutex

	// tpdLeafPub mirrors register / deregister to the visor's CXO
	// stats publisher tree (the same tree that already carries
	// transports/<uuid>/current and timeline leaves). Set lazily by
	// the visor's stats init after the publisher is constructed; nil
	// means "no CXO publish, HTTP path only." See SetTPDLeafPublisher.
	tpdLeafPubMu sync.RWMutex
	tpdLeafPub   TPDLeafPublisher

	// regNudge signals the re-registration loop to run soon (after a short debounce).
	// Sent after accepting a new transport so it gets batch-registered quickly.
	regNudge chan struct{}

	// delQueue collects transport IDs for deferred batch deletion from TPD.
	// Transports queue their ID here on close instead of making individual HTTP calls.
	delQueue   []uuid.UUID
	delQueueMu sync.Mutex
	delNudge   chan struct{}

	// cascadeHandler handles cascade protocol packets (route ID 0) on any transport.
	cascadeHandler   func(p routing.Packet, mt *ManagedTransport)
	cascadeHandlerMu sync.RWMutex

	// dhtHandler handles DHT protocol packets (route ID 0) on any transport.
	dhtHandler   func(p routing.Packet, mt *ManagedTransport)
	dhtHandlerMu sync.RWMutex

	// setupRPCHandler handles RSN RPC relay packets (route ID 0) on any transport.
	setupRPCHandler   func(p routing.Packet, mt *ManagedTransport)
	setupRPCHandlerMu sync.RWMutex

	// visorRPCHandler handles visor RPC packets (route ID 0) on any transport.
	visorRPCHandler   func(p routing.Packet, mt *ManagedTransport)
	visorRPCHandlerMu sync.RWMutex
	// skynetFwdHandler handles skynet forward packets (route ID 0).
	skynetFwdHandler   func(p routing.Packet, mt *ManagedTransport)
	skynetFwdHandlerMu sync.RWMutex
	// appDirectHandler handles direct skywire-network app dial packets
	// (route ID 0). Set by the visor at init when it brings up its
	// AppDirect VStreamMux.
	appDirectHandler   func(p routing.Packet, mt *ManagedTransport)
	appDirectHandlerMu sync.RWMutex
	// tpCloseHooks are fired once, with the transport's id, when a transport
	// closes. The VStream muxes register here so the streams that rode it are
	// closed: nothing else ever tells them, and a stream on a dead transport
	// gets neither the peer's FIN nor a local reader that can notice.
	tpCloseHooks   []func(uuid.UUID) int
	tpCloseHooksMu sync.RWMutex
}

// OnTransportClosed registers fn to be called with a transport's id when that
// transport closes, for either reason (closeWith or the manager shutting down).
// Hooks are fired outside every manager lock, in registration order; fn must
// not block. Registration is for the life of the manager.
func (tm *Manager) OnTransportClosed(fn func(uuid.UUID) int) {
	if fn == nil {
		return
	}
	tm.tpCloseHooksMu.Lock()
	tm.tpCloseHooks = append(tm.tpCloseHooks, fn)
	tm.tpCloseHooksMu.Unlock()
}

// fireTransportClosed runs the close hooks for id. The slice is copied under
// the lock and the hooks called without it, so a hook is free to call back
// into the manager.
func (tm *Manager) fireTransportClosed(id uuid.UUID) {
	tm.tpCloseHooksMu.RLock()
	hooks := append([]func(uuid.UUID) int(nil), tm.tpCloseHooks...)
	tm.tpCloseHooksMu.RUnlock()
	for _, fn := range hooks {
		fn(id)
	}
}

// NewManager creates a Manager with the provided configuration and transport factories.
// 'factories' should be ordered by preference.
// arClient must be an addrresolver.APIClient (native builds); ebc an
// *appevent.Broadcaster. Both are typed `any` to keep addrresolver (net/http)
// and appevent (net/rpc) out of the TinyGo graph — concrete callers are
// unaffected since a concrete value satisfies `any`.
func NewManager(log *logging.Logger, arClient any, ebc any, config *ManagerConfig, factory network.ClientFactory) (*Manager, error) {
	if log == nil {
		log = logging.MustGetLogger("tp_manager")
	}
	tm := &Manager{
		Logger:     log,
		Conf:       config,
		tps:        make(map[uuid.UUID]*ManagedTransport),
		readCh:     make(chan routing.Packet, 20),
		done:       make(chan struct{}),
		ready:      make(chan struct{}),
		netClients: make(map[types.Type]network.Client),
		arClient:   arClient,
		factory:    factory,
		ebc:        ebc,
		regNudge:   make(chan struct{}, 1),
		delNudge:   make(chan struct{}, 1),
	}
	return tm, nil
}

// InitDmsgClient initilizes the dmsg client and also adds dmsgC to the factory
func (tm *Manager) InitDmsgClient(ctx context.Context, dmsgC *dmsg.Client) {
	tm.factory.DmsgC = dmsgC
	tm.InitClient(ctx, types.DMSG, 0)
}

// Serve starts all network clients and starts accepting connections
// from all those clients
// Additionally, it runs cleanup and persistent reconnection routines
func (tm *Manager) Serve(ctx context.Context) {
	// for cleanup, reconnect, re-registration, deferred deletion, and
	// transport-maintenance goroutines (the latter replaces what used
	// to be 2 goroutines per ManagedTransport)
	tm.wg.Add(7)
	go tm.cleanupTransports(ctx)
	go tm.runReconnectPersistent(ctx)
	go tm.runReRegisterTransports(ctx)
	go tm.runDeferredDeletions(ctx)
	go tm.runTransportMaintenance(ctx)
	go func() { defer tm.wg.Done(); tm.serveLockWatchdog(ctx.Done()) }()
	tm.Logger.Debug("transport manager is serving.")
}

// runTransportMaintenance drives the periodic per-transport work
// (LogStore flush + transport-level ping) from a single central
// goroutine. Replaces the previous design where each ManagedTransport
// ran its own logLoop and pingLoop goroutines plus tickers.
//
// On a hub visor with hundreds of automatic transports the old
// per-transport tickers were the dominant cost in runtime-scheduler
// CPU: 460 transports × (one 3s ticker + one 30s ticker) = ~150
// scheduler wake-ups per second across the visor, the vast majority
// for no-op work (logMod() reporting nothing changed). pprof captured
// that as a 55% slice of total samples in runtime.mcall +
// runtime.findRunnable + futex on a steady-state idle visor.
//
// Centralizing collapses those wake-ups to a few tickers regardless of
// transport count, and drops ~2N goroutines from the steady-state count.
// pingTicker fires every pingSlotTick and pings only the transports whose
// slot is due, so the pings go out spread over their interval.
func (tm *Manager) runTransportMaintenance(ctx context.Context) {
	defer tm.wg.Done()

	logTicker := time.NewTicker(logWriteInterval)
	pingTicker := time.NewTicker(pingSlotTick)
	bwProbeTicker := time.NewTicker(bwProbeInterval)
	defer logTicker.Stop()
	defer pingTicker.Stop()
	defer bwProbeTicker.Stop()

	var tick int
	for {
		select {
		case <-ctx.Done():
			return
		case <-tm.done:
			return
		case <-logTicker.C:
			tm.recordAllTransportLogs()
		case <-pingTicker.C:
			tm.pingDueTransports(tick)
			tick++
		case <-bwProbeTicker.C:
			tm.probeUnmeasuredTransports()
		}
	}
}

const (
	// bwProbeInterval is how often the maintenance loop runs a bounded
	// bandwidth-probe pass.
	bwProbeInterval = 90 * time.Second
	// maxBwProbesPerPass caps how many transports are actively probed per pass,
	// so the fleet-wide overhead stays a trickle (each probe ≈ 11 KB).
	maxBwProbesPerPass = 3
	// bwProbeStaleness is how long a transport's throughput estimate is trusted
	// before it's eligible for a re-probe.
	bwProbeStaleness = 30 * time.Minute
)

// probeUnmeasuredTransports sends a packet-pair bandwidth probe to a bounded
// number of transports that have NO throughput estimate yet (passive
// observation never saw enough traffic) OR whose estimate is stale — never more
// than maxBwProbesPerPass per pass. Actively-carrying transports already have a
// passive estimate, so they are skipped: real traffic is the best probe and it
// costs nothing.
func (tm *Manager) probeUnmeasuredTransports() {
	tm.mx.RLock()
	snapshot := make([]*ManagedTransport, 0, len(tm.tps))
	for _, mt := range tm.tps {
		snapshot = append(snapshot, mt)
	}
	tm.mx.RUnlock()

	now := time.Now().UnixNano()
	staleBefore := now - bwProbeStaleness.Nanoseconds()
	sent := 0
	for _, mt := range snapshot {
		if sent >= maxBwProbesPerPass {
			return
		}
		if mt.getTransport() == nil {
			continue // not ready
		}
		// Skip transports that already have a fresh estimate (passive or a
		// recent probe). Probe only the never-measured or long-stale ones.
		if mt.GetThroughputBps() > 0 && mt.bwLastProbeNanos.Load() > staleBefore {
			continue
		}
		if last := mt.bwLastProbeNanos.Load(); last > staleBefore {
			continue // probed recently
		}
		mt.sendBwProbe()
		sent++
	}
}

// recordAllTransportLogs flushes every live transport's in-memory log
// entry to the LogStore. The store is an in-memory map (see
// init_transport.go's logS = transport.InMemoryTransportLogStore())
// so each flush is a single mutex-protected write; iterating all
// transports inline is cheap and avoids spawning per-flush goroutines.
func (tm *Manager) recordAllTransportLogs() {
	tm.mx.RLock()
	snapshot := make([]*ManagedTransport, 0, len(tm.tps))
	for _, mt := range tm.tps {
		snapshot = append(snapshot, mt)
	}
	tm.mx.RUnlock()

	now := time.Now().UnixNano()
	for _, mt := range snapshot {
		mt.recordLog()
		// Passively fold this interval's observed goodput into the transport's
		// throughput estimate — same cadence as the log flush, no extra traffic.
		mt.sampleThroughput(now)
	}
}

// pingSlotTick is how often the maintenance loop pings the transports whose
// turn it is. Each transport keeps its own transportPingInterval and, for
// sudph, sudphKeepaliveInterval; its slot only places it within them.
const pingSlotTick = time.Second

// pingSlot is the tick, out of slots, on which the transport with id is
// pinged. It depends on the id alone, so each transport keeps its interval.
func pingSlot(id uuid.UUID, slots int) int {
	h := fnv.New32a()
	h.Write(id[:])                        //nolint:errcheck,gosec // fnv never fails
	return int(h.Sum32() % uint32(slots)) //nolint:gosec // slots is a small positive constant
}

// pingDueTransports pings the transports whose slot comes up on tick: every
// transport once per transportPingInterval, and a sudph one also once per
// sudphKeepaliveInterval. Sweeping them all at once sent a burst of a few
// hundred packets to as many addresses, and a home router with several
// visors behind it showed that as latency spikes for everything else.
//
// Concurrency: tickPing's sendTransportPing path does a small Write on
// the underlying transport (15-byte ping packet) that can in principle
// block on a stalled remote, so at most pingFanoutWorkers run at once.
func (tm *Manager) pingDueTransports(tick int) {
	const (
		pingSlots  = int(transportPingInterval / pingSlotTick)
		sudphSlots = int(sudphKeepaliveInterval / pingSlotTick)
	)
	tm.mx.RLock()
	var snapshot []*ManagedTransport
	for _, mt := range tm.tps {
		id := mt.Entry.ID
		if pingSlot(id, pingSlots) == tick%pingSlots ||
			(mt.Entry.Type == types.SUDPH && pingSlot(id, sudphSlots) == tick%sudphSlots) {
			snapshot = append(snapshot, mt)
		}
	}
	tm.mx.RUnlock()

	const pingFanoutWorkers = 32
	sem := make(chan struct{}, pingFanoutWorkers)
	var wg sync.WaitGroup
	for _, mt := range snapshot {
		sem <- struct{}{}
		wg.Add(1)
		go func(mt *ManagedTransport) {
			defer wg.Done()
			defer func() { <-sem }()
			mt.tickPing()
		}(mt)
	}
	wg.Wait()
}

func (tm *Manager) runReconnectPersistent(ctx context.Context) {
	defer tm.wg.Done()
	ticker := time.NewTicker(reconnectPhaseDelay)
	defer ticker.Stop()
	tm.reconnectPersistent(ctx)
	for {
		select {
		case <-ticker.C:
			tm.reconnectPersistent(ctx)
			// Reset to wait full timeout no matter how long the last phase took.
			// Using Reset instead of creating a new ticker avoids leaking the old one.
			ticker.Reset(reconnectPhaseDelay)
		case <-tm.done:
			return
		case <-ctx.Done():
			return
		}
	}
}

func (tm *Manager) reconnectPersistent(ctx context.Context) {
	for _, remote := range tm.getPTpsCache() {
		tm.Logger.Debugf("Reconnecting to persistent transport to %s, type %s", remote.PK, remote.NetType)
		deadlined, cancel := context.WithTimeout(ctx, reconnectRemoteTimeout)
		_, err := tm.saveTransportInternal(deadlined, remote.PK, remote.NetType, LabelUser, SaveTransportOptions{})
		if err != nil {
			tm.Logger.WithError(err).
				WithField("remote_pk", remote.PK).
				WithField("network_type", remote.NetType).
				Warnf("Cannot connect to persistent remote")
		}
		cancel()
	}
}

func (tm *Manager) runReRegisterTransports(ctx context.Context) {
	defer tm.wg.Done()
	ticker := time.NewTicker(transportReRegisterInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			tm.reRegisterTransports(ctx)
		case <-tm.regNudge:
			// New transport accepted — debounce 5s to batch concurrent accepts,
			// then register all transports in one call.
			tm.Logger.Debug("Registration nudge received, debouncing...")
			select {
			case <-time.After(5 * time.Second):
			case <-tm.done:
				return
			case <-ctx.Done():
				return
			}
			// Drain any additional nudges that arrived during debounce
			for {
				select {
				case <-tm.regNudge:
				default:
					goto register
				}
			}
		register:
			tm.reRegisterTransports(ctx)
			ticker.Reset(transportReRegisterInterval)
		case <-tm.done:
			return
		case <-ctx.Done():
			return
		}
	}
}

// queueDeletion adds a transport ID to the deferred deletion queue.
// Called by ManagedTransport.close() instead of making individual HTTP calls.
func (tm *Manager) queueDeletion(id uuid.UUID) {
	tm.delQueueMu.Lock()
	tm.delQueue = append(tm.delQueue, id)
	tm.delQueueMu.Unlock()
	// Non-blocking nudge
	select {
	case tm.delNudge <- struct{}{}:
	default: // nudge already pending
	}
}

const deletionDebounce = 5 * time.Second

// runDeferredDeletions batch-deletes transport IDs that were queued by closing transports.
// Uses the same debounce pattern as registration nudges to avoid flooding TPD.
func (tm *Manager) runDeferredDeletions(ctx context.Context) {
	defer tm.wg.Done()
	for {
		select {
		case <-tm.delNudge:
			// Debounce: wait for burst of closures to settle
			tm.Logger.Debug("Deletion nudge received, debouncing...")
			select {
			case <-time.After(deletionDebounce):
			case <-tm.done:
				tm.flushDeletionQueue()
				return
			case <-ctx.Done():
				return
			}
			// Drain any additional nudges
			for {
				select {
				case <-tm.delNudge:
				default:
					goto flush
				}
			}
		flush:
			tm.flushDeletionQueue()
		case <-tm.done:
			tm.flushDeletionQueue()
			return
		case <-ctx.Done():
			return
		}
	}
}

// flushDeletionQueue batch-deletes all queued transport IDs from TPD.
func (tm *Manager) flushDeletionQueue() {
	tm.delQueueMu.Lock()
	ids := tm.delQueue
	tm.delQueue = nil
	tm.delQueueMu.Unlock()

	if len(ids) == 0 {
		return
	}

	// CXO-authoritative deregister: when the CXO leaf publisher is wired, publishing
	// a tombstone (transports/<id>/tombstone) on our TreeStore feed IS the deregister
	// signal — TPD's cxoaggregator dispatches it to DeregisterTransportFromCXO. That
	// makes the HTTP DeleteTransports redundant, so skip it: an old deployed TPD with
	// no /transports/delete-batch endpoint forces the per-ID sequential fallback,
	// which hits the 30-req/min rate limit (429s) and diverges the local↔TPD views
	// for no benefit. HTTP delete stays as the fallback ONLY when there is no CXO
	// publisher (a TPD/visor pairing without CXO).
	if tm.tpdLeafPublisher() != nil {
		// Snapshot model: re-publish our full transport list; currentBareEntries
		// already excludes the just-closed ids, so TPD reconciles them away
		// (absence = deletion). No tombstone leaf, no HTTP delete.
		tm.Logger.Debugf("Deregistering %d transports via CXO transport-list snapshot", len(ids))
		tm.publishTPDList(tm.currentBareEntries())
		return
	}

	tm.Logger.Debugf("Batch deleting %d transports from TPD (HTTP fallback; no CXO publisher)", len(ids))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	deleted, err := tm.Conf.DiscoveryClient.DeleteTransports(ctx, ids)
	cancel()
	if err != nil {
		tm.Logger.WithError(err).Warnf("Batch delete completed with error: %d/%d deleted", deleted, len(ids))
	} else {
		tm.Logger.Debugf("Batch deleted %d/%d transports from TPD", deleted, len(ids))
	}
}

func (tm *Manager) reRegisterTransports(ctx context.Context) {
	// Bandwidth and latency are no longer carried in re-registration
	// — visors publish those on their own CXO telemetry feed
	// (pkg/cxo/treestore) and serve them via HTTP-over-DMSG. TPD
	// becomes a pull-side aggregator. Re-registration is purely a
	// liveness signal for the bare transport list now.
	tm.mx.RLock()
	bareEntries := make([]*Entry, 0, len(tm.tps))
	for _, tp := range tm.tps {
		if tp.Closed() {
			continue
		}
		// Skip self-loop transports. They are diagnostic-only — both
		// edges are the same PK so they never appear in real routes.
		// Publishing them to TPD or the DHT would mislead other
		// visors' pathfinders into considering them legitimate
		// network state.
		if tp.Entry.Edges[0] == tp.Entry.Edges[1] {
			continue
		}
		bareEntries = append(bareEntries, &tp.Entry)
	}
	tm.mx.RUnlock()

	// CXO-authoritative registration (symmetry with the deregister flip in
	// flushDeletionQueue): when the CXO leaf publisher is wired, publish the entry
	// leaves on our TreeStore feed — TPD's cxoaggregator ingests them via
	// RegisterTransportFromCXO — and skip the HTTP re-register. HTTP re-register
	// stays as the fallback only when there is no CXO publisher.
	//
	// NOTE: this keeps the per-transport delta model (entry leaves + tombstones).
	// The cleaner unification is a single snapshot leaf (publish the whole list; TPD
	// reconciles, absence = deletion) — that removes the separate register/deregister
	// paths and is self-healing. Tracked as a follow-up.
	if tm.tpdLeafPublisher() != nil {
		// Snapshot model: publish the full transport list as one leaf; TPD reconciles
		// (register new + deregister absent). Replaces per-transport entry/tombstone.
		tm.Logger.Debugf("Publishing %d transports to TPD via CXO transport-list snapshot", len(bareEntries))
		tm.publishTPDList(bareEntries)
		return
	}

	// Empty publish IS still useful: when our last real transport
	// goes away, downstream readers (DHT entries, TPD aggregator)
	// otherwise keep serving the previous stale list under our PK
	// indefinitely. Republishing the empty list with a fresh sequence
	// cleans them up.
	tm.Logger.Debugf("Re-registering %d transports with discovery (HTTP fallback; no CXO publisher)", len(bareEntries))
	if err := tm.Conf.DiscoveryClient.RegisterTransportsV3(ctx, tm.Conf.Version, bareEntries...); err != nil {
		tm.Logger.WithError(err).Warn("Failed to re-register transports with discovery")
	} else {
		tm.Logger.Debugf("Successfully re-registered %d transports", len(bareEntries))
	}
}

func (tm *Manager) getPTpsCache() []PersistentTransports {
	tm.Conf.PTpsCacheMu.Lock()
	defer tm.Conf.PTpsCacheMu.Unlock()

	return tm.Conf.PersistentTransportsCache
}

// TPDLeafPublisher is the contract the transport manager uses to
// mirror register / deregister events into a CXO publisher tree
// consumed by TPD's aggregator. *treestore.Publisher already
// satisfies this; declaring it as an interface keeps the transport
// package free of a cxo/treestore dependency. Wired by
// pkg/visor/init_stats.go after the publisher is built.
type TPDLeafPublisher interface {
	Put(path string, value []byte) error
	Delete(path string) error
}

// SetTPDLeafPublisher installs (or clears, if nil) the CXO publisher
// hook used to mirror transport register / deregister leaves to TPD.
// Safe to call after Serve has started — the next register tick or
// flushDeletionQueue picks it up. Calling with nil disables CXO
// mirroring without affecting the HTTP register path.
func (tm *Manager) SetTPDLeafPublisher(p TPDLeafPublisher) {
	tm.tpdLeafPubMu.Lock()
	tm.tpdLeafPub = p
	tm.tpdLeafPubMu.Unlock()
}

func (tm *Manager) tpdLeafPublisher() TPDLeafPublisher {
	tm.tpdLeafPubMu.RLock()
	defer tm.tpdLeafPubMu.RUnlock()
	return tm.tpdLeafPub
}

// TPDLeafPublisherSet reports whether CXO mirroring is installed.
//
// When it is, this visor publishes its FULL transport list as one snapshot leaf
// and TPD's aggregator reconciles against it — absence means deletion, and a
// missed update self-heals on the next publish (see publishTPDList). That makes
// the HTTP publish-then-verify reconciliation redundant in both directions: a
// stale TPD entry disappears because it is not in the next snapshot, and a
// dropped registration is re-asserted by it. Callers use this to skip that work
// and keep it only for visors where CXO publishing is off or unavailable.
func (tm *Manager) TPDLeafPublisherSet() bool { return tm.tpdLeafPublisher() != nil }

// currentBareEntries returns this visor's live, non-self-loop transport entries —
// the authoritative set it publishes to TPD. Closed transports are excluded even if
// the manager's GC ticker hasn't removed them from tm.tps yet, so a just-torn-down
// transport is absent from the snapshot immediately.
func (tm *Manager) currentBareEntries() []*Entry {
	tm.mx.RLock()
	defer tm.mx.RUnlock()
	out := make([]*Entry, 0, len(tm.tps))
	for _, tp := range tm.tps {
		if tp.Closed() {
			continue
		}
		// Self-loop transports (both edges the same PK) are diagnostic-only and must
		// never reach TPD/DHT — they'd mislead other visors' pathfinders.
		if tp.Entry.Edges[0] == tp.Entry.Edges[1] {
			continue
		}
		out = append(out, &tp.Entry)
	}
	return out
}

// tpdListPath is the CXO leaf path for the transport-list discovery snapshot.
// It is a TOP-LEVEL leaf (a direct child of the feed Root), deliberately NOT
// nested under "transports/" with the per-transport telemetry subtrees.
//
// Why top-level: TPD fills the entire Root before it can read any leaf, and the
// announce conn is short-lived, so the fill routinely breaks partway (see the
// aggregator's partial-fill recovery). CXO fills top-down, and the Root has only
// a handful of top-level children ("transports", "tiers", "services", this) — so
// this leaf's inline bytes live in the Root's first (single-page) child index,
// fetched in the first round-trips and almost always present even in a truncated
// fill. Under the old "transports/list" path it was one of hundreds of children
// of the "transports" node and sorted LAST (uuids begin with a hex digit, "list"
// with 'l'), so a large visor's fill broke long before reaching it and discovery
// converged only slowly. TPD reads this path first and falls back to the legacy
// "transports/list" for visors that predate this change.
const tpdListPath = "tp-list"

// publishTPDList publishes this visor's full transport list as a single CXO snapshot
// leaf (tpdListPath). TPD's cxoaggregator RECONCILES against it — registers every
// entry and deregisters any of this visor's transports absent from the list — so a
// removed transport needs no explicit tombstone (absence = deletion) and a missed
// update self-heals on the next publish. This is the declarative unification of the
// former per-transport entry (register) + tombstone (deregister) delta leaves; only
// telemetry (transports/<id>/current, timeline) stays per-transport-addressed.
func (tm *Manager) publishTPDList(entries []*Entry) {
	pub := tm.tpdLeafPublisher()
	if pub == nil {
		return
	}
	if entries == nil {
		entries = []*Entry{} // publish an explicit empty list (last transport gone)
	} else if hosted := tm.hostedEntries.Load(); hosted != nil {
		// A nil list is the shutdown publish, which withdraws these too.
		entries = append(entries[:len(entries):len(entries)], (*hosted)()...)
	}
	// Publish the COMPACT form: every entry's Edges repeats this visor's own
	// PK (TPD knows it as the reporter) and carries a derivable transport ID,
	// so the full form wastes ~62% of the leaf on redundancy. TPD reconstructs
	// full entries via transport.EntryFromCompact(reporter, ce). A smaller
	// leaf also fills in fewer CXO round-trips, which matters because the
	// discovery leaf must land inside the announce conn's (short) lifetime.
	self := tm.Conf.PubKey
	compact := make([]CompactEntry, 0, len(entries))
	for _, e := range entries {
		compact = append(compact, e.ToCompact(self))
	}
	body, err := json.Marshal(struct {
		Version string         `json:"version,omitempty"`
		Compact []CompactEntry `json:"c"`
	}{Version: tm.Conf.Version, Compact: compact})
	if err != nil {
		tm.Logger.WithError(err).Debug("Failed to marshal transport list leaf")
		return
	}
	// CXO stores and propagates object bytes verbatim, so the leaf travels
	// uncompressed unless the publisher compresses it — and this one is a
	// JSON array of near-identical records, which gzip crushes. TPD's reader
	// has been self-describing since #4105 (cxoutils.Gunzip magic-byte-detects
	// and passes raw bodies through), so an aggregator that predates this
	// still reads the feed and a visor that predates it still publishes raw.
	if err := pub.Put(tpdListPath, cxoutils.Gzip(body)); err != nil {
		tm.Logger.WithError(err).Debug("Failed to publish transport list leaf to CXO")
	}
}

// SetPTpsCache sets the PersistentTransportsCache
func (tm *Manager) SetPTpsCache(pTps []PersistentTransports) {
	tm.Conf.PTpsCacheMu.Lock()
	defer tm.Conf.PTpsCacheMu.Unlock()

	tm.Conf.PersistentTransportsCache = pTps
}

// SetCascadeHandler sets the handler for cascade protocol packets (route ID 0).
// Called by the router to register its cascade handler.
func (tm *Manager) SetCascadeHandler(h func(p routing.Packet, mt *ManagedTransport)) {
	// Lock-ordering rule (all Set*Handler funcs): NEVER hold the handler
	// mutex while taking tm.mx. acceptTransport does the reverse — it holds
	// tm.mx (write) while reading the handlers under handlerMu.RLock — so a
	// setter that held handlerMu across tm.mx.RLock deadlocked the whole
	// manager the moment an inbound transport was being accepted while an
	// init module installed its handler (AB-BA; live-caught: the visor's
	// entire transport layer, RPC and hypervisor UI wedged from boot).
	tm.cascadeHandlerMu.Lock()
	tm.cascadeHandler = h
	tm.cascadeHandlerMu.Unlock()
	// Propagate to existing transports (local h, no handlerMu held).
	tm.mx.RLock()
	for _, mt := range tm.tps {
		mt.cascadeHandler = h
	}
	tm.mx.RUnlock()
}

// ShouldRegisterAR returns false if the AR transport limit is negative
// (never register). Callers should check this during visor initialization.
func (tm *Manager) ShouldRegisterAR() bool {
	return tm.Conf.ARTransportLimit >= 0
}

// SetDHTHandler sets the handler for DHT protocol packets (route ID 0).
func (tm *Manager) SetDHTHandler(h func(p routing.Packet, mt *ManagedTransport)) {
	tm.dhtHandlerMu.Lock()
	tm.dhtHandler = h
	tm.dhtHandlerMu.Unlock() // see SetCascadeHandler: never hold handlerMu across tm.mx
	tm.mx.RLock()
	for _, mt := range tm.tps {
		mt.dhtHandler = h
	}
	tm.mx.RUnlock()
}

// SetVisorRPCHandler sets the handler for visor RPC packets (route ID 0).
func (tm *Manager) SetVisorRPCHandler(h func(p routing.Packet, mt *ManagedTransport)) {
	tm.visorRPCHandlerMu.Lock()
	tm.visorRPCHandler = h
	tm.visorRPCHandlerMu.Unlock() // see SetCascadeHandler: never hold handlerMu across tm.mx
	tm.mx.RLock()
	for _, mt := range tm.tps {
		mt.visorRPCHandler = h
	}
	tm.mx.RUnlock()
}

// SetSkynetForwardHandler sets the handler for skynet forward packets (route ID 0).
func (tm *Manager) SetSkynetForwardHandler(h func(p routing.Packet, mt *ManagedTransport)) {
	tm.skynetFwdHandlerMu.Lock()
	tm.skynetFwdHandler = h
	tm.skynetFwdHandlerMu.Unlock() // see SetCascadeHandler: never hold handlerMu across tm.mx
	tm.mx.RLock()
	for _, mt := range tm.tps {
		mt.skynetFwdHandler = h
	}
	tm.mx.RUnlock()
}

// SetAppDirectHandler sets the handler for direct skywire-network app dial
// packets (route ID 0). Used by the visor to deliver inbound direct-dial
// streams to the per-app server-side accept loop without route setup.
func (tm *Manager) SetAppDirectHandler(h func(p routing.Packet, mt *ManagedTransport)) {
	tm.appDirectHandlerMu.Lock()
	tm.appDirectHandler = h
	tm.appDirectHandlerMu.Unlock() // see SetCascadeHandler: never hold handlerMu across tm.mx
	tm.mx.RLock()
	for _, mt := range tm.tps {
		mt.appDirectHandler = h
	}
	tm.mx.RUnlock()
}

// applyHandlers copies the manager's current route-ID-0 packet handlers onto
// mTp. Call it once mTp is in tm.tps: the Set*Handler propagation walks that
// map, so a transport that copied the handlers before its dial (which can
// take up to ~20s) and was inserted afterwards kept nil/stale handlers for
// life — every handler registered in between (init_services binds the skynet
// and app-direct muxes while a persistent transport is still dialing) was
// missed, and those packets fell through to the router as "unknown packet
// type". Symptom: a browser tab whose only transport dropped every inbound
// app-direct ack from its host.
func (tm *Manager) applyHandlers(mTp *ManagedTransport) {
	tm.cascadeHandlerMu.RLock()
	mTp.cascadeHandler = tm.cascadeHandler
	tm.cascadeHandlerMu.RUnlock()
	tm.dhtHandlerMu.RLock()
	mTp.dhtHandler = tm.dhtHandler
	tm.dhtHandlerMu.RUnlock()
	tm.setupRPCHandlerMu.RLock()
	mTp.setupRPCHandler = tm.setupRPCHandler
	tm.setupRPCHandlerMu.RUnlock()
	tm.visorRPCHandlerMu.RLock()
	mTp.visorRPCHandler = tm.visorRPCHandler
	tm.visorRPCHandlerMu.RUnlock()
	tm.skynetFwdHandlerMu.RLock()
	mTp.skynetFwdHandler = tm.skynetFwdHandler
	tm.skynetFwdHandlerMu.RUnlock()
	tm.appDirectHandlerMu.RLock()
	mTp.appDirectHandler = tm.appDirectHandler
	tm.appDirectHandlerMu.RUnlock()
}

// SetSetupRPCHandler sets the handler for RSN RPC relay packets (route ID 0).
func (tm *Manager) SetSetupRPCHandler(h func(p routing.Packet, mt *ManagedTransport)) {
	tm.setupRPCHandlerMu.Lock()
	tm.setupRPCHandler = h
	tm.setupRPCHandlerMu.Unlock() // see SetCascadeHandler: never hold handlerMu across tm.mx
	tm.mx.RLock()
	for _, mt := range tm.tps {
		mt.setupRPCHandler = h
	}
	tm.mx.RUnlock()
}

// SetRouteChecker sets the callback used to determine if a transport has active routes.
// When set, transport re-creation is blocked for transports that are currently
// referenced by routing rules, protecting in-flight route traffic.
func (tm *Manager) SetRouteChecker(rc RouteChecker) {
	tm.routeCheckerMu.Lock()
	defer tm.routeCheckerMu.Unlock()
	tm.routeChecker = rc
}

// hasActiveRoutes calls the registered RouteChecker to test if tpID is in use.
// Returns false (safe to tear down) when no checker is registered.
func (tm *Manager) hasActiveRoutes(tpID uuid.UUID) bool {
	tm.routeCheckerMu.RLock()
	rc := tm.routeChecker
	tm.routeCheckerMu.RUnlock()
	if rc == nil {
		return false
	}
	return rc(tpID)
}

// InitClient initilizes a network client.
//
// Safe to call again for a netType that already has one — ReinitiateModule
// ("stcpr" et al, api_network.go) and the SUDPH retry in init_transport.go both
// do. The previous client is closed before being replaced.
func (tm *Manager) InitClient(ctx context.Context, netType types.Type, port int) {
	client, err := tm.factory.MakeClient(netType, port)
	if err != nil {
		if errors.Is(err, network.ErrWebRTCUnavailable) {
			// Expected on a runtime with no peer connection (a plain Web
			// Worker): the type is simply not offered here, not broken.
			tm.Logger.WithError(err).Infof("Not registering %s transport client in this runtime", netType)
			return
		}
		// Do NOT install the result. MakeClient yields a nil client alongside
		// its error, and storing that used to replace a perfectly good client
		// with nothing — a failed re-init took down a working network type.
		tm.Logger.WithError(err).Warnf("Cannot initialize %s transport client; keeping the existing one", netType)
		return
	}

	// Swap under the lock, close outside it: a client's Close tears down its
	// listener and waits on its serve goroutines, which is not work to do while
	// holding the manager lock every dial and accept contends for.
	tm.mx.Lock()
	prev := tm.netClients[netType]
	tm.netClients[netType] = client
	delete(tm.clientsDeferred, netType)
	tm.mx.Unlock()

	// Without this the evicted client leaked. Its 90s AR re-registration loop
	// exits only on the done channel that genericClient.Close closes, so an
	// orphan kept POSTing /bind/<type> advertising the OLD port and fighting
	// the live client for the address-resolver record, plus a leaked
	// acceptTransports goroutine. Each re-init added another.
	if prev != nil && prev != client {
		if cerr := prev.Close(); cerr != nil {
			tm.Logger.WithError(cerr).Debugf("Closing replaced %s transport client", netType)
		}
	}

	tm.runClient(ctx, netType)

	// Transport Manager is 'ready' once we have successfully initilized
	// with at least one transport client.
	tm.readyOnce.Do(func() { close(tm.ready) })
}

// clientDeferred is what InitClient needs to start a deferred client later.
type clientDeferred struct {
	ctx  context.Context
	port int
}

// clientBindTimeout bounds how long the first dial of a deferred type waits
// for its client to bind with the address resolver.
const clientBindTimeout = 20 * time.Second

// ClientDeferToDial records netType to start on its first dial instead of now.
// A client that is not running neither binds with the address resolver nor
// listens, so other visors cannot open automatic transports to this one over
// it. ClientStartDeferred starts it early.
func (tm *Manager) ClientDeferToDial(ctx context.Context, netType types.Type, port int) {
	tm.mx.Lock()
	defer tm.mx.Unlock()
	if _, running := tm.netClients[netType]; running {
		return
	}
	if tm.clientsDeferred == nil {
		tm.clientsDeferred = make(map[types.Type]clientDeferred)
	}
	tm.clientsDeferred[netType] = clientDeferred{ctx: ctx, port: port}
}

// ClientStartDeferred starts the deferred client of netType. It reports
// false when that type was not deferred.
func (tm *Manager) ClientStartDeferred(netType types.Type) bool {
	tm.mx.Lock()
	d, ok := tm.clientsDeferred[netType]
	delete(tm.clientsDeferred, netType)
	tm.mx.Unlock()
	if !ok {
		return false
	}
	tm.Logger.Infof("Starting the %s transport client for its first dial", netType)
	tm.InitClient(d.ctx, netType, d.port)
	return true
}

// clientStartForDial starts a deferred client for a dial and waits until it
// can dial, when the client says how (WaitBound).
func (tm *Manager) clientStartForDial(ctx context.Context, netType types.Type) error {
	if !tm.ClientStartDeferred(netType) {
		return ErrUnknownNetwork
	}
	tm.mx.RLock()
	client := tm.netClients[netType]
	tm.mx.RUnlock()
	waiter, ok := client.(interface{ WaitBound(context.Context) error })
	if !ok {
		return nil
	}
	wctx, cancel := context.WithTimeout(ctx, clientBindTimeout)
	defer cancel()
	return waiter.WaitBound(wctx)
}

// HTTPAcceptor returns the network client for netType as an http.Handler when
// it can take transport handshakes arriving on a foreign HTTP server — the WS
// client on native builds does (wsClient.ServeHTTP). The hypervisor UI port
// mounts it so a desk it serves can open a transport at the address it knows.
func (tm *Manager) HTTPAcceptor(netType types.Type) (http.Handler, bool) {
	tm.mx.RLock()
	c := tm.netClients[netType]
	tm.mx.RUnlock()
	if c == nil {
		return nil, false
	}
	h, ok := c.(http.Handler)
	return h, ok
}

// Ready checks if the transport manager is ready with atleast one transport
func (tm *Manager) Ready() <-chan struct{} {
	return tm.ready
}

func (tm *Manager) runClient(ctx context.Context, netType types.Type) {
	if tm.isClosing() {
		return
	}
	tm.mx.Lock()
	client := tm.netClients[netType]
	tm.mx.Unlock()
	tm.Logger.Debugf("Serving %s network", client.Type())
	err := client.Start()
	if err != nil {
		if errors.Is(err, network.ErrServeDialOnly) {
			// A dial-only build (browser/embedded WT) cannot serve by design —
			// this is expected, not a failure. Log at Debug, not ERROR.
			tm.Logger.WithError(err).Debugf("network %s is dial-only on this build (serving unsupported)", client.Type())
		} else {
			tm.Logger.WithError(err).Errorf("Failed to listen on %s network", client.Type())
		}
	}
	lis, err := client.Listen(skyenv.TransportPort)
	if err != nil {
		if errors.Is(err, network.ErrServeDialOnly) {
			// A dial-only client that also cannot Listen is expected, not fatal.
			tm.Logger.WithError(err).Debugf("network %s is dial-only on this build (cannot listen)", client.Type())
			return
		}
		tm.Logger.WithError(err).Fatalf("failed to listen on network '%s' of port '%d'",
			client.Type(), skyenv.TransportPort)
		return
	}
	tm.Logger.Debugf("listening on network: %s", client.Type())
	if client.Type() != types.DMSG {
		tm.wg.Add(1)
	}
	go tm.acceptTransports(ctx, lis, netType)
}

func (tm *Manager) acceptTransports(ctx context.Context, lis network.Listener, t types.Type) {
	// we do not close dmsg client explicitly, so we don't have to wait for it to finish
	if t != types.DMSG {
		defer tm.wg.Done()
	}
	for {
		select {
		case <-ctx.Done():
		case <-tm.done:
			return
		default:
			if err := tm.acceptTransport(ctx, lis); err != nil {
				log := tm.Logger.WithError(err)
				if errors.Is(err, dmsg.ErrEntityClosed) {
					log.Debug("Dmsg client stopped serving.")
					return
				}
				if errors.Is(err, io.ErrClosedPipe) {
					return
				}
				log.Warnf("Failed to accept transport")
				// Continue accepting other transports instead of stopping
				continue
			}
		}
	}
}

func (tm *Manager) cleanupTransports(ctx context.Context) {
	defer tm.wg.Done()
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			tm.mx.Lock()
			var toDelete []*ManagedTransport
			for _, tp := range tm.tps {
				if tp.Closed() {
					toDelete = append(toDelete, tp)
				}
			}
			for _, tp := range toDelete {
				delete(tm.tps, tp.Entry.ID)
			}
			tm.mx.Unlock()
			if len(toDelete) > 0 {
				tm.Logger.Debugf("Deleted %d unused transport entries", len(toDelete))
			}
		// Both cancellations end the loop. ctx.Done() previously had an empty
		// body and no return, which is a busy-wait: a canceled context's
		// channel stays ready forever, so this select spun as fast as the
		// scheduler would run it from the moment ctx was canceled until
		// Manager.Close() closed tm.done. Those are separate signals —
		// Visor.Suspend cancels the network context first (api_suspend.go) and
		// only then walks the close stack — so the spin covers the whole
		// teardown window, and lasts indefinitely for any caller that cancels
		// the serve context without going on to close the manager.
		case <-ctx.Done():
			return
		case <-tm.done:
			return
		}
	}
}

// Networks returns all the network types contained within the TransportManager.
func (tm *Manager) Networks() []types.Type {
	tm.mx.Lock()
	defer tm.mx.Unlock()
	var nets []types.Type
	for netType := range tm.netClients {
		nets = append(nets, netType)
	}
	return nets
}

// PreferredDirectCreateOrder returns this visor's DIRECT (non-relay) transport
// types in global preference order (tptypes.PreferenceOrder — STCPR > QUIC >
// SUDPH > STCP > WEBRTC > WS > WT), filtered to the network clients this manager
// actually has initialized. It is the host-aware "auto" transport-creation order:
// a native visor yields e.g. [stcpr, quic, sudph, stcp, webrtc, ws, wt]; a
// browser visor (no raw TCP/UDP) yields [webrtc, ws, wt]. DMSG is excluded — it
// is the relay, tried only as a last resort by EnsureBestTransport.
func (tm *Manager) PreferredDirectCreateOrder() []types.Type {
	tm.mx.RLock()
	have := make(map[types.Type]bool, len(tm.netClients))
	for t, c := range tm.netClients {
		if c != nil {
			have[t] = true
		}
	}
	tm.mx.RUnlock()
	return preferredDirectOrder(have)
}

// preferredDirectOrder is the pure filter behind PreferredDirectCreateOrder:
// the global preference order kept to DIRECT types present in `have`, DMSG
// excluded. Split out so it can be unit-tested without a live client set.
func preferredDirectOrder(have map[types.Type]bool) []types.Type {
	var out []types.Type
	for _, t := range types.PreferenceOrder() {
		if t != types.DMSG && types.Direct(t) && have[t] {
			out = append(out, t)
		}
	}
	return out
}

// EnsureBestTransport makes a DIRECT transport to remote if none exists, trying
// this visor's creatable direct types in preference order (PreferredDirectCreateOrder)
// and falling back to the DMSG relay ONLY if every direct type fails. Idempotent:
// returns nil immediately when a direct transport to remote already exists.
//
// This is the shared "no transport type specified" creation policy — the order
// `tp add`, the route-setup hooks, and the proxy clients should all use — so the
// data plane prefers a peer-to-peer transport (the best one each host can make)
// and only uses the relayed dmsg transport when nothing direct is possible.
//
// Reaching the DMSG fallback is a RED FLAG, not a normal state: a dmsg data-plane
// transport means every direct type failed for a peer that (usually) should have
// been reachable p2p — a symptom worth investigating (webrtc/STUN misconfig, the
// peer not accepting the type it advertises, AR/discovery staleness). Hence it
// logs at WARN, and callers that must never relay app traffic (e.g. proxy exit
// SELECTION, which can just pick a different, p2p-reachable exit) should prefer
// skipping the peer over accepting a dmsg fallback.
//
// skip lists types the caller has already attempted (or wants excluded) — the
// native route-setup hook passes STCPR/SUDPH, which it tries itself with AR- and
// STUN-aware gating, so EnsureBestTransport only adds the remaining direct types.
func (tm *Manager) EnsureBestTransport(ctx context.Context, remote cipher.PubKey, skip ...types.Type) error {
	skipSet := make(map[types.Type]bool, len(skip))
	for _, t := range skip {
		skipSet[t] = true
	}
	order := tm.PreferredDirectCreateOrder()
	// Already have a direct transport? A 1-hop route can use it — nothing to do.
	for _, nt := range order {
		if mt, err := tm.GetTransport(remote, nt); err == nil && mt != nil {
			return nil
		}
	}
	// Collect EVERY type's failure, not just the last one. The preference
	// order is walked to the end, so keeping only lastErr reported whichever
	// type happened to sort last and silently dropped the rest — an
	// on-demand --direct dial where all five types failed identically at
	// address resolution surfaced as "webrtc: dial signaling: ..." alone,
	// which reads as a webrtc-specific problem and hides that stcpr, sudph,
	// squicr and swtr died the same way one line earlier.
	var attemptErrs []error
	for _, nt := range order {
		if skipSet[nt] {
			continue
		}
		// Bound EACH attempt so a slow/hanging type (e.g. SUDPH hole-punch under a
		// symmetric NAT) can't consume the whole budget and starve later, cheaper
		// types (webrtc/ws/wt) in the preference order.
		tctx, cancel := context.WithTimeout(ctx, autoTransportPerTypeTimeout)
		_, err := tm.SaveTransport(tctx, remote, nt, LabelAutomatic)
		cancel()
		if err == nil {
			tm.Logger.Debugf("auto-transport: created %s direct transport to %s", nt, remote)
			return nil
		}
		if ctx.Err() != nil { // parent canceled (not just this type's per-type cap) → abort
			return ctx.Err()
		}
		attemptErrs = append(attemptErrs, fmt.Errorf("%s: %w", nt, err))
	}
	// Last resort: the DMSG relay — loud, because it means no direct type worked.
	// Callers can opt OUT by passing types.DMSG in `skip`. The js build opts out
	// for everyone (DmsgRelayFallback): a browser can rarely make a direct
	// transport to an arbitrary peer, so the fallback minted a NEW dmsg-type
	// transport per on-demand dial. Those accumulate unbounded (each holds dmsg
	// streams + goroutines) and wedge the single-threaded wasm runtime.
	if DmsgRelayFallback && !skipSet[types.DMSG] {
		if _, err := tm.SaveTransport(ctx, remote, types.DMSG, LabelAutomatic); err == nil {
			tm.Logger.Warnf("auto-transport: all direct types %v failed for %s — created a DMSG RELAY transport (relayed data plane; usually signals a p2p reachability problem)", order, remote)
			return nil
		} else { //nolint:revive // the else keeps the dmsg attempt's error in the joined set
			attemptErrs = append(attemptErrs, fmt.Errorf("%s: %w", types.DMSG, err))
		}
	}
	return errors.Join(attemptErrs...)
}

// Stcpr returns stcpr client
func (tm *Manager) Stcpr() (network.Client, bool) {
	tm.mx.Lock()
	defer tm.mx.Unlock()
	c, ok := tm.netClients[types.STCPR]
	return c, ok
}

// TransportCount returns the number of active transports.
func (tm *Manager) TransportCount() int {
	tm.mx.RLock()
	defer tm.mx.RUnlock()
	return len(tm.tps)
}

func (tm *Manager) acceptTransport(ctx context.Context, lis network.Listener) error {
	transport, err := lis.AcceptTransport()
	if err != nil {
		return err
	}

	tm.Logger.Debugf("recv transport request: type(%s) remote(%s)", lis.Network(), transport.RemotePK())

	mTp, created, err := tm.prepareAccept(transport)
	if err != nil {
		return err
	}
	if mTp == nil {
		return nil // rejected: the existing transport carries active routes
	}

	// The settlement handshake blocks on the remote for up to 20s. It runs
	// OUTSIDE tm.mx: a dialer that connects and never sends its entry must not
	// freeze the transport map for every other peer of this visor. Seen live on
	// prod01 (2026-09-28): three such dialers back to back held the lock 59s,
	// and every transport on the relay stopped reading for that long.
	var gate InboundGate
	if g := tm.inboundGate.Load(); created && g != nil {
		gate = *g
	}
	if err := mTp.accept(ctx, transport, gate); err != nil {
		if errors.Is(err, ErrInboundRefused) {
			tm.Logger.Debugf("refused inbound tp: type(%s) remote(%s)", lis.Network(), transport.RemotePK())
			if closeErr := transport.Close(); closeErr != nil {
				tm.Logger.WithError(closeErr).Debug("Failed to close refused transport")
			}
			mTp.closeWith("inbound refused")
			return nil
		}
		// Close the transport to prevent CLOSE_WAIT connection leak
		if closeErr := transport.Close(); closeErr != nil {
			tm.Logger.WithError(closeErr).Warn("Failed to close transport after Accept error")
		}
		return err
	}

	tm.Logger.Debugf("accepted tp: type(%s) remote(%s) tpID(%s) new(%v)", lis.Network(), transport.RemotePK(), mTp.Entry.ID, created)
	tm.lastInbound.note(lis.Network(), time.Now())

	// Nudge the re-registration loop to batch-register this transport with TPD soon.
	// Registration is deferred to avoid per-transport HTTP calls that hit rate limits.
	select {
	case tm.regNudge <- struct{}{}:
	default: // nudge already pending
	}

	// NOTE: Do NOT measure latency on the accepting side.
	// Only the initiating side measures latency to avoid race conditions where
	// both visors try to set up ping routes simultaneously on the same port.

	return nil
}

// prepareAccept finds or creates the managed transport an incoming connection
// belongs to, under tm.mx. It returns (nil, false, nil) when the connection is
// rejected because the existing transport carries active routes. The caller
// runs the settlement handshake on the result without holding the lock.
func (tm *Manager) prepareAccept(transport network.Transport) (*ManagedTransport, bool, error) {
	tm.mx.Lock()
	defer tm.mx.Unlock()

	if tm.isClosing() {
		return nil, false, errors.New("transport.Manager is closing. Skipping incoming transport")
	}

	// For transports for purpose(data).

	tpID := tm.tpIDFromPK(transport.RemotePK(), transport.Network())

	client, ok := tm.netClients[transport.Network()]
	if !ok {
		return nil, false, fmt.Errorf("client not found for the type %s", transport.Network())
	}

	mTp, ok := tm.tps[tpID]
	if !ok {
		tm.Logger.Debugln("No TP found, creating new one")

		// Use no-op discovery client for self-transports
		// Self-transports don't need TPD registration and would cause deadlock
		dc := tm.Conf.DiscoveryClient
		if transport.RemotePK() == client.PK() {
			dc = NewNoopDiscoveryClient()
			tm.Logger.Debug("Using no-op discovery client for self-transport (accept)")
		}

		mTp = NewManagedTransport(ManagedTransportConfig{
			client:         client,
			DC:             dc,
			LS:             tm.Conf.LogStore,
			RemotePK:       transport.RemotePK(),
			TransportLabel: LabelUser,
			ebc:            tm.ebc,
			mlog:           tm.factory.MLogger,
			QueueDeletion:  tm.queueDeletion,
			Initiator:      false, // remote dialed us — incoming transport
		})
		tm.applyHandlers(mTp)

		mTp.Start(tm.readCh, func() {
			tm.mx.Lock()
			// Identity-checked delete: a concurrent dial/accept to the same
			// peer resolves to this same deterministic tpID and may have
			// replaced us in the map. Only remove the entry if it's still us —
			// otherwise we'd evict a live successor (route lookups would then
			// fail on a transport whose conn is actually fine).
			if cur, ok := tm.tps[mTp.Entry.ID]; ok && cur == mTp {
				delete(tm.tps, mTp.Entry.ID)
			}
			tm.mx.Unlock()
		})

		tm.tps[tpID] = mTp
		tm.track(mTp)
	} else {
		// Transport already exists. Before allowing Accept() to tear down the
		// underlying connection (via setTransport), check whether any routing
		// rule currently references this transport ID. If yes, tearing it down
		// would break active routes, so we return the existing transport instead.
		if tm.hasActiveRoutes(tpID) {
			tm.Logger.WithField("tp_id", tpID).
				WithField("remote_pk", transport.RemotePK()).
				Warn("Rejecting transport re-creation: existing transport has active routes")
			if err := transport.Close(); err != nil {
				tm.Logger.WithError(err).Warn("Failed to close incoming transport rejected due to active routes")
			}
			return nil, false, nil
		}
		tm.Logger.Debugln("TP found, accepting...")
	}
	return mTp, !ok, nil
}

// ErrNotFound is returned when requested transport is not found
var ErrNotFound = errors.New("transport not found")

// ErrUnknownNetwork occurs on attempt to use an unknown network type.
var ErrUnknownNetwork = errors.New("unknown network type")

// ErrTransportCreateDisabled is returned when creating (dialing out) a transport
// of a given type is forbidden by the manager's transport-creation policy
// (NoDirectTransports / TransportCreateDeny). It gates only OUTBOUND creation;
// inbound (accepted) transports and reachability over existing transports/routes
// are unaffected.
var ErrTransportCreateDisabled = errors.New("transport creation disabled for this type by policy")

// KnownNetwork returns true when netName is a known
// network type that we are able to operate in.
//
// Wrapper around the lockless helper for external callers. Methods
// that already hold tm.mx (read or write) MUST call
// isKnownNetworkLocked directly — calling this exported wrapper
// from inside a held read lock deadlocks against any pending
// writer (Go's RWMutex prioritizes pending writers to prevent
// writer starvation, so a recursive RLock attempt blocks when a
// writer is waiting). Production case that bit us: GetTransport
// previously called KnownNetwork from inside its own RLock; with
// cleanupTransports or acceptTransport pending the write lock, the
// recursive read attempt deadlocked, freezing every subsequent
// transport operation including ServeRPCClient's redial attempts.
func (tm *Manager) KnownNetwork(netName types.Type) bool {
	tm.mx.RLock()
	defer tm.mx.RUnlock()
	return tm.isKnownNetworkLocked(netName)
}

// clientIsDeferred reports whether netType waits for its first dial.
func (tm *Manager) clientIsDeferred(netType types.Type) bool {
	tm.mx.RLock()
	defer tm.mx.RUnlock()
	_, ok := tm.clientsDeferred[netType]
	return ok
}

// isKnownNetworkLocked is the lockless variant of IsKnownNetwork.
// Caller must hold tm.mx (read or write).
func (tm *Manager) isKnownNetworkLocked(netName types.Type) bool {
	_, ok := tm.netClients[netName]
	return ok
}

// GetTransport gets transport entity to the given remote
func (tm *Manager) GetTransport(remote cipher.PubKey, netType types.Type) (*ManagedTransport, error) {
	tm.mx.RLock()
	defer tm.mx.RUnlock()
	if !tm.isKnownNetworkLocked(netType) {
		return nil, ErrUnknownNetwork
	}

	tpID := tm.tpIDFromPK(remote, netType)
	tp, ok := tm.tps[tpID]
	if !ok {
		return nil, fmt.Errorf("transport to %s of type %s error: %w", remote, netType, ErrNotFound)
	}
	return tp, nil
}

// GetTransportByID retrieves transport by its ID, if it exists
func (tm *Manager) GetTransportByID(tpID uuid.UUID) (*ManagedTransport, error) {
	tm.mx.RLock()
	defer tm.mx.RUnlock()
	tp, ok := tm.tps[tpID]
	if !ok {
		return nil, ErrNotFound
	}
	return tp, nil
}

// GetTransportsByLabel returns all transports that have given label
func (tm *Manager) GetTransportsByLabel(label Label) []*ManagedTransport {
	tm.mx.RLock()
	defer tm.mx.RUnlock()
	var trs []*ManagedTransport
	for _, tr := range tm.tps {
		if tr.Entry.Label == label {
			trs = append(trs, tr)
		}
	}
	return trs
}

// GetTransportsByLabels returns all transports matching any of the given labels
func (tm *Manager) GetTransportsByLabels(labels ...Label) []*ManagedTransport {
	tm.mx.RLock()
	defer tm.mx.RUnlock()
	var trs []*ManagedTransport
	for _, tr := range tm.tps {
		if slices.Contains(labels, tr.Entry.Label) {
			trs = append(trs, tr)
		}
	}
	return trs
}

// closeARClient closes the address-resolver client if one is set. arClient is
// typed `any` (to keep addrresolver out of the TinyGo graph), so recover the
// Close method via an interface assert; a nil or non-closer arClient is a no-op.
func (tm *Manager) closeARClient() error {
	if c, ok := tm.arClient.(interface{ Close() error }); ok {
		return c.Close()
	}
	return nil
}

// SaveTransportOptions contains options for transport creation.
type SaveTransportOptions struct {
	NoRegister bool // skip transport discovery registration
}

// SaveTransport begins to attempt to establish data transports to the given 'remote' visor.
func (tm *Manager) SaveTransport(ctx context.Context, remote cipher.PubKey, netType types.Type, label Label) (*ManagedTransport, error) {
	return tm.SaveTransportWithOptions(ctx, remote, netType, label, SaveTransportOptions{})
}

// SaveTransportNoRegister is like SaveTransport but skips transport discovery registration.
// This is only valid for user-labeled transports.
func (tm *Manager) SaveTransportNoRegister(ctx context.Context, remote cipher.PubKey, netType types.Type, label Label) (*ManagedTransport, error) {
	return tm.SaveTransportWithOptions(ctx, remote, netType, label, SaveTransportOptions{NoRegister: true})
}

// SaveTransportWithOptions creates a transport with the given options.
func (tm *Manager) SaveTransportWithOptions(ctx context.Context, remote cipher.PubKey, netType types.Type, label Label, opts SaveTransportOptions) (*ManagedTransport, error) {
	if tm.isClosing() {
		return nil, io.ErrClosedPipe
	}
	for {
		mTp, err := tm.saveTransportInternal(ctx, remote, netType, label, opts)

		if err != nil {
			if err == ErrNotServing {
				continue
			}
			return nil, fmt.Errorf("save transport: %w", err)
		}
		return mTp, nil
	}
}

// transportCreateDenied reports whether CREATING (dialing out) a transport of
// netType is forbidden by the manager's transport-creation policy. dmsg is
// exempt from NoDirectTransports (it is a relay, not direct p2p) but NOT from an
// explicit TransportCreateDeny entry. Alias-aware via NormalizeType. This is the
// single chokepoint that covers every creation path — autoconnect, the on-demand
// route-setup hook, `tp add`, and `--direct` all funnel through saveTransportInternal.
func (tm *Manager) transportCreateDenied(netType types.Type) bool {
	nt := types.NormalizeType(netType)
	switch CreateRestriction(tm.restrict.Load()) {
	case RestrictAll:
		return true
	case RestrictDirect:
		if types.Direct(nt) {
			return true
		}
	}
	if tm.Conf.NoDirectTransports && types.Direct(nt) {
		return true
	}
	for _, d := range tm.Conf.TransportCreateDeny {
		if types.NormalizeType(d) == nt {
			return true
		}
	}
	return false
}

// CanCreateTransport reports whether the manager is permitted to CREATE (dial
// out) a transport of netType under the current transport-creation policy. It is
// the exported, affirmative form of transportCreateDenied — callers that decide
// what to dial (e.g. autoconnect phases) use it to skip types they'd only be
// refused at the funnel, avoiding wasted dials and log noise.
func (tm *Manager) CanCreateTransport(netType types.Type) bool {
	return !tm.transportCreateDenied(netType)
}

func (tm *Manager) saveTransportInternal(ctx context.Context, remote cipher.PubKey, netType types.Type, label Label, opts SaveTransportOptions) (*ManagedTransport, error) {
	known := tm.KnownNetwork(netType)
	if !known && !tm.clientIsDeferred(netType) {
		return nil, ErrUnknownNetwork
	}
	if tm.transportCreateDenied(netType) {
		tm.Logger.Debugf("Refusing to create %s transport to %s: disabled by transport-creation policy", netType, remote)
		return nil, ErrTransportCreateDisabled
	}
	if !known {
		if err := tm.clientStartForDial(ctx, netType); err != nil {
			return nil, err
		}
	}

	tpID := tm.tpIDFromPK(remote, netType)
	tm.Logger.Debugf("Initializing TP with ID %s", tpID)

	oldMTp, err := tm.GetTransportByID(tpID)
	if err == nil && !oldMTp.Closed() {
		tm.Logger.Debug("Found an old mTp from internal map.")
		return oldMTp, nil
	}
	// A closed-but-not-yet-reaped transport (cleanupTransports polls on a 1s
	// tick) must not be handed back as if it were live — the stale-conn trap.
	// Fall through to create a fresh one.

	f, lead := tm.dials.join(tpID)
	if !lead {
		select {
		case <-f.done:
			return f.mTp, f.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	mTp, err := tm.dialAndSave(ctx, remote, netType, label, opts, tpID)
	tm.dials.finish(tpID, f, mTp, err)
	return mTp, err
}

// dialAndSave dials a new transport and stores it, unless one appeared meanwhile.
func (tm *Manager) dialAndSave(ctx context.Context, remote cipher.PubKey, netType types.Type, label Label, opts SaveTransportOptions, tpID uuid.UUID) (*ManagedTransport, error) {
	tm.mx.RLock()
	client, ok := tm.netClients[netType]
	tm.mx.RUnlock()
	if !ok {
		return nil, fmt.Errorf("client not found for the type %s", netType)
	}

	// Use no-op discovery client for self-transports or when NoRegister is requested
	// Self-transports can't be used for routing (routes can't go through same key twice)
	// so they shouldn't be registered in transport discovery
	dc := tm.Conf.DiscoveryClient
	if remote == client.PK() {
		dc = NewNoopDiscoveryClient()
		tm.Logger.Debug("Using no-op discovery client for self-transport")
	} else if opts.NoRegister {
		dc = NewNoopDiscoveryClient()
		tm.Logger.Debug("Using no-op discovery client (NoRegister requested)")
	}

	mTp := NewManagedTransport(ManagedTransportConfig{
		client:         client,
		ebc:            tm.ebc,
		DC:             dc,
		LS:             tm.Conf.LogStore,
		RemotePK:       remote,
		TransportLabel: label,
		mlog:           tm.factory.MLogger,
		QueueDeletion:  tm.queueDeletion,
		Initiator:      true, // we are dialing out — outgoing transport
	})

	tm.Logger.Debugf("Dialing transport to %v via %v", mTp.Remote(), mTp.client.Type())
	dialStart := time.Now()
	errCh := make(chan error)
	go mTp.DialAsync(ctx, errCh)
	err := <-errCh
	tm.dialLog.record(string(mTp.client.Type()), remote, label, dialStart, err)
	if err != nil {
		tm.Logger.Debugf("Error dialing transport to %v via %v: %v", mTp.Remote(), mTp.client.Type(), err)
		// Use closeWithoutDeregister since the transport was never registered with TPD
		// (registration only happens during settlement handshake after successful dial)
		mTp.closeWithoutDeregister()
		return nil, err
	}
	tm.mx.Lock()
	// The lock was released during the dial above (up to ~20s). A concurrent
	// accept or dial to the same peer — same deterministic tpID — may have
	// installed a live transport meanwhile. Don't clobber it: discard the one
	// we just dialed (its TPD entry is shared with the survivor under the same
	// tpID, so close WITHOUT deregistering) and return the winner.
	if existing, ok := tm.tps[tpID]; ok && !existing.Closed() {
		tm.mx.Unlock()
		mTp.closeWithoutDeregister()
		return existing, nil
	}
	tm.tps[tpID] = mTp
	tm.track(mTp)
	tm.applyHandlers(mTp)
	tm.mx.Unlock()
	// Serve runs for the transport's lifetime, not the dial's; its internal
	// datagram-read context correctly derives from Background (a short-lived
	// dial ctx would kill the QUIC datagram loop prematurely). #2607.
	mTp.Start(tm.readCh, nil)

	tm.Logger.Debugf("saved transport: remote(%s) type(%s) tpID(%s)", remote, netType, tpID)

	// Nudge the re-registration loop to publish our transport list soon (same
	// debounced batch the accept path uses). Without this, a DIAL-ONLY visor —
	// e.g. a browser/wasm visor, which never accepts inbound transports and so
	// never hits the accept-path nudge — only publishes its tp-list snapshot on
	// the 90s re-register ticker. That leaves it unroutable (route-find →
	// "transport not found") for up to 90s after it dials out, which for a
	// short-lived tab means effectively never. Nudging here makes an outbound
	// transport discoverable within the debounce window, symmetric with accept.
	select {
	case tm.regNudge <- struct{}{}:
	default: // nudge already pending
	}

	// Latency is now measured at the transport level via transport-level
	// ping/pong frames in the managed transport's pingLoop, so no callback needed.

	return mTp, nil
}

// TransportRemoteAddrs gets remote IPs for all non-DMSG transports (stcpr,
// sudph, stcp, quic, …).
//
// Used only to seed the vpn-client's direct-route exemptions. Every one of
// these peer IPs MUST bypass the tunnel: routing an established transport's
// remote IP into the TUN severs that transport — and if the transport carries
// the vpn's own path to the vpn-server, it severs the tunnel itself (the
// client stops receiving the ServerHello → NO-CARRIER). Previously this
// returned STCPR only, so a visor whose path to the server ran over sudph (or
// any non-stcpr type) had that peer tunneled and the VPN silently failed.
//
// DMSG is deliberately excluded: it relays through dmsg servers and has no
// single routable peer IP, and its servers are exempted separately via
// DirectRoutesEnvConfig.DmsgServers.
func (tm *Manager) TransportRemoteAddrs() []string {
	var addrs []string

	tm.mx.RLock()
	defer tm.mx.RUnlock()

	for _, tp := range tm.tps {
		if tp.Entry.Type == types.DMSG {
			continue
		}
		// Use getTransport() (locks transportMx) rather than reading
		// tp.transport directly: close() can nil it between the nil-check and
		// the deref — a data race and a nil-deref crash.
		netTp := tp.getTransport()
		if netTp == nil {
			continue
		}
		remoteRaw := netTp.RemoteRawAddr().String()
		// Only emit addresses whose host is a routable IP. The vpn-client
		// resolves each of these (vpn.ParseIP → net.LookupIP for non-IPs), so a
		// non-IP raw address — e.g. webrtc's "webrtc-datachannel(<pk>)" — makes
		// the client's whole startup fail "no such host". Those transports have
		// no IP the tunnel could route anyway, so skipping them is correct as
		// well as safe.
		if remoteRaw != "" && hostIsIP(remoteRaw) {
			addrs = append(addrs, remoteRaw)
		}
	}

	return addrs
}

// SameLANPeers returns the PKs of directly-connected non-DMSG peers whose
// transport endpoint IP is on the same local network as this visor. Two cases
// are treated as same-LAN:
//   - the peer's endpoint is a private / RFC1918 (non-public) IP — a transport
//     reached over a private address is by definition a LAN neighbor; and
//   - the NAT-hairpin case: the peer's endpoint is a PUBLIC IP that matches the
//     visor's own public IP (self) exactly, or shares its /24, or shares the /24
//     of any local interface IP. Two visors behind one NAT that both registered
//     their public IP reach each other by hairpinning off that IP.
//
// Such peers make poor routing INTERMEDIATES to a remote destination: routing
// through them adds a hop but no path diversity (same first-mile link, same NAT
// and failure domain) and can fold the path back onto the source's own network.
// Callers feed the result into DialOptions.ExcludeIntermediatePKs. self may be
// nil when the public IP is not yet known (STUN pending) — the private-IP and
// local-interface /24 checks still apply.
func (tm *Manager) SameLANPeers(self net.IP) []cipher.PubKey {
	localIPs, _ := netutil.LocalNetworkInterfaceIPs() //nolint:errcheck // best-effort; nil localIPs handled below

	tm.mx.RLock()
	defer tm.mx.RUnlock()

	var out []cipher.PubKey
	for _, tp := range tm.tps {
		if tp.Entry.Type == types.DMSG {
			continue
		}
		netTp := tp.getTransport()
		if netTp == nil {
			continue
		}
		host := netTp.RemoteRawAddr().String()
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		ip := net.ParseIP(host)
		if ip == nil {
			continue
		}
		if isSameLANEndpoint(ip, self, localIPs) {
			out = append(out, tp.Remote())
		}
	}
	return out
}

// SameNetwork reports whether tp's peer is on this visor's own network: the
// transport reaches it at a private address, or at this visor's own public IP
// (self, nil when not yet known) or one of its interface addresses. Bytes on
// such a transport move between two visors on one IP, which the reward system
// does not pay for. dmsg transports never qualify: a dmsg peer's address is
// deliberately unknown.
//
// Stricter than SameLANPeers, which also counts a shared /24 because for
// routing a neighboring host is the same failure domain. Two visors in one
// /24 can belong to different operators, so for rewards only the same IP
// counts.
func (tp *ManagedTransport) SameNetwork(self net.IP, localIPs []net.IP) bool {
	if tp.Entry.Type == types.DMSG {
		return false
	}
	netTp := tp.getTransport()
	if netTp == nil {
		return false
	}
	host := netTp.RemoteRawAddr().String()
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	peer := net.ParseIP(host)
	if peer == nil {
		return false
	}
	if !netutil.IsPublicIP(peer) {
		return true
	}
	if self != nil && peer.Equal(self) {
		return true
	}
	return slices.ContainsFunc(localIPs, peer.Equal)
}

// isSameLANEndpoint reports whether peer is on the local network relative to the
// visor's own public IP (self, may be nil) and its local interface IPs.
func isSameLANEndpoint(peer, self net.IP, localIPs []net.IP) bool {
	if peer == nil {
		return false
	}
	// A private / non-public endpoint is only reachable over the LAN.
	if !netutil.IsPublicIP(peer) {
		return true
	}
	// NAT hairpin: peer is reached at our own public IP (or its /24).
	if self != nil && (peer.Equal(self) || sameIPv4Slash24(peer, self)) {
		return true
	}
	for _, l := range localIPs {
		if sameIPv4Slash24(peer, l) {
			return true
		}
	}
	return false
}

// sameIPv4Slash24 reports whether a and b are IPv4 addresses in the same /24.
func sameIPv4Slash24(a, b net.IP) bool {
	a4, b4 := a.To4(), b.To4()
	if a4 == nil || b4 == nil {
		return false
	}
	return a4[0] == b4[0] && a4[1] == b4[1] && a4[2] == b4[2]
}

// hostIsIP reports whether raw's host component is a literal IP (accepting an
// optional :port), i.e. something vpn.ParseIP can resolve without a DNS lookup.
func hostIsIP(raw string) bool {
	host := raw
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return net.ParseIP(host) != nil
}

// DeleteTransport deregisters the Transport of Transport ID in transport discovery and deletes it locally.
func (tm *Manager) DeleteTransport(id uuid.UUID) {
	tm.mx.Lock()
	if tm.isClosing() {
		tm.mx.Unlock()
		return
	}

	// Get transport and remove from map immediately
	tp, ok := tm.tps[id]
	if ok {
		delete(tm.tps, id)
	}
	tm.mx.Unlock()

	if !ok {
		return
	}

	// Close transport asynchronously
	// For individual deletions (RPC calls), we want to return quickly
	// The reconciliation process will catch any TPD cleanup failures
	go tp.closeWith("deleted by request")
}

// DeleteAllTransports deregisters all Transports in transport discovery and deletes them locally.
func (tm *Manager) DeleteAllTransports() {
	tm.mx.Lock()
	if tm.isClosing() {
		tm.mx.Unlock()
		return
	}

	// Get all transports and clear map immediately
	tps := make([]*ManagedTransport, 0, len(tm.tps))
	for _, tp := range tm.tps {
		tps = append(tps, tp)
	}
	tm.tps = make(map[uuid.UUID]*ManagedTransport)
	tm.mx.Unlock()

	// Close all transports concurrently
	var wg sync.WaitGroup
	for _, tp := range tps {
		wg.Add(1)
		go func(mtp *ManagedTransport) {
			defer wg.Done()
			mtp.closeWith("all transports deleted")
		}(tp)
	}

	// Wait for all transports to close, with timeout
	// This is critical for tests that restart - we need TPD cleanup to finish
	// But can't wait forever if TPD is unreachable
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		// All transports closed; TPD deregistration queued for batch processing
		tm.Logger.Debug("All transports closed successfully")
	case <-time.After(30 * time.Second):
		// Timeout - some transports may not have completed TPD cleanup
		// Reconciliation process will clean up stale entries later
		tm.Logger.Warnf("Timeout waiting for %d transports to close after 30s", len(tps))
	}
}

// ReadPacket reads data packets from routes.
func (tm *Manager) ReadPacket() (routing.Packet, error) {
	p, ok := <-tm.readCh
	if !ok {
		return nil, ErrNotServing
	}
	return p, nil
}

/*
	STATE
*/

// Transport obtains a Transport via a given Transport ID.
func (tm *Manager) Transport(id uuid.UUID) *ManagedTransport {
	tm.mx.RLock()
	tr := tm.tps[id]
	tm.mx.RUnlock()
	return tr
}

// WalkTransports ranges through all transports.
//
// The caller's walk callback is arbitrary code, so it runs OUTSIDE tm.mx over
// a snapshot — the same pattern recordAllTransportLogs/pingAllTransports use.
// Running it under RLock was a latent freeze: a callback that panicked (and
// got recovered upstream — e.g. an HTTP handler's recovery middleware) leaked
// the read lock, and a slow callback held it, blocking every transport writer
// (acceptTransport, SaveTransport) and — via RWMutex writer-preference — every
// subsequent reader. That is the transport-manager wedge: one stuck holder,
// the whole management surface frozen with no log line.
func (tm *Manager) WalkTransports(walk func(tp *ManagedTransport) bool) {
	tm.mx.RLock()
	snapshot := make([]*ManagedTransport, 0, len(tm.tps))
	for _, tp := range tm.tps {
		snapshot = append(snapshot, tp)
	}
	tm.mx.RUnlock()

	for _, tp := range snapshot {
		if ok := walk(tp); !ok {
			break
		}
	}
}

// Local returns Manager.config.PubKey
func (tm *Manager) Local() cipher.PubKey {
	return tm.Conf.PubKey
}

// Close closes opened transports, network clients
// and all service tasks of transport manager
func (tm *Manager) Close() {
	select {
	case <-tm.done:
		return
	default:
	}
	close(tm.done)
	tm.mx.Lock()
	defer tm.mx.Unlock()

	// Collect transport IDs for batch deregistration (skip noop clients)
	var tpIDs []uuid.UUID
	for _, tr := range tm.tps {
		// Skip transports with noop discovery client (self-transports)
		if _, ok := tr.dc.(*noopDiscoveryClient); !ok {
			tpIDs = append(tpIDs, tr.Entry.ID)
		}
	}

	// Deregister all transports from TPD on shutdown. CXO-authoritative: publish an
	// empty transport-list snapshot so TPD reconciles every one of our transports
	// away (absence = deletion) — no HTTP DeleteTransports, which an old TPD
	// rate-limits (429) on shutdown. tpdLeafPublisher() uses its own mutex, so this
	// is safe under tm.mx. The publish is best-effort at process exit; anything that
	// doesn't propagate is aged out by TPD's heartbeat timeout (same as a crash).
	// Falls back to the HTTP batch delete only when there is no CXO publisher.
	if len(tpIDs) > 0 {
		if tm.tpdLeafPublisher() != nil {
			tm.publishTPDList(nil)
			tm.Logger.Debugf("Deregistered %d transports via empty CXO transport-list snapshot on close", len(tpIDs))
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			deleted, err := tm.Conf.DiscoveryClient.DeleteTransports(ctx, tpIDs)
			cancel()
			if err != nil {
				tm.Logger.WithError(err).Warnf("Batch deregister completed with error: %d/%d deleted", deleted, len(tpIDs))
			} else {
				tm.Logger.Debugf("Batch deregistered %d/%d transports from TPD", deleted, len(tpIDs))
			}
		}
	}

	// Close underlying transports (skip TPD deregistration since we already did it)
	for _, tr := range tm.tps {
		tr.closeWithoutDeregister()
	}

	for _, client := range tm.netClients {
		err := client.Close()
		if err != nil {
			tm.Logger.WithError(err).Warnf("Failed to close %s client", client.Type())
		}
	}
	if err := tm.closeARClient(); err != nil {
		tm.Logger.WithError(err).Warnf("Failed to close arClient")
	}
	tm.wg.Wait()
	close(tm.readCh)
}

func (tm *Manager) isClosing() bool {
	select {
	case <-tm.done:
		return true
	default:
		return false
	}
}

func (tm *Manager) tpIDFromPK(pk cipher.PubKey, netType types.Type) uuid.UUID {
	return MakeTransportID(tm.Conf.PubKey, pk, netType)
}

// ReadQueue is the depth and capacity of the shared inbound packet queue every
// transport's read loop feeds and the router drains. A full queue means the
// router is not keeping up (a route group whose app stopped reading blocks it),
// and every transport's read loop — pings and pongs included — stalls behind it.
func (tm *Manager) ReadQueue() (depth, capacity int) {
	return len(tm.readCh), cap(tm.readCh)
}

// sudphKeepaliveInterval is how often a sudph transport is pinged on top of
// the transportPingInterval cadence every transport gets. sudph is KCP over a
// hole-punched UDP flow with no keepalive of its own (the quic and tcp
// carriers have one), so a NAT that rebinds the flow between two 60 s pings
// kills it silently: kcp-go pins the source address of the first packet and
// drops the rest, and the peer keys its session by the old address. Pinging
// inside the shortest common UDP mapping lifetime (30 s) keeps the mapping
// alive, and turns a dead flow into pong misses within a minute instead of
// the 3-minute read deadline.
const sudphKeepaliveInterval = 20 * time.Second

// SetHostedEntries sets what returns the local links from this visor to the
// services it hosts, which every transport list publish carries.
func (tm *Manager) SetHostedEntries(f func() []*Entry) { tm.hostedEntries.Store(&f) }

// RepublishTPDList publishes the transport list now, as after a change.
func (tm *Manager) RepublishTPDList() { tm.publishTPDList(tm.currentBareEntries()) }

// Rebind makes every network client that registers with the address
// resolver re-register now, as after the visor moved to another network.
func (tm *Manager) Rebind() {
	tm.mx.RLock()
	defer tm.mx.RUnlock()
	for _, c := range tm.netClients {
		if r, ok := c.(network.Rebinder); ok {
			r.Rebind()
		}
	}
}
