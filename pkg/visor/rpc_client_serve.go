// Package visor pkg/visor/rpc_client_serve.go c3-vis-core
package visor

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	rpc "github.com/0magnet/gobrpc"

	"github.com/skycoin/skywire/pkg/app/appnet"
	"github.com/skycoin/skywire/pkg/cipher"
	dmsgdisc "github.com/skycoin/skywire/pkg/dmsg/disc"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/routing"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

// rpcSkynetDialTimeout bounds the skynet dial before falling back to dmsg. It covers route
// setup only, since a direct transport must already exist.
const rpcSkynetDialTimeout = 2 * time.Second

// rpcSkynetCooldown is how long skynet is skipped after a failed dial or lost conn. 5
// minutes matches the transport auto-upgrade cadence.
const rpcSkynetCooldown = 5 * time.Minute

// hypervisorRPCIdleTimeout closes and redials an idle hypervisor conn, catching silent
// session death. It is under the hypervisor's 2 min dmsg stream timeout.
const hypervisorRPCIdleTimeout = 90 * time.Second

// rpcTransport names what carries a served conn, so a lost skynet one starts the cooldown.
type rpcTransport string

const (
	transportSkynet rpcTransport = "skynet"
	transportDmsg   rpcTransport = "dmsg"
)

func isDone(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return true
	default:
		return false
	}
}

// hasFastTransportTo reports a direct transport to pk. Without one a skynet dial fails or
// hangs for its whole budget.
func hasFastTransportTo(tpM *transport.Manager, pk cipher.PubKey) bool {
	return len(fastTransportsTo(tpM, pk)) > 0
}

// fastTransportsTo lists the types of the direct transports to pk.
func fastTransportsTo(tpM *transport.Manager, pk cipher.PubKey) []tptypes.Type {
	if tpM == nil {
		return nil
	}
	var present []tptypes.Type
	for _, t := range tptypes.PreferenceOrder() {
		if !tptypes.Direct(t) {
			continue
		}
		if tp, err := tpM.GetTransport(pk, t); err == nil && tp != nil {
			present = append(present, t)
		}
	}
	return present
}

// dialHypervisorRPC dials skynet if a direct transport exists and no cooldown runs, else
// dmsg. It returns which path served the conn.
func dialHypervisorRPC(
	ctx context.Context,
	log logging.FieldLogger,
	tpM *transport.Manager,
	dmsgC *dmsg.Client,
	rAddr dmsg.Addr,
	lastSkyFail *atomic.Int64,
) (net.Conn, rpcTransport, error) {
	if hasFastTransportTo(tpM, rAddr.PK) && !inSkynetCooldown(lastSkyFail) {
		skyAddr := appnet.Addr{
			Net:    appnet.TypeSkynet,
			PubKey: rAddr.PK,
			Port:   routing.Port(rAddr.Port),
		}
		skyCtx, cancel := context.WithTimeout(ctx, rpcSkynetDialTimeout)
		conn, err := appnet.DialContext(skyCtx, skyAddr)
		cancel()
		if err == nil {
			log.WithField("via", "skynet").Info("Dialed.")
			return conn, transportSkynet, nil
		}
		// Record the failure so redials use dmsg until the cooldown ends.
		lastSkyFail.Store(time.Now().UnixNano())
		log.WithError(err).Debug("Skynet dial to hypervisor failed; falling back to dmsg.")
	}

	log.WithField("via", "dmsg").Info("Dialing...")
	conn, err := dmsgC.Dial(ctx, rAddr)
	if err != nil {
		return nil, "", err
	}
	return conn, transportDmsg, nil
}

// rpcUpgradePoll is how often a dmsg-served hypervisor RPC conn checks
// whether a direct transport to the hypervisor has appeared.
const rpcUpgradePoll = 3 * time.Second

// shouldUpgradeToSkynet is the decision behind watchForSkynetUpgrade: a
// direct transport exists and skynet is not in its failure cooldown.
func shouldUpgradeToSkynet(fast bool, lastSkyFail *atomic.Int64) bool {
	return fast && !inSkynetCooldown(lastSkyFail)
}

// watchForSkynetUpgrade closes a dmsg conn once skynet is dialable, so it redials on skynet.
func watchForSkynetUpgrade(ctx context.Context, log logging.FieldLogger, tpM *transport.Manager, pk cipher.PubKey, lastSkyFail *atomic.Int64, conn net.Conn) {
	t := time.NewTicker(rpcUpgradePoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if shouldUpgradeToSkynet(hasFastTransportTo(tpM, pk), lastSkyFail) {
				log.Info("Direct transport to hypervisor is up; closing dmsg RPC conn to redial over skynet.")
				_ = conn.Close() //nolint:errcheck,gosec
				return
			}
		}
	}
}

// inSkynetCooldown reports whether the most recent recorded skynet
// failure is recent enough to skip skynet on this dial cycle.
func inSkynetCooldown(lastFail *atomic.Int64) bool {
	last := lastFail.Load()
	if last == 0 {
		return false
	}
	return time.Since(time.Unix(0, last)) < rpcSkynetCooldown
}

