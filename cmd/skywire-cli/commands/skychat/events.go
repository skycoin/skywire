// Package cliskychat cmd/skywire-cli/commands/skychat/events.go c4-vis-cli
//
// NDJSON stream of chat events from the chat app's GET /events SSE endpoint. On reconnect
// the CLI resends --since=<last seq> so no events are missed, and dedupes by id.
package cliskychat

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	internal "github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
)

var (
	eventsChannel string
	eventsSince   uint64
)

func init() {
	eventsCmd.Flags().StringVar(&eventsChannel, "channel", "",
		"comma-separated channels: dm,group,pair,system,all (default/all = dm+group+pair; system is opt-in)")
	eventsCmd.Flags().Uint64Var(&eventsSince, "since", 0,
		"resume after this seq cursor (0 = from the start of the server's buffer)")
}

// cliChatEvent mirrors the chat app's chatEvent NDJSON shape.
type cliChatEvent struct {
	Seq       uint64    `json:"seq"`
	ID        string    `json:"id"`
	TS        time.Time `json:"ts"`
	Channel   string    `json:"channel"`
	Transport string    `json:"transport"`
	Dir       string    `json:"dir"`
	From      string    `json:"from,omitempty"`
	To        string    `json:"to,omitempty"`
	GroupID   string    `json:"group_id,omitempty"`
	Text      string    `json:"text"`
	ReplyToID string    `json:"reply_to_id,omitempty"`
	Len       int       `json:"len"`
}

var eventsCmd = &cobra.Command{
	Use:   "events",
	Short: "Stream structured chat events (NDJSON) from the chat app",
	Long: `Stream the chat app's structured event feed, one NDJSON event per line:
  {"seq","id","ts","channel","transport","dir","from","to","group_id","text","reply_to_id","len"}

Lossless resume: each event carries a monotonic seq; on reconnect the CLI
resends --since=<last seq> so no events are missed, and dedupes by id.
Channels: dm | group | pair | system | all (default/all = dm+group+pair;
"system" is opt-in). This replaces fragile log-file tailing.

With --via, or a skychat without a port, events come through the visor
RPC as /events?wait= batches.`,
	DisableFlagsInUseLine: true,
	Run: func(cmd *cobra.Command, _ []string) {
		out := cmd.OutOrStdout()
		errOut := cmd.ErrOrStderr()
		jsonMode, _ := cmd.Flags().GetBool(internal.JSONString) //nolint:errcheck

		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}

		lastSeq := eventsSince
		seen := newIDDedupe(20000)
		delay := minReconnectDelay

		// A skychat behind --via or without a port is reached through the
		// visor RPC, which carries the batch form of /events, not the stream.
		once := streamEventsOnce
		if !chatTransport.useDirect() {
			once = waitEventsOnce
		}
		for {
			err := once(ctx, out, jsonMode, eventsChannel, &lastSeq, seen)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				fmt.Fprintf(errOut, "events stream error: %v; reconnecting in %s (since=%d)\n", err, delay, lastSeq) //nolint:errcheck
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
				}
				if delay < maxReconnectDelay {
					delay *= 2
				}
				continue
			}
			// Clean server close — reconnect promptly from where we left off.
			delay = minReconnectDelay
		}
	},
}

// streamEventsOnce pumps one /events stream from since=*lastSeq into out and advances
// *lastSeq, skipping ids already emitted. It returns nil on a clean server close.
func streamEventsOnce(ctx context.Context, out io.Writer, jsonMode bool, channel string, lastSeq *uint64, seen *idDedupe) error {
	// The stream does not tell that skychat restarted and counts from 1 again.
	// A batch without waiting does, and it brings what the stream would miss.
	if *lastSeq > 0 {
		_ = eventsBatch(ctx, out, jsonMode, channel, lastSeq, seen, 0) //nolint:errcheck // an older skychat has no batches
	}
	url := fmt.Sprintf("http://%s/events?since=%d", httpAddr, *lastSeq)
	if channel != "" {
		url += "&channel=" + channel
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := chatClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("chat app /events: HTTP %s", resp.Status)
	}

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue // ": ping"/": connected" keepalives and blank lines
		}
		emitEvent(out, jsonMode, []byte(strings.TrimPrefix(line, "data: ")), lastSeq, seen)
	}
	return sc.Err()
}

