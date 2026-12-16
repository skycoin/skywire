// Package dmsgtracker pkg/visor/dmsgtracker/dmsg_tracker.go c3-vis-core
package dmsgtracker

import (
	"context"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgctrl"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// isExpectedTrackerLookupErr classifies failures that happen during
// normal operation: a peer that disappeared from discovery, or the
// per-attempt deadline firing because we were already shutting down or
// the network was slow. Loudly logging these spams the warn channel
// without giving operators anything actionable.
func isExpectedTrackerLookupErr(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if errors.Is(err, disc.ErrKeyNotFound) {
		return true
	}
	// Fallback: dmsg discovery returns the error wrapped with a string
	// path through net/http, so errors.Is won't catch every case.
	msg := err.Error()
	if strings.Contains(msg, "context canceled") ||
		strings.Contains(msg, "context deadline exceeded") ||
		strings.Contains(msg, "entry is not found") ||
		// dmsg error 202: the peer is in discovery but we currently can't
		// reach its delegated dmsg server. For a best-effort latency
		// tracker this is the same benign "peer unreachable right now"
		// class as the peer being offline — not a real failure to warn on.
		strings.Contains(msg, "cannot connect to delegated server") {
		return true
	}
	return false
}

// Default values for DmsgTrackerManager
const (
	DefaultDTMUpdateInterval = skyenv.DmsgTrackerUpdateInterval
	// trackerReadIdle is how long after its last read a tracker is still
	// updated.
	trackerReadIdle         = 5 * time.Minute
	DefaultDTMUpdateTimeout = skyenv.DmsgTrackerUpdateTimeout

	// failedEstablishBackoff is how long a PK whose tracker could not be
	// established (peer offline, not in discovery, or its delegated dmsg
	// server unreachable — error 202) is skipped before we try again.
	// Without it, every GetBulk/ShouldGet for an unreachable peer re-dials
	// it on the spot, flooding the log and churning dmsg dials.
	failedEstablishBackoff = 5 * time.Minute
)

// DmsgClientSummary summaries a dmsg client.
type DmsgClientSummary struct {
	PK        cipher.PubKey `json:"public_key"`
	ServerPK  cipher.PubKey `json:"server_public_key"`
	RoundTrip time.Duration `json:"round_trip"`
}

// DmsgTracker tracks a dmsg client.
type DmsgTracker struct {
	sum  DmsgClientSummary // dmsg summary
	ctrl *dmsgctrl.Control // dmsg ctrl
	// readAt is when a caller last read sum. updateAllTrackers pings only
	// trackers read within trackerReadIdle, guarded by Manager.mx.
	readAt time.Time
}

// newDmsgTracker creates a new DmsgTracker.
func newDmsgTracker(ctx context.Context, dmsgC *dmsg.Client, pk cipher.PubKey) (dt *DmsgTracker, err error) {
	conn, err := dmsgC.DialStream(ctx, dmsg.Addr{PK: pk, Port: skyenv.DmsgCtrlPort})
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = conn.Close() //nolint:errcheck
		}
	}()

	ctrl := dmsgctrl.ControlStream(conn)

	dur, err := ctrl.Ping(ctx)
	if err != nil {
		return nil, err
	}

	dt = &DmsgTracker{
		sum: DmsgClientSummary{
			PK:        conn.RawRemoteAddr().PK,
			ServerPK:  conn.ServerPK(),
			RoundTrip: dur,
		},
		ctrl: ctrl,
	}

	return dt, nil
}

// Update updates the dmsg client summary.
func (dt *DmsgTracker) Update(ctx context.Context) error {
	dur, err := dt.ctrl.Ping(ctx)
	if err != nil {
		return err
	}

	dt.sum.RoundTrip = dur
	return nil
}

// Manager tracks round trip durations for dmsg client connections.
type Manager struct {
	updateInterval time.Duration
	updateTimeout  time.Duration

	log *logging.Logger
	dc  *dmsg.Client
	dts map[cipher.PubKey]*DmsgTracker
	mx  sync.Mutex

	// Track PKs with establishment attempts in progress to avoid duplicate
	// goroutines, and the time of the last failed attempt per PK so an
	// unreachable peer isn't re-dialed on every cycle (negative-cache
	// backoff). Both are guarded by inProgressMx.
	inProgress   map[cipher.PubKey]struct{}
	recentFail   map[cipher.PubKey]time.Time
	inProgressMx sync.Mutex

	done     chan struct{}
	doneOnce sync.Once
}

