// Package transport pkg/transport/manager.go c2-net-transport
package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"maps"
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

// PersistentTransports is aliased from pkg/transport/spec, the WASM-clean leaf, so existing
// callers still compile.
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
	// ARTransportLimit >= 0 registers with AR and < 0 never does. Never deregister on transport
	// count, which breaks reachability. Load shedding is the SD drain.
	ARTransportLimit int
	// NoDirectTransports refuses to dial any direct transport. DMSG is still created and inbound
	// transports are unaffected.
	NoDirectTransports bool
	// TransportCreateDeny refuses to create the listed types, including dmsg, on top of
	// NoDirectTransports. For testing, stored normalized.
	TransportCreateDeny []types.Type
}

// RouteChecker reports whether a routing rule uses the transport, which then must not be torn
// down for re-creation.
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
	// arClient is an addrresolver.APIClient, typed `any` to keep net/http out of TinyGo. Get it
	// with ARClient().
	arClient any
	// localMiss holds, per peer, until when EnsureLocalTransport answers
	// ErrNotLocal without asking again.
	localMiss sync.Map
	// ebc is the *appevent.Broadcaster on native builds, typed `any` to keep net/rpc out of
	// TinyGo. It is only stored and forwarded.
	ebc any

	readCh    chan routing.Packet
	closing   atomic.Bool // Close has started, see done
	mx        sync.RWMutex
	wg        sync.WaitGroup
	pingSlots chan struct{} // held by pings on their way
	done      chan struct{}

	readyOnce sync.Once // ensure we only ready once.
	ready     chan struct{}

	factory    network.ClientFactory
	netClients map[types.Type]network.Client

	// routeChecker is called before tearing down an existing transport for re-creation.
	// If it returns true, the transport has active routes and must not be torn down.
	routeChecker   RouteChecker
	routeCheckerMu sync.RWMutex

	// tpdLeafPub mirrors register and deregister into the CXO stats tree. Set by stats init, and
	// nil means HTTP only. See SetTPDLeafPublisher.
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
	// appDirectHandler handles direct app dial packets (route ID 0). The visor sets it with its
	// AppDirect VStreamMux.
	appDirectHandler   func(p routing.Packet, mt *ManagedTransport)
	appDirectHandlerMu sync.RWMutex
	// tpCloseHooks fire once per closed transport. VStream muxes use them to close streams, which
	// otherwise get no FIN or error.
	tpCloseHooks   []func(uuid.UUID) int
	tpCloseHooksMu sync.RWMutex
}

// OnTransportClosed registers fn for every transport close, for the manager's life. Hooks run
// in order outside all locks, and fn must not block.
func (tm *Manager) OnTransportClosed(fn func(uuid.UUID) int) {
	if fn == nil {
		return
	}
	tm.tpCloseHooksMu.Lock()
	tm.tpCloseHooks = append(tm.tpCloseHooks, fn)
	tm.tpCloseHooksMu.Unlock()
}

// fireTransportClosed runs the close hooks outside the lock, so a hook may call back into the
// manager.
func (tm *Manager) fireTransportClosed(id uuid.UUID) {
	tm.tpCloseHooksMu.RLock()
	hooks := append([]func(uuid.UUID) int(nil), tm.tpCloseHooks...)
	tm.tpCloseHooksMu.RUnlock()
	for _, fn := range hooks {
		fn(id)
	}
}