const (
	// The rpcDial backoff values pace redials after a transient failure.
	rpcDialInitBackoff   = time.Second
	rpcDialMaxBackoff    = 5 * time.Second
	rpcDialBackoffFactor = 1.3
	// rpcAbsentMaxBackoff caps the redial pause for a hypervisor with no discovery entry. A
	// direct transport from it cuts the pause short.
	rpcAbsentMaxBackoff = time.Minute

	// absentWarnAfter is how many "no discovery entry" dials in a row trigger the one notice.
	absentWarnAfter = 10
)

// isPeerAbsent reports a missing discovery entry. It matches by error and by string, as some
// layers wrap by string.
func isPeerAbsent(err error) bool {
	return err != nil &&
		(errors.Is(err, dmsgdisc.ErrKeyNotFound) || strings.Contains(err.Error(), dmsgdisc.ErrKeyNotFound.Error()))
}

// nextDialBackoff grows a transient-failure pause geometrically to
// rpcDialMaxBackoff; zero (fresh) starts at rpcDialInitBackoff.
func nextDialBackoff(prev time.Duration) time.Duration {
	if prev <= 0 {
		return rpcDialInitBackoff
	}
	next := time.Duration(float64(prev) * rpcDialBackoffFactor)
	if next > rpcDialMaxBackoff {
		return rpcDialMaxBackoff
	}
	return next
}

// absentDialBackoff is the pause after the n-th consecutive "no discovery
// entry" failure: 1s, 2s, 4s, … capped at rpcAbsentMaxBackoff.
func absentDialBackoff(n int) time.Duration {
	d := rpcDialInitBackoff
	for i := 1; i < n && d < rpcAbsentMaxBackoff; i++ {
		d *= 2
	}
	if d > rpcAbsentMaxBackoff {
		return rpcAbsentMaxBackoff
	}
	return d
}

// rpcRestartWindow is how long after its last served conn a hypervisor that
// cannot be reached counts as restarting rather than gone.
const rpcRestartWindow = 10 * time.Minute

// servedRecently reports whether a conn to the hypervisor ended within
// rpcRestartWindow of now.
func servedRecently(lastServed, now time.Time) bool {
	return !lastServed.IsZero() && now.Sub(lastServed) < rpcRestartWindow
}

// hypervisorRedialWait returns the next pause and absent count. A restarting hypervisor
// keeps the short pause.
func hypervisorRedialWait(err error, restarting bool, prev time.Duration, absent int) (time.Duration, int) {
	if isPeerAbsent(err) && !restarting {
		return absentDialBackoff(absent + 1), absent + 1
	}
	return nextDialBackoff(prev), 0
}

// waitForRedial sleeps wait, returning true early if a direct transport to pk appears, and
// false when ctx ends.
func waitForRedial(ctx context.Context, wait time.Duration, tpM *transport.Manager, pk cipher.PubKey) bool {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	poll := time.NewTicker(rpcUpgradePoll)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-deadline.C:
			return true
		case <-poll.C:
			if hasFastTransportTo(tpM, pk) {
				return true
			}
		}
	}
}

// ServeRPCClient repeatedly dials a hypervisor and serves RPC to it, over dmsg or skynet
// (see dialHypervisorRPC).
func ServeRPCClient(ctx context.Context, log logging.FieldLogger, tpM *transport.Manager, dmsgC *dmsg.Client, rpcS *rpc.Server, link *hvLink, rAddr dmsg.Addr, errCh chan<- error) {
	// This goroutine serves one hypervisor, so this is per hypervisor.
	var lastSkyFail atomic.Int64
	dial := func(ctx context.Context) (net.Conn, rpcTransport, error) {
		return dialHypervisorRPC(ctx, log, tpM, dmsgC, rAddr, &lastSkyFail)
	}
	serveRPCClientLoop(ctx, log, tpM, dial, &lastSkyFail, rpcS, link, rAddr.PK, errCh)
}

// hypervisorRPCDialer opens one RPC conn to a hypervisor and names the
// transport carrying it.
type hypervisorRPCDialer func(ctx context.Context) (net.Conn, rpcTransport, error)

