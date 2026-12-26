// Package router pkg/router/map.go c2-net-routing
package router

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/transport/network"
)

// MakeMapTimeout is MakeMap's hard deadline, so unreachable visors cannot pile up goroutines
// in the setup node.
const MakeMapTimeout = 60 * time.Second

// dialHopAttempts bounds dial tries per hop, since dmsg-202 during reservation is usually
// transient. The MakeMapTimeout ctx also bounds it.
const dialHopAttempts = 3

// isRetryableDialErr reports whether a hop dial failed with a transient dmsg
// bridge error (dmsg 202) that is worth re-dialing.
func isRetryableDialErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, dmsg.ErrCannotConnectToDelegated) {
		return true
	}
	// The sentinel can be lost when the error is reconstructed from a wire code
	// or wrapped as a plain string; fall back to the message.
	return strings.Contains(err.Error(), "cannot connect to delegated server")
}

// dialHopWithRetry retries a hop on transient dmsg-202 with linear backoff, stopping on
// other errors or canceled ctx.
func dialHopWithRetry(ctx context.Context, pk cipher.PubKey, dial func(context.Context, cipher.PubKey) (*Client, error)) (*Client, error) {
	var (
		client *Client
		err    error
	)
	for attempt := range dialHopAttempts {
		if attempt > 0 {
			select {
			case <-time.After(time.Duration(attempt) * time.Second):
			case <-ctx.Done():
				return nil, err
			}
		}
		if client, err = dial(ctx, pk); err == nil {
			return client, nil
		}
		if !isRetryableDialErr(err) || ctx.Err() != nil {
			return nil, err
		}
	}
	return nil, err
}

// Map is a map of router RPC clients associated with the router's visor PK.
type Map map[cipher.PubKey]*Client

type dialResult struct {
	client *Client
	err    error
}

// MakeMap dials all visors concurrently into a Map keyed by public key, bounded by
// MakeMapTimeout.
func MakeMap(ctx context.Context, dialer network.Dialer, pks []cipher.PubKey) (Map, error) {
	if len(pks) == 0 {
		return make(Map), nil
	}

	// Apply MakeMapTimeout unless the parent context already has a shorter deadline.
	ctx, cancel := context.WithTimeout(ctx, MakeMapTimeout)
	defer cancel()

	// Buffered, so goroutines finishing after cancellation do not leak.
	results := make(chan dialResult, len(pks))

	for _, pk := range pks {
		go func(pk cipher.PubKey) {
			client, err := dialHopWithRetry(ctx, pk, func(c context.Context, pk cipher.PubKey) (*Client, error) {
				return NewClient(c, dialer, pk)
			})
			results <- dialResult{client: client, err: err}
		}(pk)
	}

	rcM := make(Map, len(pks))
	var firstErr error
	received := 0
	for received < len(pks) {
		select {
		case res := <-results:
			received++
			if res.err != nil {
				if firstErr == nil {
					firstErr = res.err
				}
				cancel() // cancel remaining dials on first error
				continue
			}
			if isDone(ctx) {
				// Context was canceled (by error or timeout); close late arrivals.
				if res.client != nil {
					res.client.Close() //nolint:errcheck,gosec
				}
				continue
			}
			rcM[res.client.rPK] = res.client

		case <-ctx.Done():
			// Timeout or cancellation: drain remaining results to close any late clients.
			if firstErr == nil {
				firstErr = ctx.Err()
			}
			// Close what we have and return.
			if closeErrs := rcM.CloseAll(); len(closeErrs) > 0 {
				log.WithError(closeErrs[0]).WithField("count", len(closeErrs)).Warn("MakeMap: errors closing clients after timeout")
			}
			// Drain and close late clients in the background.
			remaining := len(pks) - received
			go drainResults(results, remaining)
			return rcM, firstErr
		}
	}

	if firstErr != nil {
		if closeErrs := rcM.CloseAll(); len(closeErrs) > 0 {
			log.WithError(closeErrs[0]).WithField("count", len(closeErrs)).Warn("MakeMap: errors closing clients after dial failure")
		}
	}
	return rcM, firstErr
}

// drainResults closes any clients dialed after MakeMap has returned early.
func drainResults(results <-chan dialResult, remaining int) {
	for range remaining {
		res := <-results
		if res.client != nil {
			res.client.Close() //nolint:errcheck,gosec
		}
	}
}

// Client returns a router client of given public key.
func (cm Map) Client(rPK cipher.PubKey) *Client {
	return cm[rPK]
}

// CloseAll closes all contained router clients.
func (cm Map) CloseAll() (errs []error) {
	for k, c := range cm {
		if err := c.Close(); err != nil {
			errs = append(errs, err)
		}
		delete(cm, k)
	}
	return errs
}

// MakePooledMap is MakeMap using a ClientPool. Return good clients with ReturnToPool and
// broken ones with DiscardFromPool.
func MakePooledMap(ctx context.Context, pool *ClientPool, pks []cipher.PubKey) (Map, error) {
	if len(pks) == 0 {
		return make(Map), nil
	}

	ctx, cancel := context.WithTimeout(ctx, MakeMapTimeout)
	defer cancel()

	results := make(chan dialResult, len(pks))

	for _, pk := range pks {
		go func(pk cipher.PubKey) {
			client, err := dialHopWithRetry(ctx, pk, func(c context.Context, pk cipher.PubKey) (*Client, error) {
				return pool.Get(c, pk)
			})
			results <- dialResult{client: client, err: err}
		}(pk)
	}

	rcM := make(Map, len(pks))
	var firstErr error
	received := 0
	for received < len(pks) {
		select {
		case res := <-results:
			received++
			if res.err != nil {
				if firstErr == nil {
					firstErr = res.err
				}
				cancel()
				continue
			}
			if isDone(ctx) {
				if res.client != nil {
					pool.Discard(res.client)
				}
				continue
			}
			rcM[res.client.rPK] = res.client

		case <-ctx.Done():
			if firstErr == nil {
				firstErr = ctx.Err()
			}
			// Discard what we have — don't return broken clients to pool.
			for _, c := range rcM {
				pool.Discard(c)
			}
			remaining := len(pks) - received
			go func() {
				for range remaining {
					res := <-results
					if res.client != nil {
						pool.Discard(res.client)
					}
				}
			}()
			return make(Map), firstErr
		}
	}

	if firstErr != nil {
		for _, c := range rcM {
			pool.Discard(c)
		}
		return make(Map), firstErr
	}
	return rcM, nil
}

// ReturnToPool returns all clients in the Map to the given pool for reuse.
func (cm Map) ReturnToPool(pool *ClientPool) {
	for k, c := range cm {
		pool.Put(c)
		delete(cm, k)
	}
}

// DiscardFromPool closes all clients without pooling them.
func (cm Map) DiscardFromPool(pool *ClientPool) {
	for k, c := range cm {
		pool.Discard(c)
		delete(cm, k)
	}
}

func isDone(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return true
	default:
		return false
	}
}