// NewDmsgTrackerManager creates a new dmsg tracker manager.
func NewDmsgTrackerManager(mLog *logging.MasterLogger, dc *dmsg.Client, updateInterval, updateTimeout time.Duration) *Manager {
	log := mLog.PackageLogger("dmsg_tracker_manager")
	if updateInterval == 0 {
		updateInterval = DefaultDTMUpdateInterval
	}
	if updateTimeout == 0 {
		updateTimeout = DefaultDTMUpdateTimeout
	}

	dtm := &Manager{
		updateInterval: updateInterval,
		updateTimeout:  updateTimeout,
		log:            log,
		dc:             dc,
		dts:            make(map[cipher.PubKey]*DmsgTracker),
		inProgress:     make(map[cipher.PubKey]struct{}),
		recentFail:     make(map[cipher.PubKey]time.Time),
		done:           make(chan struct{}),
	}

	if dc != nil {
		go dtm.serve()
	}

	return dtm
}

// Serve serves the dmsg tracker manager.
func (dtm *Manager) serve() {
	ctx, cancel := context.WithCancel(context.Background()) //nolint:gosec // cancel is called when dtm.done is closed
	go func() {
		<-dtm.done
		cancel()
	}()

	t := time.NewTicker(dtm.updateInterval)
	defer t.Stop()

	for {
		select {
		case <-dtm.done:
			return
		case <-t.C:
			dtm.updateAllTrackers(ctx)
		}
	}
}

func (dtm *Manager) updateAllTrackers(ctx context.Context) {
	dtm.mx.Lock()
	defer dtm.mx.Unlock()

	cancelCtx, cancel := context.WithDeadline(ctx, time.Now().Add(dtm.updateTimeout))
	defer cancel()

	log := dtm.log.WithField("func", "dtm.updateAllTrackers")

	type errReport struct {
		pk  cipher.PubKey
		err error
	}

	// A tracker nobody has read lately is left alone: each update is a
	// round trip through a dmsg server, which wakes a phone's radio.
	now := time.Now()
	var due []*DmsgTracker
	for _, dt := range dtm.dts {
		if now.Sub(dt.readAt) < trackerReadIdle {
			due = append(due, dt)
		}
	}
	dtsLen := len(due)
	errCh := make(chan errReport, dtsLen)
	for _, dt := range due {
		go func() {
			err := dt.Update(cancelCtx)
			select {
			case errCh <- errReport{pk: dt.sum.PK, err: err}:
			case <-cancelCtx.Done():
				// Context canceled while trying to send — don't block
			}
		}()
	}

	for range dtsLen {
		select {
		case r := <-errCh:
			if r.err != nil {
				log.WithError(r.err).
					WithField("client_pk", r.pk).
					Warn("Removing dmsg client tracker.")
				delete(dtm.dts, r.pk)
			}
		case <-cancelCtx.Done():
			// Don't wait for remaining goroutines
			return
		}
	}
}

// ShouldGet obtains a DmsgClientSummary of the client of given pk.
// If one are not found internally, a new goroutine of tracker stream is to be established.
func (dtm *Manager) ShouldGet(ctx context.Context, pk cipher.PubKey) (DmsgClientSummary, error) {
	dtm.mx.Lock()
	defer dtm.mx.Unlock()

	if isDone(dtm.done) {
		return DmsgClientSummary{}, io.ErrClosedPipe
	}

	if e, ok := dtm.dts[pk]; ok && !isDone(e.ctrl.Done()) {
		e.readAt = time.Now()
		return e.sum, nil
	}

	go dtm.establishTracker(ctx, pk)

	return DmsgClientSummary{}, nil
}

// Get obtains a DmsgClientSummary of the client with given public key.
func (dtm *Manager) Get(pk cipher.PubKey) (DmsgClientSummary, bool) {
	dtm.mx.Lock()
	defer dtm.mx.Unlock()

	if isDone(dtm.done) {
		return DmsgClientSummary{}, false
	}

	return dtm.get(pk)
}

