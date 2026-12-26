// Package visorapi pkg/visor/visorapi/cxo.go c3-vis-core
package visorapi

import (
	"time"

	"github.com/skycoin/skywire/pkg/cxo/cxosub"
	"github.com/skycoin/skywire/pkg/cxo/treestore"
)

// TPDLeafPublisherState reports whether the transport manager holds the CXO tp-list
// publisher. Wired=false means HTTP re-registration instead, and Reason says why.
type TPDLeafPublisherState struct {
	Wired  bool   `json:"wired"`
	Reason string `json:"reason,omitempty"`
	// Announce is the state of dials that let TPD fetch this feed. A wired publisher whose
	// announces fail is invisible to TPD and the route finder.
	Announce *TPDAnnounceState `json:"announce,omitempty"`
}

// TPDAnnounceState counts the announces of the transport-list feed to TPD.
// A Secs* field is -1 when the event has not happened.
type TPDAnnounceState struct {
	To                string  `json:"to"`
	OK                int64   `json:"ok"`
	Failed            int64   `json:"failed"`
	SecsSinceOK       float64 `json:"secs_since_ok"`
	LastError         string  `json:"last_error,omitempty"`
	SecsSinceLastFail float64 `json:"secs_since_last_fail"`
}

// CXOFeedState pairs a feed's identity (name + dmsg port) with its live
// publish-health snapshot. Surfaced by StateSnapshot under .cxo.
type CXOFeedState struct {
	Name string `json:"name"`
	Port uint16 `json:"port,omitempty"`
	treestore.PublishState
	// CurrentLeaves is set only for the "stats" feed, counting telemetry rows in its up to 16
	// shards. All rows are live, so Dead is 0.
	CurrentLeaves *CurrentLeafStats `json:"current_leaves,omitempty"`
	// Allowlist is the PKs allowed to subscribe (nil = open to all). A service-consumed feed
	// must list the service's PK, or its subscribe is rejected and shows in Denied.
	Allowlist []string `json:"allowlist,omitempty"`
	// Denied lists rejected subscribers, newest first. An unknown PK there signals a gating
	// misconfiguration, such as TPD dialing with a different CXO node key.
	Denied []DeniedSubscriber `json:"denied,omitempty"`
	// Registrations names the services whose registrations ride this feed
	// (the system feed only, see docs/design/cxo-one-feed-per-visor.md).
	Registrations []string `json:"registrations,omitempty"`
}

// DeniedSubscriber is one rejected-subscriber record for CXOFeedState.
type DeniedSubscriber struct {
	PK     string    `json:"pk"`
	Count  int       `json:"count"`
	LastAt time.Time `json:"last_at"`
}

// CurrentLeafStats splits the telemetry rows by whether the transport is live. Dead is
// normally 0, since only live transports are packed.
type CurrentLeafStats struct {
	Total int `json:"total"`
	Live  int `json:"live"`
	Dead  int `json:"dead"`
}

// RegisterCXOFeedRequest is the input to RPC.RegisterCXOFeed.
type RegisterCXOFeedRequest struct {
	Name        string `json:"name"`
	DmsgPort    uint16 `json:"dmsg_port"`
	Description string `json:"description,omitempty"`
}

// Re-exported from cxosub because API methods return it.
type (
	// FeedStatus is one row of CXOSubscriptionManager.Status.
	FeedStatus = cxosub.FeedStatus
)