// serveRPCClientLoop is ServeRPCClient with the dial passed in, so tests can
// serve over a pipe.
func serveRPCClientLoop(ctx context.Context, log logging.FieldLogger, tpM *transport.Manager, dial hypervisorRPCDialer, lastSkyFail *atomic.Int64, rpcS *rpc.Server, link *hvLink, hvPK cipher.PubKey, errCh chan<- error) {
	var (
		wait         time.Duration // next pause after a failed dial
		absent       int           // consecutive "no discovery entry" failures
		absentWarned bool          // the one-shot notice below has been logged
		lastServed   time.Time     // when the last served conn ended
	)
	for {
		// After a goodbye a redial would undo it at the hypervisor.
		if link != nil && link.said() {
			<-ctx.Done()
			if errCh != nil {
				errCh <- ctx.Err()
			}
			return
		}
		restarting := servedRecently(lastServed, time.Now())
		dialCtx := ctx
		if restarting {
			dialCtx = dmsg.WithoutDialFailBackoff(ctx)
		}
		conn, via, err := dial(dialCtx)
		if err != nil {
			if isDone(ctx) {
				if errCh != nil {
					log.WithError(ctx.Err()).Info("Pushed error into 'errCh'.")
					errCh <- ctx.Err()
				}
				log.WithError(ctx.Err()).Info("Stopped Serving.")
				return
			}
			wait, absent = hypervisorRedialWait(err, restarting, wait, absent)
			if absent > 0 {
				// No discovery entry means a closed tab or offline peer, so back off far longer but wake on
				// a direct transport.
				log.WithError(err).WithField("wait", wait).Debug("Hypervisor is not published; waiting.")
				// Warn once, since a stale key fails forever until an operator removes it, often a paired
				// desk tab whose storage was cleared.
				if absent == absentWarnAfter && !absentWarned {
					absentWarned = true
					log.WithField("attempts", absent).
						Warn("Hypervisor has had no discovery entry for many consecutive dials. " +
							"If this key is gone for good (a closed desk tab, or a host that was " +
							"rekeyed), remove it with `skywire cli visor hv rm <public-key>` — " +
							"until then every retry walks all dmsg servers and fails.")
				}
			} else {
				log.WithError(err).WithField("wait", wait).Debug("Dial to hypervisor failed; retrying.")
			}
			if !waitForRedial(ctx, wait, tpM, hvPK) {
				if errCh != nil {
					errCh <- ctx.Err()
				}
				log.WithError(ctx.Err()).Info("Stopped Serving.")
				return
			}
			continue
		}
		wait, absent = 0, 0
		if conn == nil {
			log.WithField("conn == nil", conn == nil).Warn("An unexpected occurrence happened.")
			continue
		}

		log.WithField("via", string(via)).Info("Serving RPC client...")
		// Close idle conns so a silently dead session cannot leave Read parked forever.
		idleConn := newIdleConn(conn, hypervisorRPCIdleTimeout, log)
		connCtx, cancel := context.WithCancel(ctx) //nolint:gosec // cancel is called once the conn ends
		go func() {
			rpcS.ServeConn(idleConn)
			cancel()
		}()
		if link != nil {
			link.serving(connCtx.Done())
		}
		// A dmsg conn is only the bootstrap, so drop it once a direct transport appears.
		if via == transportDmsg {
			go watchForSkynetUpgrade(connCtx, log, tpM, hvPK, lastSkyFail, idleConn)
		}
		// Redial when the conn ends, not when ServeConn returns, which waits on calls that may hang.
		select {
		case <-connCtx.Done():
		case <-idleConn.ended:
		}
		cancel()
		idleConn.stop()
		lastServed = time.Now()

		// A skynet conn that ends outside shutdown starts the cooldown.
		if via == transportSkynet && !isDone(ctx) {
			lastSkyFail.Store(time.Now().UnixNano())
		}

		log.WithError(conn.Close()).
			WithField("context_done", isDone(ctx)).
			WithField("via", string(via)).
			Debug("Conn closed. Redialing...")
	}
}

// idleConn closes a net.Conn with no Read or Write for idleTimeout, so ServeRPCClient
// redials.
type idleConn struct {
	net.Conn
	lastActivity atomic.Int64 // unix nanos
	idleTimeout  time.Duration
	stopOnce     sync.Once
	stopped      chan struct{}
	// ended closes on the first Read error or Close, when the conn can
	// carry no more calls.
	endOnce sync.Once
	ended   chan struct{}
	log     logging.FieldLogger
}

func newIdleConn(c net.Conn, idleTimeout time.Duration, log logging.FieldLogger) *idleConn {
	ic := &idleConn{
		Conn:        c,
		idleTimeout: idleTimeout,
		stopped:     make(chan struct{}),
		ended:       make(chan struct{}),
		log:         log,
	}
	ic.lastActivity.Store(time.Now().UnixNano())
	go ic.watch()
	return ic
}

func (c *idleConn) end() {
	c.endOnce.Do(func() { close(c.ended) })
}

func (c *idleConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.lastActivity.Store(time.Now().UnixNano())
	}
	if err != nil {
		c.end()
	}
	return n, err
}

// Close closes the conn and marks it ended.
func (c *idleConn) Close() error {
	c.end()
	return c.Conn.Close()
}

func (c *idleConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 {
		c.lastActivity.Store(time.Now().UnixNano())
	}
	return n, err
}

// stop ends the watcher so it does not outlive the conn.
func (c *idleConn) stop() {
	c.stopOnce.Do(func() { close(c.stopped) })
}

func (c *idleConn) watch() {
	t := time.NewTicker(c.idleTimeout / 4)
	defer t.Stop()
	for {
		select {
		case <-c.stopped:
			return
		case now := <-t.C:
			last := time.Unix(0, c.lastActivity.Load())
			if now.Sub(last) >= c.idleTimeout {
				c.log.WithField("idle_for", now.Sub(last)).
					Info("Hypervisor RPC conn idle past threshold; closing to force redial.")
				_ = c.Close() //nolint:errcheck
				return
			}
		}
	}
}
