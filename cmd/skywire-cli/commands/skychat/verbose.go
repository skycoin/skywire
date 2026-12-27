// Package cliskychat cmd/skywire-cli/commands/skychat/verbose.go c4-vis-cli
//
// A minimal copy of the chat-app's /status counters, used by `send --verbose` to show
// which layer absorbed a failure. Importing the chat-app would pull in its dependencies.
package cliskychat

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// statusCounters mirrors part of the chat-app's /status JSON. A counter that the app
// does not emit decodes as zero.
type statusCounters struct {
	InboundMsgCount       uint64 `json:"inbound_msg_count"`
	InboundDropCount      uint64 `json:"inbound_drop_count"`
	OutboundMsgCount      uint64 `json:"outbound_msg_count"`
	OutboundFailCount     uint64 `json:"outbound_fail_count"`
	OutboundRetryCount    uint64 `json:"outbound_retry_count"`
	OutboundFallbackCount uint64 `json:"outbound_fallback_count"`
	SSEDropCount          uint64 `json:"sse_drop_count"`
	SSESubscribers        int    `json:"sse_subscribers"`
	ActivePeerConns       int    `json:"active_peer_conns"`
}

// summary renders the counters as one line for the verbose log.
func (c *statusCounters) summary() string {
	return fmt.Sprintf("outbound={msg=%d fail=%d retry=%d fallback=%d} inbound={msg=%d drop=%d} sse={subs=%d drop=%d} peers=%d",
		c.OutboundMsgCount, c.OutboundFailCount, c.OutboundRetryCount, c.OutboundFallbackCount,
		c.InboundMsgCount, c.InboundDropCount,
		c.SSESubscribers, c.SSEDropCount,
		c.ActivePeerConns,
	)
}

// delta renders only the non-zero changes since prev.
func (c *statusCounters) delta(prev *statusCounters) string {
	if prev == nil {
		return "<no baseline>"
	}
	parts := []string{}
	add := func(name string, cur, was uint64) {
		if cur != was {
			parts = append(parts, fmt.Sprintf("%s=+%d", name, cur-was))
		}
	}
	addI := func(name string, cur, was int) {
		if cur != was {
			parts = append(parts, fmt.Sprintf("%s=%+d", name, cur-was))
		}
	}
	add("outbound_msg", c.OutboundMsgCount, prev.OutboundMsgCount)
	add("outbound_fail", c.OutboundFailCount, prev.OutboundFailCount)
	add("outbound_retry", c.OutboundRetryCount, prev.OutboundRetryCount)
	add("outbound_fallback", c.OutboundFallbackCount, prev.OutboundFallbackCount)
	add("inbound_msg", c.InboundMsgCount, prev.InboundMsgCount)
	add("inbound_drop", c.InboundDropCount, prev.InboundDropCount)
	add("sse_drop", c.SSEDropCount, prev.SSEDropCount)
	addI("sse_subs", c.SSESubscribers, prev.SSESubscribers)
	addI("active_peer_conns", c.ActivePeerConns, prev.ActivePeerConns)
	if len(parts) == 0 {
		return "<no change>"
	}
	out := parts[0]
	for _, p := range parts[1:] {
		out += " " + p
	}
	return out
}

// fetchStatusCounters GETs /status with a 2s timeout, so it does not dominate the send
// command's timing.
func fetchStatusCounters(addr string) (*statusCounters, error) {
	url := fmt.Sprintf("http://%s/status", addr)
	hc := &http.Client{Transport: chatTransport, Timeout: 2 * time.Second}
	resp, err := hc.Get(url) //nolint:gosec
	if err != nil {
		return nil, fmt.Errorf("status fetch: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body) //nolint:errcheck
		return nil, fmt.Errorf("status returned %d: %s", resp.StatusCode, string(body))
	}
	var c statusCounters
	if err := json.NewDecoder(resp.Body).Decode(&c); err != nil {
		return nil, fmt.Errorf("decode status: %w", err)
	}
	return &c, nil
}
