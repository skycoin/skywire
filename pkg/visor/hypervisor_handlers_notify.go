// Package visor pkg/visor/hypervisor_handlers_notify.go c3-vis-core
// SSE stream of app notifications for host apps, live only with no replay. While anyone
// is subscribed the hub stops posting to the host OS.
package visor

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// notifyStreamCapacity is the per-subscriber buffer for the SSE stream.
// Notifications are sparse; a consumer this far behind has stopped reading.
const notifyStreamCapacity = 64

// notifyPingInterval keeps an idle stream alive and detects a vanished client, since with
// no write deadline a failed write is the only signal.
const notifyPingInterval = 20 * time.Second

// notifyWriteTimeout bounds one write, to unblock a handler whose peer stopped reading
// without closing.
const notifyWriteTimeout = 45 * time.Second

// notifyEvent is the SSE event wire shape. It is explicit so a Go field rename cannot
// change the contract with the Android client.
type notifyEvent struct {
	App   string `json:"app"`
	Title string `json:"title"`
	Body  string `json:"body"`
	Tag   string `json:"tag,omitempty"`
}

// getNotifyStream streams notifications published by this visor's apps as SSE.
func (hv *Hypervisor) getNotifyStream() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		if hv.visor == nil {
			http.Error(w, "notification hub unavailable", http.StatusServiceUnavailable)
			return
		}
		// Re-arm the write deadline per write, over the 10s WriteTimeout. Clearing it would let a
		// peer that stops reading hold its subscription and silence the host-OS sink.
		rc := http.NewResponseController(w)
		armDeadline := func() {
			if err := rc.SetWriteDeadline(time.Now().Add(notifyWriteTimeout)); err != nil {
				// Non-fatal: on a transport without deadline control the stream
				// still works, it just re-inherits the server WriteTimeout.
				hv.log(r).WithError(err).Debug("notify SSE: could not extend write deadline")
			}
		}
		armDeadline()

		ch, cancel := hv.visor.SubscribeNotifications(notifyStreamCapacity)
		if ch == nil {
			http.Error(w, "notification hub unavailable", http.StatusServiceUnavailable)
			return
		}
		// Unconditional: leaking a subscriber would suppress the host-OS sink
		// forever, silently muting the desktop.
		defer cancel()

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Connection", "keep-alive")
		// Defeat proxy buffering, which would hold events until the buffer
		// fills — indistinguishable from "nothing happened" on a sparse feed.
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()

		ping := time.NewTicker(notifyPingInterval)
		defer ping.Stop()

		for {
			select {
			case <-r.Context().Done():
				return
			case <-ping.C:
				armDeadline()
				if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
					return // client gone
				}
				flusher.Flush()
			case n, open := <-ch:
				if !open {
					return
				}
				b, err := json.Marshal(notifyEvent{
					App:   n.App,
					Title: n.Title,
					Body:  n.Body,
					Tag:   n.Tag,
				})
				if err != nil {
					continue
				}
				armDeadline()
				if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
					return // client gone
				}
				flusher.Flush()
			}
		}
	}
}
