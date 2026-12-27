// Package appevent pkg/app/appevent/broadcaster.go c2-vis-appsvc
package appevent

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/logging"
)

// Broadcaster combines multiple RPCClients (which connects to the RPCGateway of the apps).
// It is responsible for broadcasting events to apps (if the app is subscribed to the event type).
type Broadcaster struct {
	timeout time.Duration

	log     logging.FieldLogger
	clients map[RPCClient]int // the events in a row each client did not answer in time
	closed  bool
	mx      sync.Mutex
}

// NewBroadcaster instantiates a Broadcaster.
func NewBroadcaster(log logging.FieldLogger, timeout time.Duration) *Broadcaster {
	if log == nil {
		log = logging.MustGetLogger("event_broadcaster")
	}
	return &Broadcaster{
		timeout: timeout,
		log:     log,
		clients: make(map[RPCClient]int),
		closed:  false,
	}
}

// AddClient adds a RPCClient.
func (mc *Broadcaster) AddClient(c RPCClient) {
	mc.mx.Lock()
	if !mc.closed {
		mc.clients[c] = 0
	}
	mc.mx.Unlock()
}

// eventsMissedMax is how many events in a row a client may leave unanswered before it is
// dropped. A single slow answer must not cost an app all later events.
const eventsMissedMax = 10

// Broadcast sends an event to all clients that subscribed to its type, and waits for them.
func (mc *Broadcaster) Broadcast(ctx context.Context, e *Event) error {
	if mc.timeout != 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, mc.timeout)
		defer cancel()
	}

	mc.mx.Lock()
	if mc.closed {
		mc.mx.Unlock()
		return ErrSubscriptionsClosed
	}
	clients := slices.Collect(maps.Keys(mc.clients))
	mc.mx.Unlock()

	// Not under the lock, so that one slow app does not hold up the events of the others.
	var wg sync.WaitGroup
	for _, client := range clients {
		if client.Hello().AllowsEventType(e.Type) {
			wg.Go(func() { mc.clientNotified(client, client.Notify(ctx, e)) })
		}
	}
	wg.Wait()
	return nil
}

// clientNotified drops a client whose connection ended or that stopped answering.
func (mc *Broadcaster) clientNotified(client RPCClient, err error) {
	mc.mx.Lock()
	defer mc.mx.Unlock()

	missed, ok := mc.clients[client]
	if !ok {
		return
	}
	if err == nil {
		mc.clients[client] = 0
		return
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		if missed++; missed < eventsMissedMax {
			mc.clients[client] = missed
			return
		}
	}

	delete(mc.clients, client)
	closeErr := client.Close()
	if err.Error() != "connection is shut down" {
		mc.log.
			WithError(err).
			WithField("close_error", closeErr).
			WithField("hello", client.Hello().String()).
			Warn("Events RPC client closed due to error.")
	}
}

// Close implements io.Closer
func (mc *Broadcaster) Close() error {
	mc.mx.Lock()
	defer mc.mx.Unlock()

	if mc.closed {
		return ErrSubscriptionsClosed
	}
	mc.closed = true

	clear(mc.clients)
	return nil
}
