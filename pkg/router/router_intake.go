// Package router pkg/router/router_intake.go c2-net-routing
//
// Intake diagnostics for `visor state`, so stalled or misdelivered paths show up.
package router

import (
	"maps"
	"sync"

	"github.com/google/uuid"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/routing"
)

// IntakeStats is the router's inbound-path view.
type IntakeStats struct {
	// UnknownPacketTypes counts ErrUnknownPacketType drops by type. Non-zero means an unrouted
	// type or a lost route-ID-0 handler (#4725).
	UnknownPacketTypes map[string]int64 `json:"unknown_packet_types,omitempty"`
	// ControlPlaneToRouter counts route-ID-0 control packets that reached
	// the router instead of being intercepted on the transport, by type.
	ControlPlaneToRouter map[string]int64 `json:"control_plane_to_router,omitempty"`
	// StaleRouteDrops counts frames for rules that no longer exist (normal
	// during teardown; a climbing count on an idle visor is not).
	StaleRouteDrops int64 `json:"stale_route_drops"`
	// StaleSetupDrops counts queued route setups dropped because their
	// initiator had stopped waiting. AcceptQueue is how many are queued now.
	StaleSetupDrops uint64 `json:"stale_setup_drops"`
	AcceptQueue     int    `json:"accept_queue"`
	// RouteGroupQueues is each group's app and intake queues. A full app queue backs into
	// intake, where drops show a stuck app.
	RouteGroupQueues []RouteGroupQueue `json:"route_group_queues,omitempty"`
	// ForwardQueues is the transit write side per next-hop transport. Drops name a peer that
	// stopped draining (router_forward.go).
	ForwardQueues []ForwardQueue `json:"forward_queues,omitempty"`
}

// RouteGroupQueue is one route group's inbound queue depths.
type RouteGroupQueue struct {
	Desc     string `json:"desc"`
	App      string `json:"app,omitempty"`
	Queue    int    `json:"queue"`
	Capacity int    `json:"capacity"`
	// IntakeQueue and IntakeCapacity are the group's intake queue (RouteGroup.inCh).
	// IntakeDrops counts drops when full.
	IntakeQueue    int    `json:"intake_queue"`
	IntakeCapacity int    `json:"intake_capacity"`
	IntakeDrops    uint64 `json:"intake_drops"`
}

type intakeCounters struct {
	mx      sync.Mutex
	unknown map[string]int64
	control map[string]int64
	stale   int64
}

func (c *intakeCounters) noteUnknown(t routing.PacketType) {
	c.mx.Lock()
	if c.unknown == nil {
		c.unknown = make(map[string]int64)
	}
	c.unknown[t.String()]++
	c.mx.Unlock()
}

func (c *intakeCounters) noteControl(t routing.PacketType) {
	c.mx.Lock()
	if c.control == nil {
		c.control = make(map[string]int64)
	}
	c.control[t.String()]++
	c.mx.Unlock()
}

func (c *intakeCounters) noteStale() {
	c.mx.Lock()
	c.stale++
	c.mx.Unlock()
}

func (c *intakeCounters) snapshot() (unknown, control map[string]int64, stale int64) {
	c.mx.Lock()
	defer c.mx.Unlock()
	unknown = make(map[string]int64, len(c.unknown))
	maps.Copy(unknown, c.unknown)
	control = make(map[string]int64, len(c.control))
	maps.Copy(control, c.control)
	return unknown, control, c.stale
}

// IntakeStats snapshots inbound counters and queue depths. The visor reaches it by type
// assertion, leaving Router unchanged.
func (r *router) IntakeStats() IntakeStats {
	unknown, control, stale := r.intake.snapshot()
	out := IntakeStats{StaleRouteDrops: stale, StaleSetupDrops: r.acceptStale.Load(), AcceptQueue: len(r.accept)}
	out.ForwardQueues = r.forward.snapshot()
	if len(unknown) > 0 {
		out.UnknownPacketTypes = unknown
	}
	if len(control) > 0 {
		out.ControlPlaneToRouter = control
	}
	r.mx.Lock()
	rgs := make([]*RouteGroup, 0, len(r.rgsNs)+len(r.rgsRaw))
	for _, nrg := range r.rgsNs {
		if nrg != nil && nrg.rg != nil {
			rgs = append(rgs, nrg.rg)
		}
	}
	for _, rg := range r.rgsRaw {
		if rg != nil {
			rgs = append(rgs, rg)
		}
	}
	r.mx.Unlock()
	for _, rg := range rgs {
		q, c := rg.readQueue()
		iq, ic, drops := rg.intakeQueue()
		out.RouteGroupQueues = append(out.RouteGroupQueues, RouteGroupQueue{
			Desc:           rg.desc.String(),
			App:            rg.AppName(),
			Queue:          q,
			Capacity:       c,
			IntakeQueue:    iq,
			IntakeCapacity: ic,
			IntakeDrops:    drops,
		})
	}
	return out
}

// readQueue is the depth and capacity of the group's inbound app queue.
func (rg *RouteGroup) readQueue() (int, int) {
	return len(rg.readCh), cap(rg.readCh)
}

// ForwardQueue is one next-hop transport's transit queue and drops. Climbing drops mean a
// stuck transit peer.
type ForwardQueue struct {
	TpID     uuid.UUID     `json:"tp_id"`
	TpType   string        `json:"tp_type,omitempty"`
	Remote   cipher.PubKey `json:"remote_pk,omitempty"`
	Queue    int           `json:"queue"`
	Capacity int           `json:"capacity"`
	// QueuedBytes is what the frames waiting in it currently hold, against
	// forward.queue_bytes when that bound is set.
	QueuedBytes int64  `json:"queued_bytes"`
	Sent        uint64 `json:"sent"`
	// The named drop reasons, one counter each.
	DropsQueueFull    uint64 `json:"forward_drop_queue_full"`
	DropsWriteTimeout uint64 `json:"forward_drop_write_timeout"`
	DropsWriteError   uint64 `json:"forward_drop_write_error"`
}
