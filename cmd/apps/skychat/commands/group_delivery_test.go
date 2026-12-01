package commands

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// outageAPI is a visor whose RPC can drop and come back as a new run: the
// history keeps every message, while the inbox ring and its Arrived clock
// start over, the way a restarted visor's do.
type outageAPI struct {
	visorAPIShim
	mu      sync.Mutex
	down    bool
	history []visorapi.GroupMessage
	ring    []visorapi.GroupMessage
	clock   time.Time
}

var errOutageDown = errors.New("visor restarting")

func (o *outageAPI) receive(m visorapi.GroupMessage, ring bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.history = append(o.history, m)
	if ring && !o.down {
		o.clock = o.clock.Add(time.Millisecond)
		m.Arrived = o.clock
		o.ring = append(o.ring, m)
	}
}

func (o *outageAPI) setDown(down bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.down = down
	if !down {
		o.ring = nil
	}
}

// replay puts held messages back into the new run's ring, as a feed that
// reconnects does.
func (o *outageAPI) replay(ms ...visorapi.GroupMessage) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, m := range ms {
		o.clock = o.clock.Add(time.Millisecond)
		m.Arrived = o.clock
		o.ring = append(o.ring, m)
	}
}

func (o *outageAPI) GroupList() ([]visorapi.GroupInfo, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.down {
		return nil, errOutageDown
	}
	return []visorapi.GroupInfo{{ID: "g-1"}}, nil
}

func (o *outageAPI) GroupWait(since time.Time, _ time.Duration) ([]visorapi.GroupMessage, error) {
	o.mu.Lock()
	if o.down {
		o.mu.Unlock()
		return nil, errOutageDown
	}
	var out []visorapi.GroupMessage
	for _, m := range o.ring {
		if m.Arrived.After(since) {
			out = append(out, m)
		}
	}
	o.mu.Unlock()
	if len(out) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	return out, nil
}

func (o *outageAPI) GroupHistoryPage(args visorapi.GroupHistoryPageArgs) ([]visorapi.GroupMessage, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.down {
		return nil, errOutageDown
	}
	var out []visorapi.GroupMessage
	for _, m := range o.history {
		if args.Before.IsZero() || m.TS.Before(args.Before) {
			out = append(out, m)
		}
	}
	if args.Limit > 0 && len(out) > args.Limit {
		out = out[len(out)-args.Limit:]
	}
	return out, nil
}

// groupDeliveryCollect reads group envelopes off raw until want texts have
// arrived, then a little longer to catch duplicates.
func groupDeliveryCollect(t *testing.T, raw <-chan string, want int) map[string][]bool {
	t.Helper()
	got := map[string][]bool{}
	n := 0
	deadline := time.After(3 * time.Second)
	for n < want {
		select {
		case s := <-raw:
			var m map[string]any
			if json.Unmarshal([]byte(s), &m) != nil || m["channel"] != "group" {
				continue
			}
			text, _ := m["message"].(string)
			backfill, _ := m["backfill"].(bool)
			got[text] = append(got[text], backfill)
			n++
		case <-deadline:
			t.Fatalf("got %d of %d group messages: %v", n, want, got)
		}
	}
	extra := time.After(100 * time.Millisecond)
	for {
		select {
		case s := <-raw:
			var m map[string]any
			if json.Unmarshal([]byte(s), &m) == nil && m["channel"] == "group" {
				text, _ := m["message"].(string)
				got[text] = append(got[text], true)
			}
		case <-extra:
			return got
		}
	}
}

// TestGroupPoller_OutageBackfillsTheGap: the visor RPC drops while messages
// keep landing in its history, then comes back as a new run. The poller
// recovers by itself, fills the gap from history, skips the replay, and only
// messages newer than what was shown count as new. An app restart then
// delivers nothing again.
func TestGroupPoller_OutageBackfillsTheGap(t *testing.T) {
	withLifecycleEnv(t)
	pairEnable = true
	pairPollInterval = 10 * time.Millisecond
	groupDelivered = groupDeliveryLogOpen(filepath.Join(t.TempDir(), "delivered.json"))

	peer, _ := cipher.GenerateKeyPair()
	base := time.Now().UTC().Add(-time.Hour)
	msg := func(i int, text string) visorapi.GroupMessage {
		return visorapi.GroupMessage{GroupID: "g-1", SenderPK: peer, Text: text, TS: base.Add(time.Duration(i) * time.Minute)}
	}
	fake := &outageAPI{clock: base}
	old := msg(0, "before the app started")
	fake.receive(old, true)
	withFakePairRPC(t, fake)

	raw, unsub := hub.subscribe()
	defer unsub()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); runGroupMessages(ctx, pairPollInterval) }()
	defer func() { cancel(); <-done }()

	// A first run only seeds the log, so the held message is a replay.
	if got := groupDeliveryCollect(t, raw, 1); len(got[old.Text]) != 1 || !got[old.Text][0] {
		t.Fatalf("first run delivered %v, want the held message once as backfill", got)
	}

	live := msg(1, "live")
	fake.receive(live, true)
	if got := groupDeliveryCollect(t, raw, 1); len(got[live.Text]) != 1 || got[live.Text][0] {
		t.Fatalf("live delivery %v, want it once and new", got)
	}

	fake.setDown(true)
	gap := []visorapi.GroupMessage{msg(2, "gap 1"), msg(3, "gap 2")}
	for _, m := range gap {
		fake.receive(m, false)
	}
	time.Sleep(50 * time.Millisecond)
	fake.setDown(false)
	fake.replay(live, gap[0], gap[1])
	after := msg(4, "after the outage")
	fake.receive(after, true)

	got := groupDeliveryCollect(t, raw, 3)
	for _, m := range append(gap, after) {
		if len(got[m.Text]) != 1 || got[m.Text][0] {
			t.Errorf("%q delivered %v, want once and new", m.Text, got[m.Text])
		}
	}
	if len(got[live.Text]) != 0 {
		t.Errorf("the replay of %q was delivered again", live.Text)
	}
	cancel()
	<-done

	// The app restarts: a fresh poller over the saved log and a new visor
	// run whose ring replays everything.
	groupDelivered = groupDeliveryLogOpen(groupDelivered.path)
	fake.setDown(false)
	fake.replay(old, live, gap[0], gap[1], after)
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan struct{})
	go func() { defer close(done2); runGroupMessages(ctx2, pairPollInterval) }()
	defer func() { cancel2(); <-done2 }()
	time.Sleep(150 * time.Millisecond)
	select {
	case s := <-raw:
		t.Errorf("restart delivered %s again", s)
	default:
	}
}
