// Package visor pkg/visor/notifyhub.go c3-vis-core
// The visor's notification hub delivers each event once, to the first of a capable UI, host
// app subscribers, the OS notifier, else drops it. Suppression is never cached.
package visor

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/0magnet/osnotify"

	"github.com/skycoin/skywire/pkg/app/appserver"
	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/skyenv"
)

// notifyCapableTTL is how long a UI's heartbeat keeps the lease fresh. It matches skychat's
// (cmd/apps/skychat/commands/osnotify.go).
const notifyCapableTTL = 45 * time.Second

// notifySubCapacity is the default subscriber buffer. A consumer past it has stopped reading.
const notifySubCapacity = 64

// NotifyHub fans user-facing notifications out to whichever sink can reach the
// user. Safe for concurrent use; every method is non-blocking.
type NotifyHub struct {
	mu   sync.RWMutex
	subs map[*notifySub]struct{}

	// leaseMu guards the attached-UI capability lease. Separate from mu so a
	// heartbeat can never contend with a fan-out.
	leaseMu sync.Mutex
	leaseAt time.Time

	// The OS availability probe is inline and the send is spawned. Both are injected for tests.
	osAvailable func() bool
	osSend      func(n appserver.NotifyReq)

	// log records which tier took each notification, since every outcome is otherwise silent.
	// Nil is valid.
	log logging.FieldLogger
}

type notifySub struct {
	// Keep first and atomic.Uint64. TinyGo on 386 does not align it elsewhere, and atomics panic.
	dropped atomic.Uint64
	closed  atomic.Bool
	ch      chan appserver.NotifyReq
}

// Fails the build if dropped is not 8-byte aligned, which would panic on 32-bit targets.
const _ = uint(0 - unsafe.Offsetof(notifySub{}.dropped)%8)

// NewNotifyHub constructs an empty hub with the host-OS sink wired up. log may
// be nil; it only carries the per-publish trace.
func NewNotifyHub(log logging.FieldLogger) *NotifyHub {
	h := &NotifyHub{
		subs:        make(map[*notifySub]struct{}),
		osAvailable: osnotify.Available,
		log:         log,
	}
	h.osSend = h.sendToOS
	return h
}

// trace logs the routing decision. Never log the body or title, which can carry peer text.
func (h *NotifyHub) trace(app, outcome string) {
	if h == nil || h.log == nil {
		return
	}
	h.log.WithField("app", app).WithField("sink", outcome).Debug("notification routed")
}

// Publish sends n to the first tier that can deliver it. It must never block, since it runs
// on the app's only RPC serve goroutine.
func (h *NotifyHub) Publish(n appserver.NotifyReq) {
	// (a) A UI that can surface this itself owns the notification — staying
	// quiet here is what stops an event appearing twice.
	if h.uiCapable() {
		h.trace(n.App, "attached-ui")
		return
	}

	// Host app subscribers. A consumer that stops reading loses events and never blocks us.
	if h.fanout(n) {
		h.trace(n.App, "subscriber")
		return
	}

	// The host OS notifier runs a subprocess, so the send gets its own goroutine.
	if h.osAvailable != nil && h.osSend != nil && h.osAvailable() {
		h.trace(n.App, "host-os")
		go h.osSend(n)
		return
	}

	// Headless, so dropping is expected. It is still traced.
	h.trace(n.App, "dropped-headless")
}

// fanout delivers n to all subscribers and reports whether any existed. With none, the next
// tier is tried.
func (h *NotifyHub) fanout(n appserver.NotifyReq) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()

	for sub := range h.subs {
		select {
		case sub.ch <- n:
		default:
			sub.dropped.Add(1)
		}
	}
	return len(h.subs) > 0
}

// Subscribe returns a channel and a cancel that returns the drop count. Cancel is idempotent
// and must be called, or the leaked subscriber keeps suppressing the OS sink.
func (h *NotifyHub) Subscribe(capacity int) (<-chan appserver.NotifyReq, func() uint64) {
	if capacity <= 0 {
		capacity = notifySubCapacity
	}
	sub := &notifySub{ch: make(chan appserver.NotifyReq, capacity)}

	h.mu.Lock()
	h.subs[sub] = struct{}{}
	h.mu.Unlock()

	cancel := func() uint64 {
		if !sub.closed.CompareAndSwap(false, true) {
			return sub.dropped.Load()
		}
		// The write lock waits out in-flight fanouts, which would else send on a closed channel.
		h.mu.Lock()
		delete(h.subs, sub)
		h.mu.Unlock()
		close(sub.ch)
		return sub.dropped.Load()
	}
	return sub.ch, cancel
}

// SubscriberCount reports how many host apps are currently subscribed.
func (h *NotifyHub) SubscriberCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()

	return len(h.subs)
}

// MarkUICapable sets or clears the UI lease, unused so far. Capable means the UI will really
// show events, so a backgrounded UI must stop heartbeating.
func (h *NotifyHub) MarkUICapable(capable bool) {
	h.leaseMu.Lock()
	defer h.leaseMu.Unlock()

	if capable {
		h.leaseAt = time.Now()
		return
	}
	h.leaseAt = time.Time{}
}

// uiCapable reports whether the capability lease is currently fresh.
func (h *NotifyHub) uiCapable() bool {
	h.leaseMu.Lock()
	defer h.leaseMu.Unlock()

	return !h.leaseAt.IsZero() && time.Since(h.leaseAt) < notifyCapableTTL
}

// sendToOS posts n to the OS notifier. Failures are only logged at Debug, and Tag is dropped
// since osnotify has no equivalent.
func (h *NotifyHub) sendToOS(n appserver.NotifyReq) {
	err := osnotify.Notify(osnotify.Notification{
		Title: n.Title,
		Body:  n.Body,
		// Keeps the display name stable, such as "Skychat". The hv notify bridge uses it too.
		AppName: skyenv.AppDisplayName(n.App),
	})
	if err != nil && !errors.Is(err, osnotify.ErrUnavailable) && h != nil && h.log != nil {
		// No body/title: the notifier's error text is ours, the payload is not.
		h.log.WithError(err).WithField("app", n.App).Debug("host-OS notification failed")
	}
}

// NotifyHub exposes the visor's notification hub. Nil-safe: a bare &Visor{}
// (test fixtures) has no hub.
func (v *Visor) NotifyHub() *NotifyHub {
	if v == nil {
		return nil
	}
	return v.notifyHub
}

// NotifyAppVisor is the App name on the visor's own notifications. Sinks such as Android key
// presentation off it, so it is part of the contract.
const NotifyAppVisor = "visor"

// Notify raises the visor's own notification without blocking. A newer one with the same tag
// replaces the old, and an empty tag stacks. It is nil-safe.
func (v *Visor) Notify(title, body, tag string) {
	if v == nil || v.notifyHub == nil {
		return
	}
	v.notifyHub.Publish(appserver.NotifyReq{
		App:   NotifyAppVisor,
		Title: title,
		Body:  body,
		Tag:   tag,
	})
}

// SubscribeNotifications subscribes to the visor's hub. It returns a nil channel with no hub.
func (v *Visor) SubscribeNotifications(capacity int) (<-chan appserver.NotifyReq, func() uint64) {
	if v == nil || v.notifyHub == nil {
		return nil, func() uint64 { return 0 }
	}
	return v.notifyHub.Subscribe(capacity)
}
