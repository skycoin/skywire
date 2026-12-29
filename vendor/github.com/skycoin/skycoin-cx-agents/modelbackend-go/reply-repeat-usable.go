package modelbackend

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// StatusOverloaded is the HTTP status of an overloaded Anthropic server.
const StatusOverloaded = 529

// statusesTemporary are the statuses after which the same request may work.
var statusesTemporary = []int{
	http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway,
	http.StatusServiceUnavailable, http.StatusGatewayTimeout, StatusOverloaded,
}

// replyToolCallsMost is the most tool calls cx-agent takes from one reply.
const replyToolCallsMost = 16

// ProviderReplyUsable reports whether an agent can use an Anthropic reply. An agent
// sends the request of an unusable reply again, so no store answers with one.
func ProviderReplyUsable(status int, reply []byte) bool {
	if status != http.StatusOK {
		return !slices.Contains(statusesTemporary, status)
	}
	var decoded struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(reply, &decoded) != nil {
		return false
	}
	textFound, toolCallCount := false, 0
	for _, block := range decoded.Content {
		textFound = textFound || block.Type == "text" && block.Text != ""
		if block.Type == "tool_use" {
			toolCallCount++
		}
	}
	return toolCallCount <= replyToolCallsMost && (textFound || toolCallCount > 0)
}

// retryAfterSecondsMost keeps the seconds within nine digits.
const retryAfterSecondsMost = 999999999

// RetryAfterSecondsTextRead returns a Retry-After header, seconds or an HTTP date
// (RFC 9110 section 10.2.3), as whole seconds from now, empty without a valid one.
func RetryAfterSecondsTextRead(header string, now time.Time) string {
	header = strings.TrimSpace(header)
	if seconds, err := strconv.ParseUint(header, 10, 64); err == nil {
		return strconv.FormatUint(min(seconds, retryAfterSecondsMost), 10)
	}
	date, err := http.ParseTime(header)
	if err != nil {
		return ""
	}
	wait := max(date.Sub(now), 0)
	return strconv.FormatInt(min(int64((wait+time.Second-1)/time.Second), retryAfterSecondsMost), 10)
}