// eventsWaitTime is one /events?wait= long-poll. skychat caps it at 20 s.
const eventsWaitTime = 20 * time.Second

// waitEventsOnce asks /events?wait= for one batch after *lastSeq. Unlike the
// stream it fits in one request, so it works through the visor RPC.
func waitEventsOnce(ctx context.Context, out io.Writer, jsonMode bool, channel string, lastSeq *uint64, seen *idDedupe) error {
	return eventsBatch(ctx, out, jsonMode, channel, lastSeq, seen, eventsWaitTime)
}

func eventsBatch(ctx context.Context, out io.Writer, jsonMode bool, channel string, lastSeq *uint64, seen *idDedupe, wait time.Duration) error {
	url := fmt.Sprintf("http://%s/events?since=%d&wait=%s", httpAddr, *lastSeq, wait)
	if channel != "" {
		url += "&channel=" + channel
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := chatClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("chat app /events: HTTP %s", resp.Status)
	}
	var batch struct {
		Head   *uint64           `json:"head"`
		Events []json.RawMessage `json:"events"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&batch); err != nil {
		return fmt.Errorf("chat app /events: %w", err)
	}
	if batch.Head == nil {
		return errors.New("skychat on that visor has no /events wait mode, update it")
	}
	if *batch.Head < *lastSeq {
		// skychat restarted and its seq began again; ids skip repeats.
		*lastSeq = 0
	}
	for _, payload := range batch.Events {
		emitEvent(out, jsonMode, payload, lastSeq, seen)
	}
	return nil
}

// emitEvent prints one event payload unless its id was already printed, and
// advances *lastSeq.
func emitEvent(out io.Writer, jsonMode bool, payload []byte, lastSeq *uint64, seen *idDedupe) {
	var ev cliChatEvent
	if err := json.Unmarshal(payload, &ev); err != nil {
		return
	}
	if ev.Seq > *lastSeq {
		*lastSeq = ev.Seq
	}
	if ev.ID != "" {
		if seen.has(ev.ID) {
			return
		}
		seen.add(ev.ID)
	}
	if jsonMode {
		fmt.Fprintln(out, string(payload)) //nolint:errcheck // pass the NDJSON through verbatim
		return
	}
	fmt.Fprintln(out, formatEvent(ev)) //nolint:errcheck
}

// formatEvent renders a human one-liner for non-JSON mode.
func formatEvent(ev cliChatEvent) string {
	ts := ev.TS.Local().Format("15:04:05")
	who := ev.From
	if ev.Dir == "out" && ev.To != "" {
		who = ev.From + "→" + ev.To
	}
	scope := ev.Channel
	if ev.GroupID != "" {
		scope = ev.Channel + ":" + ev.GroupID
	}
	return fmt.Sprintf("[%s] #%d %-6s %-3s %s  %s", ts, ev.Seq, scope, ev.Dir, who, internal.TerminalText(ev.Text))
}

// idDedupe is a bounded set of seen ids that evicts the oldest half past cap.
// It guards the reconnect boundary, since seq replay already prevents most duplicates.
type idDedupe struct {
	set   map[string]struct{}
	order []string
	cap   int
}

func newIDDedupe(capacity int) *idDedupe {
	return &idDedupe{set: make(map[string]struct{}, capacity), cap: capacity}
}

func (d *idDedupe) has(id string) bool {
	_, ok := d.set[id]
	return ok
}

func (d *idDedupe) add(id string) {
	d.set[id] = struct{}{}
	d.order = append(d.order, id)
	if len(d.order) > d.cap {
		drop := d.cap / 2
		for _, old := range d.order[:drop] {
			delete(d.set, old)
		}
		d.order = append(d.order[:0], d.order[drop:]...)
	}
}