// NewManager creates a Manager, with factories in order of preference. arClient is an
// addrresolver.APIClient and ebc an *appevent.Broadcaster, typed `any` for TinyGo.
func NewManager(log *logging.Logger, arClient any, ebc any, config *ManagerConfig, factory network.ClientFactory) (*Manager, error) {
	if log == nil {
		log = logging.MustGetLogger("tp_manager")
	}
	tm := &Manager{
		Logger:     log,
		Conf:       config,
		tps:        make(map[uuid.UUID]*ManagedTransport),
		pingSlots:  make(chan struct{}, pingFanoutWorkers),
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

// Serve starts all network clients, accepts their connections and runs cleanup and persistent
// reconnection.
func (tm *Manager) Serve(ctx context.Context) {
	// Start the cleanup, reconnect, re-registration, deferred deletion and maintenance
	// goroutines.
	ctx = tm.contextUntilClose(ctx)
	tm.wg.Go(func() { tm.runReconnectPersistent(ctx) })
	tm.wg.Go(func() { tm.runReRegisterTransports(ctx) })
	tm.wg.Go(func() { tm.runDeferredDeletions(ctx) })
	tm.wg.Go(func() { tm.runTransportMaintenance(ctx) })
	tm.wg.Go(func() { tm.serveLockWatchdog(ctx.Done()) })
	tm.Logger.Debug("transport manager is serving.")
}

// contextUntilClose is ctx, ended early when the manager closes.
func (tm *Manager) contextUntilClose(ctx context.Context) context.Context {
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		defer cancel()
		select {
		case <-ctx.Done():
		case <-tm.done:
		}
	}()
	return ctx
}

// runTransportMaintenance does log flush and pings for all transports from one goroutine, as
// per-transport tickers dominated CPU on hubs. Pings are spread by slot.
func (tm *Manager) runTransportMaintenance(ctx context.Context) {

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
			tm.cleanupTransports()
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

// probeUnmeasuredTransports probes up to maxBwProbesPerPass transports with no or stale
// estimate. Busy ones are skipped, as real traffic measures them.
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

// recordAllTransportLogs flushes every live transport's log entry inline, which is cheap with
// the in-memory store.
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

// pingSlotTick is how often the loop pings the transports whose slot is due. Slots only
// spread them within their interval.
const pingSlotTick = time.Second

// pingSlot is the tick, out of slots, on which the transport with id is
// pinged. It depends on the id alone, so each transport keeps its interval.
func pingSlot(id uuid.UUID, slots int) int {
	h := fnv.New32a()
	h.Write(id[:])                        //nolint:errcheck,gosec // fnv never fails
	return int(h.Sum32() % uint32(slots)) //nolint:gosec // slots is a small positive constant
}

// pingDueTransports pings due slots, avoiding bursts that cause latency spikes on home
// routers. Writes can stall, so at most pingFanoutWorkers run at once.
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

	// The caller does the upkeep of all transports, so it must not wait for a
	// stuck one. That one is skipped until its last ping is through.
	for _, mt := range snapshot {
		if !mt.pinging.CompareAndSwap(false, true) {
			continue
		}
		go func() {
			defer mt.pinging.Store(false)
			tm.pingSlots <- struct{}{}
			defer func() { <-tm.pingSlots }()
			mt.tickPing()
		}()
	}
}

// pingFanoutWorkers is how many pings are sent at the same time.
const pingFanoutWorkers = 32

func (tm *Manager) runReconnectPersistent(ctx context.Context) {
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

	// With a CXO publisher the tombstone leaf is the deregister signal. Skip HTTP delete, which
	// can hit TPD rate limits (429). HTTP is the fallback without CXO.
	if tm.tpdLeafPublisher() != nil {
		// Re-publish the full list, which omits closed ids, so TPD removes them. No HTTP delete.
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
	// Re-registration is only a liveness signal. Bandwidth and latency go over the visor's CXO
	// telemetry feed.
	tm.mx.RLock()
	bareEntries := make([]*Entry, 0, len(tm.tps))
	for _, tp := range tm.tps {
		if tp.Closed() {
			continue
		}
		// Skip self-loop transports. Publishing them would mislead other visors' pathfinders.
		if tp.Entry.Edges[0] == tp.Entry.Edges[1] {
			continue
		}
		bareEntries = append(bareEntries, &tp.Entry)
	}
	tm.mx.RUnlock()

	// With a CXO publisher, publish entry leaves and skip HTTP re-register, the fallback without
	// CXO. TODO: unify into one snapshot leaf.
	if tm.tpdLeafPublisher() != nil {
		// Snapshot model: publish the full transport list as one leaf; TPD reconciles
		// (register new + deregister absent). Replaces per-transport entry/tombstone.
		tm.Logger.Debugf("Publishing %d transports to TPD via CXO transport-list snapshot", len(bareEntries))
		tm.publishTPDList(bareEntries)
		return
	}

	// Publish even when empty, or readers keep the previous stale list under our PK.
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

// TPDLeafPublisher mirrors register and deregister into CXO. It is an interface so transport
// does not depend on cxo/treestore, and init_stats.go wires it.
type TPDLeafPublisher interface {
	Put(path string, value []byte) error
	Delete(path string) error
}

// SetTPDLeafPublisher sets or clears (nil) the CXO publisher. It is safe after Serve and does
// not affect HTTP registration.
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

// TPDLeafPublisherSet reports whether CXO mirroring is on. The full snapshot then
// self-heals, so callers can skip HTTP verify and reconcile.
func (tm *Manager) TPDLeafPublisherSet() bool { return tm.tpdLeafPublisher() != nil }

// currentBareEntries returns live non-self-loop entries for TPD, excluding closed transports
// even before GC removes them.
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

// tpdListPath is the list snapshot leaf. It is top-level so it lands early in TPD's often
// partial Root fill. TPD falls back to "transports/list".
const tpdListPath = "tp-list"

// publishTPDList publishes the full list as one CXO leaf. TPD reconciles against it, so
// absence means deletion and missed updates self-heal.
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
	// Publish the compact form, about 62% smaller, so it fills within the short announce conn.
	// TPD rebuilds it with EntryFromCompact.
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
	// CXO sends bytes verbatim, so gzip here. Readers detect gzip and pass raw bodies through
	// (#4105), so mixed versions work.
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
	// All Set*Handler funcs must never hold a handler mutex while taking tm.mx, as
	// acceptTransport locks in the reverse order and would deadlock.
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

// SetAppDirectHandler sets the route-ID-0 app dial handler, which delivers inbound direct
// dials without route setup.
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

// applyHandlers copies the current handlers to mTp. Call it once mTp is in tm.tps, or
// handlers set during its dial are missed and packets are dropped.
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

// SetRouteChecker sets the check that blocks re-creating a transport which routing rules
// reference.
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

// InitClient initializes a network client. It is safe to call again, and the previous client
// is closed when replaced.
func (tm *Manager) InitClient(ctx context.Context, netType types.Type, port int) {
	client, err := tm.factory.MakeClient(netType, port)
	if err != nil {
		if errors.Is(err, network.ErrWebRTCUnavailable) {
			// Expected on a runtime with no peer connection (a plain Web
			// Worker): the type is simply not offered here, not broken.
			tm.Logger.WithError(err).Infof("Not registering %s transport client in this runtime", netType)
			return
		}
		// Do not install the result, as MakeClient returns nil with an error and that would break a
		// working client.
		tm.Logger.WithError(err).Warnf("Cannot initialize %s transport client; keeping the existing one", netType)
		return
	}

	// Swap under the lock and close outside it, as Close waits on serve goroutines.
	tm.mx.Lock()
	if tm.isClosing() {
		tm.mx.Unlock()
		if cerr := client.Close(); cerr != nil {
			tm.Logger.WithError(cerr).Debugf("Closing the %s client made during shutdown", netType)
		}
		return
	}
	prev := tm.netClients[netType]
	tm.netClients[netType] = client
	tm.mx.Unlock()

	// Close the evicted client, or its AR re-registration loop keeps advertising the old port and
	// its goroutines leak.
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

// HTTPAcceptor returns netType's client as an http.Handler if it can take handshakes from
// another HTTP server, as native WS can. The hypervisor UI port mounts it.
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
		if tm.isClosing() {
			return
		}
		tm.Logger.WithError(err).Fatalf("failed to listen on network '%s' of port '%d'",
			client.Type(), skyenv.TransportPort)
		return
	}
	tm.Logger.Debugf("listening on network: %s", client.Type())
	// Close waits for tm.wg after it took this lock, so nothing may join later.
	tm.mx.Lock()
	defer tm.mx.Unlock()
	if tm.isClosing() {
		return
	}
	if client.Type() != types.DMSG {
		tm.wg.Add(1)
	}
	go tm.acceptTransports(ctx, lis, netType)
}

// acceptHandshakesMax bounds the inbound handshakes of one type that run at
// once. A peer that connects and stays silent holds one for up to 20 seconds.
const acceptHandshakesMax = 64

func (tm *Manager) acceptTransports(ctx context.Context, lis network.Listener, t types.Type) {
	// we do not close dmsg client explicitly, so we don't have to wait for it to finish
	if t != types.DMSG {
		defer tm.wg.Done()
	}
	ctx = tm.contextUntilClose(ctx)
	var handshakes sync.WaitGroup
	defer handshakes.Wait()
	slots := make(chan struct{}, acceptHandshakesMax)
	for {
		select {
		case <-ctx.Done():
			return
		case slots <- struct{}{}:
		}
		transport, err := lis.AcceptTransport()
		if err != nil {
			<-slots
			log := tm.Logger.WithError(err)
			if errors.Is(err, dmsg.ErrEntityClosed) {
				log.Debug("Dmsg client stopped serving.")
				return
			}
			if errors.Is(err, io.ErrClosedPipe) {
				return
			}
			log.Warnf("Failed to accept transport")
			select {
			case <-ctx.Done():
				return
			case <-time.After(acceptErrorPause):
			}
			continue
		}
		handshakes.Go(func() {
			defer func() { <-slots }()
			if err := tm.settleInbound(ctx, transport); err != nil {
				tm.Logger.WithError(err).Warnf("Failed to accept transport")
			}
		})
	}
}

// acceptErrorPause keeps a listener that fails at once, as with no free file
// descriptors, from using a whole core.
const acceptErrorPause = 100 * time.Millisecond

// cleanupTransports drops closed transports from the map. It runs on the
// maintenance loop's ping tick so an idle visor wakes once a second, not twice.
func (tm *Manager) cleanupTransports() {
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

// PreferredDirectCreateOrder returns this visor's initialized direct types in
// tptypes.PreferenceOrder. DMSG is excluded as the last resort.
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

// preferredDirectOrder filters the preference order to direct types in `have`. It is separate
// for unit tests.
func preferredDirectOrder(have map[types.Type]bool) []types.Type {
	var out []types.Type
	for _, t := range types.PreferenceOrder() {
		if t != types.DMSG && types.Direct(t) && have[t] {
			out = append(out, t)
		}
	}
	return out
}

// EnsureBestTransport makes a direct transport to remote if none exists, using DMSG (logged
// at WARN) only if all fail. Types in skip are not tried.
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
	// Collect every type's failure, as the last one alone misleads about the cause.
	var attemptErrs []error
	for _, nt := range order {
		if skipSet[nt] {
			continue
		}
		// Bound each attempt so a hanging type cannot starve the later ones.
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
	// Last resort DMSG relay, skippable with types.DMSG in `skip`. js disables it, as each dial
	// left a dmsg transport that wedged the runtime.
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
	return tm.settleInbound(ctx, transport)
}

// settleInbound runs the settlement handshake on a new inbound connection and
// makes it the connection of the managed transport of that peer.
func (tm *Manager) settleInbound(ctx context.Context, transport network.Transport) error {
	tm.Logger.Debugf("recv transport request: type(%s) remote(%s)", transport.Network(), transport.RemotePK())

	mTp, created, err := tm.prepareAccept(transport)
	if err != nil {
		if closeErr := transport.Close(); closeErr != nil {
			tm.Logger.WithError(closeErr).Debug("Failed to close the connection of a transport that was not accepted")
		}
		return err
	}
	if mTp == nil {
		return nil // rejected: the existing transport carries active routes
	}

	// The settlement handshake can block 20s, so run it outside tm.mx, or silent dialers freeze
	// every peer.
	var gate InboundGate
	if g := tm.inboundGate.Load(); created && g != nil {
		gate = *g
	}
	if err := mTp.accept(ctx, transport, gate); err != nil {
		if errors.Is(err, ErrInboundRefused) {
			tm.Logger.Debugf("refused inbound tp: type(%s) remote(%s)", transport.Network(), transport.RemotePK())
			if closeErr := transport.Close(); closeErr != nil {
				tm.Logger.WithError(closeErr).Debug("Failed to close refused transport")
			}
			mTp.closeIfUnset("inbound refused")
			return nil
		}
		// Close the transport to prevent CLOSE_WAIT connection leak
		if closeErr := transport.Close(); closeErr != nil {
			tm.Logger.WithError(closeErr).Warn("Failed to close transport after Accept error")
		}
		if created {
			mTp.closeIfUnset("inbound settlement failed")
		}
		return err
	}

	tm.Logger.Debugf("accepted tp: type(%s) remote(%s) tpID(%s) new(%v)", transport.Network(), transport.RemotePK(), mTp.Entry.ID, created)
	tm.lastInbound.note(transport.Network(), time.Now())

	// Nudge the re-registration loop to batch-register this transport with TPD soon.
	// Registration is deferred to avoid per-transport HTTP calls that hit rate limits.
	select {
	case tm.regNudge <- struct{}{}:
	default: // nudge already pending
	}

	// Do not measure latency on the accepting side, or both visors may set up ping routes on the
	// same port.

	return nil
}

// prepareAccept finds or creates the transport for a conn under tm.mx. It returns (nil,
// false, nil) if active routes reject it. Handshake without the lock.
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
			ConnReplaced:   tm.fireTransportClosed,
			Initiator:      false, // remote dialed us — incoming transport
		})
		tm.applyHandlers(mTp)

		mTp.Start(tm.readCh, func() {
			tm.mx.Lock()
			// Delete only if the entry is still us, or we would evict a live successor with the same
			// tpID.
			if cur, ok := tm.tps[mTp.Entry.ID]; ok && cur == mTp {
				delete(tm.tps, mTp.Entry.ID)
			}
			tm.mx.Unlock()
		})

		tm.tps[tpID] = mTp
		tm.track(mTp)
	} else {
		// If routes use the existing transport, return it rather than let setTransport break them.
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

// ErrTransportCreateDisabled means policy forbids dialing this type. Inbound transports are
// unaffected.
var ErrTransportCreateDisabled = errors.New("transport creation disabled for this type by policy")

// KnownNetwork reports a known network type. Callers holding tm.mx must use
// isKnownNetworkLocked, as a recursive RLock deadlocks with a pending writer.
func (tm *Manager) KnownNetwork(netName types.Type) bool {
	tm.mx.RLock()
	defer tm.mx.RUnlock()
	return tm.isKnownNetworkLocked(netName)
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

// closeARClient closes arClient if it has a Close method, as it is typed `any`.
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

// transportCreateDenied is the single policy check for dialing netType. dmsg is exempt from
// NoDirectTransports but not from TransportCreateDeny.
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

// CanCreateTransport reports whether policy allows dialing netType, so callers can skip types
// that would be refused.
func (tm *Manager) CanCreateTransport(netType types.Type) bool {
	return !tm.transportCreateDenied(netType)
}

func (tm *Manager) saveTransportInternal(ctx context.Context, remote cipher.PubKey, netType types.Type, label Label, opts SaveTransportOptions) (*ManagedTransport, error) {
	if !tm.KnownNetwork(netType) {
		return nil, ErrUnknownNetwork
	}
	if tm.transportCreateDenied(netType) {
		tm.Logger.Debugf("Refusing to create %s transport to %s: disabled by transport-creation policy", netType, remote)
		return nil, ErrTransportCreateDisabled
	}

	tpID := tm.tpIDFromPK(remote, netType)
	tm.Logger.Debugf("Initializing TP with ID %s", tpID)

	oldMTp, err := tm.GetTransportByID(tpID)
	if err == nil && !oldMTp.Closed() {
		tm.Logger.Debug("Found an old mTp from internal map.")
		return oldMTp, nil
	}
	// Do not return a closed, not yet reaped transport. Create a fresh one.

	f, lead := tm.dials.join(tpID)
	if !lead {
		select {
		case <-f.done:
			if shared := errors.Is(f.err, context.DeadlineExceeded) || errors.Is(f.err, context.Canceled); shared && ctx.Err() == nil {
				// The caller that dialed ran out of time. This one has some left.
				return tm.saveTransportInternal(ctx, remote, netType, label, opts)
			}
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

	// Use a no-op discovery client for self-transports, which cannot route, and for NoRegister.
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
		ConnReplaced:   tm.fireTransportClosed,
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
	if tm.isClosing() {
		tm.mx.Unlock()
		mTp.closeWithoutDeregister()
		return nil, io.ErrClosedPipe
	}
	// The dial ran unlocked, so another transport may have won. Discard ours without
	// deregistering, as they share the TPD entry.
	if existing, ok := tm.tps[tpID]; ok && !existing.Closed() {
		tm.mx.Unlock()
		mTp.closeWithoutDeregister()
		return existing, nil
	}
	tm.tps[tpID] = mTp
	tm.track(mTp)
	tm.applyHandlers(mTp)
	tm.mx.Unlock()
	// Serve outlives the dial, so it must not use the dial ctx, which would kill the QUIC
	// datagram loop (#2607).
	mTp.Start(tm.readCh, nil)

	tm.Logger.Debugf("saved transport: remote(%s) type(%s) tpID(%s)", remote, netType, tpID)

	// Nudge re-registration, or a dial-only visor such as a browser stays unroutable until the
	// 90s ticker.
	select {
	case tm.regNudge <- struct{}{}:
	default: // nudge already pending
	}

	// Latency is now measured at the transport level via transport-level
	// ping/pong frames in the managed transport's pingLoop, so no callback needed.

	return mTp, nil
}

// TransportRemoteAddrs returns non-DMSG peer IPs for vpn-client exemptions. All must bypass
// the tunnel, or it severs transports or itself.
func (tm *Manager) TransportRemoteAddrs() []string {
	var addrs []string

	tm.mx.RLock()
	defer tm.mx.RUnlock()

	for _, tp := range tm.tps {
		if tp.Entry.Type == types.DMSG {
			continue
		}
		// getTransport() locks, as close() can nil tp.transport between check and use.
		netTp := tp.getTransport()
		if netTp == nil {
			continue
		}
		remoteRaw := netTp.RemoteRawAddr().String()
		// Only emit IP hosts, as a non-IP address such as webrtc's makes vpn-client startup fail.
		if remoteRaw != "" && hostIsIP(remoteRaw) {
			addrs = append(addrs, remoteRaw)
		}
	}

	return addrs
}

// SameLANPeers returns direct non-DMSG peers on our LAN (private IP, our public IP or a
// shared /24), which make poor intermediates. self may be nil.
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

// SameNetwork reports a peer at a private, own public or interface IP, which rewards do not
// pay. Unlike SameLANPeers a /24 does not count, nor does dmsg.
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

	// Close asynchronously so RPC deletes return quickly. Reconciliation catches TPD failures.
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

	// Wait for all transports to close so TPD cleanup finishes, with a timeout in case TPD is
	// unreachable.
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
	select {
	case p := <-tm.readCh:
		return p, nil
	case <-tm.done:
		return nil, ErrNotServing
	}
}

// STATE

// Transport obtains a Transport via a given Transport ID.
func (tm *Manager) Transport(id uuid.UUID) *ManagedTransport {
	tm.mx.RLock()
	tr := tm.tps[id]
	tm.mx.RUnlock()
	return tr
}

// WalkTransports runs walk over a snapshot outside tm.mx, so a slow or panicking callback
// cannot wedge the manager.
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
	if !tm.closing.CompareAndSwap(false, true) {
		return
	}
	close(tm.done)

	// Work on copies. The goroutines waited for below need tm.mx to finish.
	tm.mx.Lock()
	tps := slices.Collect(maps.Values(tm.tps))
	clients := slices.Collect(maps.Values(tm.netClients))
	tm.mx.Unlock()

	// Collect transport IDs for batch deregistration (skip noop clients)
	var tpIDs []uuid.UUID
	for _, tr := range tps {
		// Skip transports with noop discovery client (self-transports)
		if _, ok := tr.dc.(*noopDiscoveryClient); !ok {
			tpIDs = append(tpIDs, tr.Entry.ID)
		}
	}

	// On shutdown publish an empty CXO list so TPD drops our transports, with HTTP batch delete
	// only when there is no CXO publisher.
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
	for _, tr := range tps {
		tr.closeWithoutDeregister()
	}

	for _, client := range clients {
		err := client.Close()
		if err != nil {
			tm.Logger.WithError(err).Warnf("Failed to close %s client", client.Type())
		}
	}
	if err := tm.closeARClient(); err != nil {
		tm.Logger.WithError(err).Warnf("Failed to close arClient")
	}
	// readCh stays open. A transport that is still reading could send on it.
	tm.wg.Wait()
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

// ReadQueue returns depth and capacity of the shared inbound queue. When it is full, every
// transport's read loop stalls, pings included.
func (tm *Manager) ReadQueue() (depth, capacity int) {
	return len(tm.readCh), cap(tm.readCh)
}

// sudphKeepaliveInterval is the extra sudph ping period. KCP has no keepalive, so this stays
// under the 30s UDP mapping lifetime or NAT rebinds kill the flow.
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
