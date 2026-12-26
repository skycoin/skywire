// Package visorcore pkg/visor/visorcore/autoconnect.go c3-vis-core
package visorcore

import (
	"context"
	"crypto/rand"
	"errors"
	"math/big"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/transport"
	tptypes "github.com/skycoin/skywire/pkg/transport/types"
)

// Connector is the "connect to visors" primitive shared by native and wasm visors,
// parameterized by transport type. Sourcing and the loop stay in the shell.
type Connector struct {
	Tm    *transport.Manager
	DmsgC *dmsg.Client // for reachability probes
	Log   *logging.Logger

	// failed remembers (target, type) pairs whose last dial failed and when
	// they may be tried again — see autoconnect_backoff.go.
	failedMu sync.Mutex
	failed   map[dialKey]dialFailure
}

// ConnectPhaseResult tracks the outcome of a connection phase.
type ConnectPhaseResult struct {
	Connected []cipher.PubKey
	Count     int
}

// ConnectToVisors dials the PKs with the given type, skipping self, existing, same-LAN and
// non-SUDPH ones. It returns the attempted PKs and the new count.
func (c *Connector) ConnectToVisors(
	ctx context.Context,
	selfPK cipher.PubKey,
	targets []cipher.PubKey,
	tpType tptypes.Type,
	existingByPK map[cipher.PubKey]map[tptypes.Type]bool,
	sudphCapable map[cipher.PubKey]struct{},
	maxCount int,
	currentCount int,
	trackAll bool, // if true, add to result even on failure (for phase 1 → phase 2 handoff)
) (result ConnectPhaseResult, err error) {
	// Dial concurrently, so one dead peer does not stall the phase. mu guards results, and
	// maxCount may be overshot by up to dialConcurrency-1.
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	sem := make(chan struct{}, dialConcurrency)

	// A budgeted phase spends its slots on distinct machines, or one host going down drops most
	// of a browser visor's relays. hosts starts with those reached.
	var hosts map[string]bool
	sameHostExtra := 0
	if maxCount > 0 {
		hosts = c.automaticTransportHosts()
	}

	for _, pk := range ShufflePubKeys(targets) {
		select {
		case <-ctx.Done():
			wg.Wait()
			return result, context.Canceled
		default:
		}

		mu.Lock()
		// maxCount <= 0 means unlimited: the direct carriers (stcpr, sudph) are no
		// longer budget-limited, so a phase can enumerate every target.
		reached := maxCount > 0 && currentCount+result.Count >= maxCount
		mu.Unlock()
		if reached {
			break
		}

		if pk == selfPK {
			continue
		}
		// A target whose last dial failed waits out its backoff (autoconnect_backoff.go).
		if c.inBackoff(pk, tpType, time.Now()) {
			if trackAll {
				mu.Lock()
				result.Connected = append(result.Connected, pk)
				mu.Unlock()
			}
			continue
		}

		// Skip if we already have this transport type to this visor
		if existingByPK[pk][tpType] {
			if trackAll {
				mu.Lock()
				result.Connected = append(result.Connected, pk)
				mu.Unlock()
			}
			continue
		}

		// For SUDPH: skip visors not registered in address resolver
		if tpType == tptypes.SUDPH && sudphCapable != nil {
			if _, ok := sudphCapable[pk]; !ok {
				if trackAll {
					mu.Lock()
					result.Connected = append(result.Connected, pk)
					mu.Unlock()
				}
				continue
			}
		}

		wg.Add(1)
		sem <- struct{}{}
		go func(pk cipher.PubKey) {
			defer wg.Done()
			defer func() { <-sem }()
			// Recover per-dial so one bad AR reply / dial panic can't take down
			// the whole autoconnect loop.
			defer func() {
				if r := recover(); r != nil {
					c.Log.WithField("pk", pk).Errorf("autoconnect dial recovered panic: %v", r)
				}
			}()

			logger := c.Log.WithField("pk", pk).WithField("type", string(tpType))

			logger.Debugln("Trying to add transport")

			if err := c.tryEstablishTransport(ctx, pk, tpType, logger); err != nil {
				if isContextError(err) {
					logger.WithError(err).Debugln("Transport creation canceled (shutdown)")
				} else {
					wait := c.noteFailure(pk, tpType, time.Now())
					logger.WithError(err).WithField("retry_in", wait).Warnln("Failed to add transport")
				}
				if trackAll {
					mu.Lock()
					result.Connected = append(result.Connected, pk)
					mu.Unlock()
				}
				return
			}

			// A transport to an already reached host is kept but uses no budget slot. sameHostExtra
			// limits these to maxCount, so at most 2*maxCount open.
			counts := true
			if hosts != nil {
				if tp, err := c.Tm.GetTransport(pk, tpType); err == nil && tp != nil {
					if h := tp.RemoteIP(); h != "" {
						mu.Lock()
						if hosts[h] && sameHostExtra < maxCount {
							sameHostExtra++
							counts = false
						}
						hosts[h] = true
						mu.Unlock()
						if !counts {
							logger.WithField("host", h).Debugln("Transport reaches a host we already reach; kept, but dialing on for another machine")
						}
					}
				}
			}

			mu.Lock()
			c.noteSuccess(pk, tpType)
			if counts {
				result.Count++
			}
			result.Connected = append(result.Connected, pk)
			mu.Unlock()
		}(pk)
	}

	wg.Wait()
	return result, nil
}

// ShufflePubKeys returns the given slice shuffled in place using crypto/rand.
func ShufflePubKeys(keys []cipher.PubKey) []cipher.PubKey {
	n := len(keys)
	for i := n - 1; i > 0; i-- {
		jBig, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			panic(err)
		}
		j := int(jBig.Int64())
		keys[i], keys[j] = keys[j], keys[i]
	}
	return keys
}

// perAttemptTransportTimeout bounds one dial. Without it a hung WebRTC negotiation blocks
// SaveTransport forever and wedges the whole autoconnect loop.
const perAttemptTransportTimeout = 30 * time.Second

// dialConcurrency bounds simultaneous dials within one ConnectToVisors phase.
const dialConcurrency = 8

// tryEstablishTransport attempts to establish a transport of the specified type to the given public key, and return error.
func (c *Connector) tryEstablishTransport(ctx context.Context, pk cipher.PubKey, netType tptypes.Type, logger *logging.Entry) error {
	ctx, cancel := context.WithTimeout(ctx, perAttemptTransportTimeout)
	defer cancel()

	if _, err := c.Tm.SaveTransport(ctx, pk, netType, transport.LabelAutomatic); err != nil {
		return err
	}

	logger.Debugln("Added transport to visor")
	return nil
}

// isContextError reports a context cancellation or deadline, including %w-wrapped ones.
func isContextError(err error) bool {
	return errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded)
}

// automaticTransportHosts is the set of hosts the automatic transports already
// reach (their remote IP, or the hostname a browser carrier dialed).
func (c *Connector) automaticTransportHosts() map[string]bool {
	hosts := make(map[string]bool)
	if c.Tm == nil {
		return hosts
	}
	for _, tp := range c.Tm.GetTransportsByLabel(transport.LabelAutomatic) {
		if h := tp.RemoteIP(); h != "" {
			hosts[h] = true
		}
	}
	return hosts
}