// mustEstablishTracker creates / re-creates tracker when dmsgTrackerMap entry got deleted, and reconnected.
// It is ment to be used as a goroutine and saves the new DmsgTracker to dtm.dts.
func (dtm *Manager) establishTracker(ctx context.Context, pk cipher.PubKey) {
	// Skip if establishment is already in progress for this PK, or if a
	// recent attempt failed and we're still within the backoff window.
	dtm.inProgressMx.Lock()
	if _, exists := dtm.inProgress[pk]; exists {
		dtm.inProgressMx.Unlock()
		return // Another goroutine is already working on this PK
	}
	if t, ok := dtm.recentFail[pk]; ok && time.Since(t) < failedEstablishBackoff {
		dtm.inProgressMx.Unlock()
		return // Recently failed — don't re-dial an unreachable peer every cycle
	}
	dtm.inProgress[pk] = struct{}{}
	dtm.inProgressMx.Unlock()

	// Ensure we remove from inProgress when done
	defer func() {
		dtm.inProgressMx.Lock()
		delete(dtm.inProgress, pk)
		dtm.inProgressMx.Unlock()
	}()

	log := dtm.log.WithField("func", "dtm.establishTracker")

	// Callers return before this goroutine dials, so their cancel must not
	// abort the dial. updateTimeout still bounds it.
	dCtx, cancel := context.WithDeadline(context.WithoutCancel(ctx), time.Now().Add(dtm.updateTimeout))
	defer cancel()

	dt, err := newDmsgTracker(dCtx, dtm.dc, pk)
	if err != nil {
		// Remember the failure so the backoff above skips this PK on the
		// next cycle(s) instead of re-dialing an unreachable peer.
		dtm.inProgressMx.Lock()
		dtm.recentFail[pk] = time.Now()
		dtm.inProgressMx.Unlock()

		// "entry not found", cancel/deadline, and "cannot connect to
		// delegated server" (202) are expected when a peer is offline or
		// unreachable via dmsg; downgrade to debug so the warn channel
		// stays useful for real failures.
		entry := log.WithError(err).WithField("client_pk", pk)
		if isExpectedTrackerLookupErr(err) {
			entry.Debug("Skipped dmsgtracker client (peer not in discovery, unreachable, or lookup canceled).")
		} else {
			entry.Warn("Failed to re-create dmsgtracker client.")
		}
		return
	}
	if dt != nil {
		dtm.mx.Lock()
		dt.readAt = time.Now()
		dtm.dts[pk] = dt
		dtm.mx.Unlock()
		dtm.inProgressMx.Lock()
		delete(dtm.recentFail, pk)
		dtm.inProgressMx.Unlock()
		log.WithField("client_pk", pk).Debug("Dmsgtracker client Established.")
	}
}

// GetBulk obtains bulk dmsg client summaries.
// If one are not found internally, a new goroutine of tracker stream is to be established.
func (dtm *Manager) GetBulk(ctx context.Context, pks []cipher.PubKey) []DmsgClientSummary {
	out := make([]DmsgClientSummary, 0)

	for _, pk := range pks {
		ds, ok := dtm.Get(pk)
		if !ok {
			// we establish tracker if there is none
			go dtm.establishTracker(ctx, pk)
			continue // Don't append empty summary with 0ms latency
		}
		out = append(out, ds)
	}

	sort.Slice(out, func(i, j int) bool {
		outI := out[i].PK.Big()
		outJ := out[j].PK.Big()
		return outI.Cmp(outJ) < 0
	})

	return out
}

func (dtm *Manager) get(pk cipher.PubKey) (DmsgClientSummary, bool) {
	dt, ok := dtm.dts[pk]
	if !ok {
		return DmsgClientSummary{}, false
	}
	dt.readAt = time.Now()
	return dt.sum, true
}

// Close implements io.Closer
func (dtm *Manager) Close() error {
	log := dtm.log.WithField("func", "dtm.Close")

	dtm.mx.Lock()
	defer dtm.mx.Unlock()

	closed := false

	dtm.doneOnce.Do(func() {
		closed = true
		close(dtm.done)

		for pk, dt := range dtm.dts {
			if err := dt.ctrl.Close(); err != nil {
				log.WithError(err).
					WithField("client_pk", pk).
					Warn("Dmsg client closed with error.")
			}
		}
	})

	if !closed {
		return io.ErrClosedPipe
	}

	return nil
}

// InProgressCount returns the number of tracker establishments currently in progress.
func (dtm *Manager) InProgressCount() int {
	dtm.inProgressMx.Lock()
	defer dtm.inProgressMx.Unlock()
	return len(dtm.inProgress)
}

func isDone(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}
