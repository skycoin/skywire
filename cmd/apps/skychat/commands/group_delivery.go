// Package commands cmd/apps/skychat/commands/group_delivery.go c4-app-chat
//
// Which group messages already reached the UI. The visor's inbox is a ring in
// memory with a cursor that only means something for one visor run, so after
// a visor outage or an app restart the poller starts from nothing. This log
// survives both, so the app can fetch what it missed from the visor's group
// history, skip what it already showed, and notify only for what is new.
package commands

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// groupDeliveredRecentMax bounds the remembered message keys.
const groupDeliveredRecentMax = 2048

// groupBackfillMax bounds the messages one group backfill pulls from history.
const groupBackfillMax = 1000

// groupBackfillPage is the page size of a group backfill.
const groupBackfillPage = 200

// groupDeliveryLog is what the UI has been handed, per group.
type groupDeliveryLog struct {
	mu   sync.Mutex
	path string
	// newest is the TS (unix nano) of the newest message delivered per group.
	newest map[string]int64
	// recent holds the keys of the last delivered messages, oldest first.
	recent    []string
	recentSet map[string]struct{}
	dirty     bool
}

type groupDeliveryFile struct {
	Newest map[string]int64 `json:"newest"`
	Recent []string         `json:"recent"`
}

// groupDelivered is the app's log. RunSkychat opens the persisted one, and
// until then it lives in memory only.
var groupDelivered = groupDeliveryLogOpen("")

func groupDeliveryLogPath() string {
	return identityStatePath(stateDir(), identityScope(), "skychat-group-delivered.json")
}

// groupDeliveryLogOpen loads the log at path. An empty path, or a file that
// will not load, gives an empty log.
func groupDeliveryLogOpen(path string) *groupDeliveryLog {
	l := &groupDeliveryLog{path: path, newest: map[string]int64{}, recentSet: map[string]struct{}{}}
	if path == "" {
		return l
	}
	b, err := os.ReadFile(path) //nolint:gosec
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) && appLog != nil {
			appLog("Group: delivery log %s unreadable (%v), starting empty", path, err)
		}
		return l
	}
	var f groupDeliveryFile
	if err := json.Unmarshal(b, &f); err != nil {
		if appLog != nil {
			appLog("Group: delivery log %s corrupt (%v), starting empty", path, err)
		}
		return l
	}
	for id, ts := range f.Newest {
		l.newest[id] = ts
	}
	for _, k := range f.Recent {
		l.addRecentLocked(k)
	}
	return l
}

func groupMessageKey(m visorapi.GroupMessage) string {
	return m.GroupID + "|" + m.SenderPK.Hex() + "|" + strconv.FormatInt(m.TS.UnixNano(), 10)
}

func (l *groupDeliveryLog) addRecentLocked(k string) {
	if _, ok := l.recentSet[k]; ok {
		return
	}
	l.recent = append(l.recent, k)
	l.recentSet[k] = struct{}{}
	if over := len(l.recent) - groupDeliveredRecentMax; over > 0 {
		for _, old := range l.recent[:over] {
			delete(l.recentSet, old)
		}
		l.recent = append(l.recent[:0], l.recent[over:]...)
	}
}

// mark records m as delivered. delivered reports it was already, and fresh
// that it is newer than anything delivered in its group before it.
func (l *groupDeliveryLog) mark(m visorapi.GroupMessage) (delivered, fresh bool) {
	k := groupMessageKey(m)
	ts := m.TS.UnixNano()
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.recentSet[k]; ok {
		return true, false
	}
	l.addRecentLocked(k)
	prev, known := l.newest[m.GroupID]
	fresh = !known || ts > prev
	if fresh {
		l.newest[m.GroupID] = ts
	}
	l.dirty = true
	return false, fresh
}

// newestGet returns the newest delivered TS of group id.
func (l *groupDeliveryLog) newestGet(id string) (time.Time, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ts, ok := l.newest[id]
	if !ok {
		return time.Time{}, false
	}
	return time.Unix(0, ts).UTC(), true
}

// newestSeed sets the newest TS of a group the log has no entry for, so
// what the visor held before the app first ran never counts as new.
func (l *groupDeliveryLog) newestSeed(id string, ts time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.newest[id]; ok {
		return
	}
	l.newest[id] = ts.UnixNano()
	l.dirty = true
}

// save writes the log when it changed. Best effort, like the other stores.
func (l *groupDeliveryLog) save() {
	l.mu.Lock()
	if !l.dirty || l.path == "" {
		l.mu.Unlock()
		return
	}
	f := groupDeliveryFile{Newest: make(map[string]int64, len(l.newest)), Recent: append([]string(nil), l.recent...)}
	for id, ts := range l.newest {
		f.Newest[id] = ts
	}
	l.dirty = false
	path := l.path
	l.mu.Unlock()

	b, err := json.Marshal(f)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o700)
	}
	if err == nil {
		tmp := path + ".tmp"
		if err = os.WriteFile(tmp, b, 0o600); err == nil {
			err = os.Rename(tmp, path)
		}
	}
	if err != nil && appLog != nil {
		appLog("Group: save delivery log: %v", err)
	}
}

// groupHistoryBackfill delivers what the visor's group history holds past
// the newest message each group delivered, the messages an outage or a
// restart kept out of the inbox. A group the log does not know yet is only
// seeded, so a first run does not replay the whole history.
func groupHistoryBackfill() error {
	var groups []visorapi.GroupInfo
	if err := pairRPCCall("GroupList", func(c visorapi.API) error {
		var e error
		groups, e = c.GroupList()
		return e
	}); err != nil {
		return err
	}
	for _, g := range groups {
		after, known := groupDelivered.newestGet(g.ID)
		msgs, err := groupHistoryAfter(g.ID, after, known)
		if err != nil {
			if strings.Contains(err.Error(), "history persistence not enabled") {
				return nil
			}
			return err
		}
		if !known {
			if len(msgs) > 0 {
				groupDelivered.newestSeed(g.ID, msgs[len(msgs)-1].TS)
			}
			continue
		}
		if len(msgs) > 0 {
			appLog("Group: backfilled %d message(s) for %s from history", len(msgs), g.ID)
		}
		deliverGroupMessages(msgs, nil)
	}
	groupDelivered.save()
	return nil
}

// groupHistoryAfter walks group id's history back from the newest message to
// the first one at or before after, oldest first. Without a known after it
// returns only the newest message.
func groupHistoryAfter(id string, after time.Time, known bool) ([]visorapi.GroupMessage, error) {
	limit := groupBackfillPage
	if !known {
		limit = 1
	}
	var out []visorapi.GroupMessage
	var before time.Time
	for len(out) < groupBackfillMax {
		var page []visorapi.GroupMessage
		if err := pairRPCCall("GroupHistoryPage", func(c visorapi.API) error {
			var e error
			page, e = c.GroupHistoryPage(visorapi.GroupHistoryPageArgs{GroupID: id, Before: before, Limit: limit})
			return e
		}); err != nil {
			return nil, err
		}
		done := len(page) < limit || !known
		for _, m := range page {
			if known && !m.TS.After(after) {
				done = true
				continue
			}
			if m.GroupID == "" {
				m.GroupID = id
			}
			out = append(out, m)
		}
		if done || len(page) == 0 {
			break
		}
		before = page[0].TS
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TS.Before(out[j].TS) })
	return out, nil
}
