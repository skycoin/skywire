// Package commands cmd/apps/skychat/commands/pairing_rpc.go c4-app-chat
//
// Reconnect wrapper for the visor RPC client. rpcClient.Call closes the conn on one timeout,
// so without redial every later call returns rpc.ErrShutdown.

package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	rpc "github.com/0magnet/gobrpc"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// pairRPCMu guards pairRPC. All reads/writes of the package-level
// pairRPC pointer must go through the accessors below.
var pairRPCMu sync.RWMutex

// pairRPCWatchdogCancel stops the background health-check goroutine.
var pairRPCWatchdogCancel context.CancelFunc

// errPairRPCUnavailable means no usable client, because pairing is off or dialing failed.
var errPairRPCUnavailable = errors.New("pair-rpc unavailable")

// pairRPCLocalGen is the visorapi.LocalAPIGeneration pairRPC was taken at
// when it is the in-process visor, zero otherwise. Guarded by pairRPCMu.
var pairRPCLocalGen uint64

// pairRPCGeneration counts the clients swapped in, so a loop holding state
// tied to one visor run can tell it now talks to another.
var pairRPCGeneration atomic.Uint64

// pairRPCGet returns the client, which may be nil. It picks up a restarted in-process visor,
// since the old API answers GroupWait with nothing forever.
func pairRPCGet() visorapi.API {
	pairRPCMu.RLock()
	cli, gen := pairRPC, pairRPCLocalGen
	pairRPCMu.RUnlock()
	switch {
	case gen != 0 && gen != visorapi.LocalAPIGeneration():
		return connectPairRPCLocked("in-process visor changed")
	case cli == nil && pairEnable && visorapi.LocalAPI() != nil:
		return connectPairRPCLocked("in-process visor registered")
	}
	return cli
}

// pairRPCAlive reports whether a client is set, under the mutex.
func pairRPCAlive() bool { return pairRPCGet() != nil }

// connectPairRPCLocked closes any old client and dials a new one under the write lock. It
// returns nil if dialing fails or pairing is off.
func connectPairRPCLocked(reason string) visorapi.API {
	if !pairEnable {
		return nil
	}
	pairRPCMu.Lock()
	defer pairRPCMu.Unlock()

	// Close any previous client so the old conn doesn't linger.
	if old := pairRPC; old != nil {
		if c, ok := old.(io.Closer); ok {
			_ = c.Close() //nolint:errcheck
		}
		pairRPC = nil
	}
	pairRPCLocalGen = 0

	// In-process, use the API directly, the only way with no RPC listener (Android). Read the
	// generation first so a change in between is seen as stale next call.
	localGen := visorapi.LocalAPIGeneration()
	if api := visorapi.LocalAPI(); api != nil {
		pairRPC = api
		pairRPCLocalGen = localGen
		pairRPCGeneration.Add(1)
		appLog("Pairing: using the in-process visor API (%s)", reason)
		return pairRPC
	}

	const dialTimeout = 5 * time.Second
	conn, err := net.DialTimeout("tcp", pairRPCAddr, dialTimeout)
	if err != nil {
		appLog("Pairing: visor RPC redial %s failed (%s): %v", pairRPCAddr, reason, err)
		return nil
	}
	log := logging.MustGetLogger(fmt.Sprintf("skychat-pair-rpc://%s", pairRPCAddr))
	pairRPC = visorapi.NewRPCClient(log, conn, visorapi.RPCPrefix, 30*time.Second)
	pairRPCGeneration.Add(1)
	appLog("Pairing: connected to visor RPC at %s (%s)", pairRPCAddr, reason)
	return pairRPC
}

// isRPCShutdown reports whether the RPC conn is closed for good, as rpc.ErrShutdown or the
// string forms rpcClient.Call returns.
func isRPCShutdown(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, rpc.ErrShutdown) {
		return true
	}
	// rpcClient.Call closes the conn on deadline, so later errors need a redial.
	s := err.Error()
	switch {
	case strings.Contains(s, "connection is shut down"):
		return true
	case strings.Contains(s, "use of closed network connection"):
		return true
	case errors.Is(err, context.DeadlineExceeded):
		// Treat as shutdown: rpcClient.Call has already closed the
		// conn for us, so the next call would shutdown-error anyway.
		return true
	}
	return false
}

// pairRPCCall runs fn, redialing once and retrying if the client is dead. op is only for logs,
// and errPairRPCUnavailable means there is no client.
func pairRPCCall(op string, fn func(visorapi.API) error) error {
	return pairRPCDo(op, pairRPCGet, connectPairRPCLocked, fn)
}

// pairRPCDo is the retry loop with injectable get and redial for tests. Production code uses
// pairRPCCall.
func pairRPCDo(op string,
	get func() visorapi.API,
	redial func(reason string) visorapi.API,
	fn func(visorapi.API) error) error {
	cli := get()
	if cli == nil {
		return errPairRPCUnavailable
	}
	err := fn(cli)
	if err == nil || !isRPCShutdown(err) {
		return err
	}
	appLog("Pairing: %s hit RPC shutdown (%v) — reconnecting", op, err)
	cli = redial("retry-after-shutdown:" + op)
	if cli == nil {
		return errPairRPCUnavailable
	}
	if errors.Is(err, context.DeadlineExceeded) && pairRPCOnce[op] {
		return err
	}
	return fn(cli)
}

// pairRPCOnce holds the calls not repeated after a timeout, since the visor
// may still be carrying out the first one.
var pairRPCOnce = map[string]bool{
	"GroupSend": true, "GroupCreate": true, "GroupJoin": true, "GroupInvite": true,
	"GroupRotateKey": true, "PairSend": true, "VoiceDial": true,
}

// startPairRPCWatchdog probes the RPC client with Health() and redials a shut-down conn. It is
// a no-op when pairing is off.
func startPairRPCWatchdog(parent context.Context) {
	if !pairEnable {
		return
	}
	ctx, cancel := context.WithCancel(parent) //nolint:gosec
	pairRPCWatchdogCancel = cancel

	go func() {
		// Shorter than typical idle timeouts, so a stale conn is found before the user notices.
		const probeInterval = 60 * time.Second
		ticker := time.NewTicker(probeInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			cli := pairRPCGet()
			if cli == nil {
				// Try to come up from cold — the original dial may
				// have failed during startup and never been retried.
				connectPairRPCLocked("watchdog:cold-start")
				continue
			}
			if _, err := cli.Health(); err != nil && isRPCShutdown(err) {
				connectPairRPCLocked("watchdog:shutdown-detected")
			}
		}
	}()
}

// stopPairRPCWatchdog cancels the watchdog goroutine. Idempotent.
func stopPairRPCWatchdog() {
	if pairRPCWatchdogCancel != nil {
		pairRPCWatchdogCancel()
		pairRPCWatchdogCancel = nil
	}
}
