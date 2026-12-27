// Package commands cmd/apps/skychat/commands/sendack.go c4-app-chat
//
// Clamp for /message's wait_ms. The chat-ack envelope and waiters live in pkg/skychat/dm.
package commands

import "time"

// chatAckTimeoutFloor and chatAckTimeoutCeiling clamp wait_ms, against zero waits and long
// held requests.
const (
	chatAckTimeoutFloor   = 100 * time.Millisecond
	chatAckTimeoutCeiling = 60 * time.Second
)

// clampAckWait normalizes a caller-supplied wait_ms into the allowed range.
// Zero / negative / unset → floor; over-ceiling → ceiling.
func clampAckWait(d time.Duration) time.Duration {
	if d < chatAckTimeoutFloor {
		return chatAckTimeoutFloor
	}
	if d > chatAckTimeoutCeiling {
		return chatAckTimeoutCeiling
	}
	return d
}
