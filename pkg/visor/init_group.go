// Package visor pkg/visor/init_group.go c3-vis-core
//
// Init wiring for the chat-group feed manager. Parallel to
// init_pairing.go — same shape, same best-effort failure
// semantics, same close-stack registration. Depends on dmsgC, opens
// its own bbolt store under v.conf.LocalPath/skychat/groups.db, and
// resumes any non-terminal group records persisted from a previous
// run.
package visor

import (
	"context"
	"path/filepath"
	"runtime"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/logging"
	skychatgroup "github.com/skycoin/skywire/pkg/skychat/group"
	"github.com/skycoin/skywire/pkg/skychat/history"
	skychatprofile "github.com/skycoin/skywire/pkg/skychat/profile"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// groupState holds the visor-side runtime state for chat groups.
// Lives on the Visor struct so RPC handlers can reach it.
type groupState struct {
	store   *skychatgroup.Store
	manager *skychatgroup.Manager
	inbox   *groupInbox
	// profile is this visor's published display name + avatar, served on
	// the manager's describe port. Lives here rather than in its own
	// Visor field because the describe port is the manager's, and a
	// profile with nothing to serve it on is not a feature. nil when the
	// file could not be opened; the RPC surfaces ErrProfileDisabled.
	profile *skychatprofile.Store
	// history is non-nil when group-message persistence is enabled.
	// The visor's GroupHistory RPC reads from this; the inbox's
	// deliver fans messages to it on the write side. nil when
	// persistence is off.
	history GroupHistoryFetcher
}

// groupInboxCap mirrors defaultInboxCap on the pairing side. A few
// hundred messages a minute under burst, hard cap before unbounded
// growth if the consumer is slow or absent.
const groupInboxCap = 1024

// defaultGroupHistoryDB is the group history store used when the config
// names none, relative to <LocalPath>/skychat.
const defaultGroupHistoryDB = "group-history.db"

// groupStorePath is where the group records live. The wasm visor keeps them
// in skychat/groups.json beside the local path, as it does mail and contacts,
// because the page never persists local/ or a *.db file.
func groupStorePath(localPath string) string {
	if runtime.GOOS == "js" {
		return filepath.Join(filepath.Dir(filepath.Clean(localPath)), "skychat", "groups.json")
	}
	return filepath.Join(localPath, "skychat", "groups.db")
}

// groupMemoryMessages is Skychat.GroupMemoryMessages, zero when unset.
func groupMemoryMessages(sc *visorconfig.Skychat) int {
	if sc == nil {
		return 0
	}
	return sc.GroupMemoryMessages
}

// defaultGroupHistoryMessages is how many messages per group the history
// store keeps when Skychat.GroupHistoryMessages is unset.
const defaultGroupHistoryMessages = 5000

// groupHistoryMessages is the history store's per-group cap from
// Skychat.GroupHistoryMessages, zero meaning no cap.
func groupHistoryMessages(sc *visorconfig.Skychat) int {
	switch {
	case sc == nil || sc.GroupHistoryMessages == 0:
		return defaultGroupHistoryMessages
	case sc.GroupHistoryMessages < 0:
		return 0
	}
	return sc.GroupHistoryMessages
}

// groupHistoryLimits bound each group by its own cap. The 1:1 store's 10 MB
// file cap refused every group's writes once the file passed it.
func groupHistoryLimits(sc *visorconfig.Skychat) history.Limits {
	limits := history.DefaultLimits()
	limits.PerPeerRatePerMin = 0
	limits.PerPeerCap = groupHistoryMessages(sc)
	limits.TotalCapBytes = 0
	return limits
}

// initGrouping brings up the per-visor chat-group feed manager. Best
// effort: a failure here logs and disables group chat for this run
// rather than failing visor startup. Group RPC handlers return
// ErrGroupingDisabled when the manager is absent.
func initGrouping(_ context.Context, v *Visor, log *logging.Logger) error {
	if v.dmsgC == nil {
		log.Debug("Grouping: dmsg client absent; manager not started")
		return nil
	}
	dataDir := filepath.Join(v.conf.LocalPath, "skychat")
	storePath := groupStorePath(v.conf.LocalPath)

	// The visor SK derives the key that seals each group's AES key inside
	// groups.db. Without it the store refuses to open rather than writing
	// group keys in the clear.
	store, err := skychatgroup.OpenStore(storePath, v.conf.SK)
	if err != nil {
		log.WithError(err).Warn("Grouping: open store failed; group chat disabled this run")
		return nil
	}
	// One-time on upgrade: records written by a build that kept keys in
	// plaintext have just been re-sealed. Worth a line — it is the only
	// visible evidence the migration ran.
	if n := store.MigratedRecords(); n > 0 {
		log.WithField("records", n).
			Info("Grouping: re-sealed group keys that were stored in plaintext by a previous build")
	}

	// The published profile — a name and a small avatar this visor answers
	// describes with. Best effort like everything else here: a store that
	// will not open costs the profile feature for this run, not group chat.
	// A nil provider answers every profile request empty, which is exactly
	// what a visor with nothing to say should do.
	profileStore, err := skychatprofile.OpenStore(filepath.Join(dataDir, "profile.json"))
	if err != nil {
		log.WithError(err).Warn("Grouping: open profile store failed; profile publishing disabled this run")
		profileStore = nil
	}

	// js/wasm has no on-disk CXDS; run each group session's CXO tree in memory there.
	cxoDir, cxoInMem := cxoPubStorage(filepath.Join(dataDir, "cxo-groups"))
	mgr, err := skychatgroup.NewManager(skychatgroup.ManagerConfig{
		Store:      store,
		DmsgC:      v.dmsgC,
		MyPK:       v.conf.PK,
		MySK:       v.conf.SK,
		DataDir:    cxoDir,
		InMemoryDB: cxoInMem,
		Logger:     log,
		Profile:    profileProvider(profileStore),
		// Owner-side heartbeat emission. Every group this visor owns
		// publishes a no-op probe every interval so members can detect
		// a silently-stalled CXO subscriber via "no heartbeat in N
		// seconds" rather than "no traffic in 5min". The recommended
		// 30s cadence pairs with the member-side 90s stale threshold
		// for a 2-misses-then-reconnect policy.
		HeartbeatInterval: skychatgroup.DefaultHeartbeatInterval,
		MemoryMessages:    groupMemoryMessages(v.conf.Skychat),
	})
	if err != nil {
		_ = store.Close() //nolint:errcheck
		log.WithError(err).Warn("Grouping: NewManager failed; group chat disabled this run")
		return nil
	}

	inbox := newGroupInbox(groupInboxCap)
	inbox.setManager(mgr)

	// The skychat UI keeps no copy of group messages and reads them back
	// from this store, so it is on unless Skychat.GroupHistoryDB is "off".
	var histFetcher GroupHistoryFetcher
	dbPath := defaultGroupHistoryDB
	if v.conf.Skychat != nil && v.conf.Skychat.GroupHistoryDB != "" {
		dbPath = v.conf.Skychat.GroupHistoryDB
	}
	if dbPath != visorconfig.GroupHistoryOff {
		limits := groupHistoryLimits(v.conf.Skychat)

		histPath := dbPath
		if !filepath.IsAbs(histPath) {
			histPath = filepath.Join(dataDir, histPath)
		}
		hStore, err := history.NewBoltStore(histPath, limits)
		if err != nil {
			log.WithError(err).Warn("Grouping: history store open failed; persistence disabled this run")
		} else {
			adapter := &groupHistoryAdapter{store: hStore, log: log, removed: mgr.MessageRemoved}
			histFetcher = adapter
			inbox.hist = adapter
			log.WithField("db", histPath).Info("Grouping: history persistence enabled")
			if records, err := store.List(); err == nil {
				groupHistoryPurgeEnded(records, adapter, log)
			}
			v.pushCloseStack("grouping.history", func() error {
				return hStore.Close()
			})
		}
	}

	mgr.SetMessageHandler(inbox.deliver)
	mgr.SetMessageRemovedHandler(inbox.removedDrop)
	v.parkGroupJoins(mgr)

	v.initLock.Lock()
	v.grouping.store = store
	v.grouping.manager = mgr
	v.grouping.inbox = inbox
	v.grouping.history = histFetcher
	v.grouping.profile = profileStore
	v.initLock.Unlock()

	// Before Resume, which can take minutes: a visor stopped during it must
	// still release groups.db, or the next one in this process finds it locked.
	v.pushCloseStack("grouping", func() error {
		var firstErr error
		if mgr != nil {
			if err := mgr.Close(); err != nil {
				firstErr = err
			}
		}
		if store != nil {
			if err := store.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	})

	if err := mgr.Resume(); err != nil {
		log.WithError(err).Warn("Grouping: Resume returned error; partial recovery only")
	}
	log.Info("Grouping: manager ready")

	return nil
}

// profileProvider adapts the profile store to the manager's interface,
// returning a genuinely nil interface when there is no store.
//
// Spelled out rather than assigning the pointer straight into the config
// field: a nil *Store in an interface is a NON-nil interface holding a nil
// pointer, so `if src == nil` on the manager's side would be false and the
// nil-store path would be reached only by the store's own nil-receiver
// guards. Both work; only one of them is obvious at the call site.
func profileProvider(s *skychatprofile.Store) skychatgroup.ProfileProvider {
	if s == nil {
		return nil
	}
	return s
}

// groupHistoryAdapter bridges the visor-side groupHistorySink (write)
// and GroupHistoryFetcher (read) interfaces to the concrete
// history.BoltStore implementation. The two interfaces live in
// pkg/visor/group.go to keep pkg/visor decoupled at the type level
// from cmd/apps/skychat/history — this adapter is the only spot
// that needs both sides of that boundary.
//
// Append errors are logged-then-swallowed at the write call site
// (inbox.deliver) so persistence is best-effort and never blocks
// live delivery. Read errors propagate to RPC callers.
type groupHistoryAdapter struct {
	store *history.BoltStore
	log   *logging.Logger
	// removed reports a message a group admin removed; see
	// skychatgroup.Manager.MessageRemoved. nil hides nothing.
	removed func(groupID string, sender cipher.PubKey, ts time.Time, text string) bool
}

// AppendGroup implements groupHistorySink (write path).
func (a *groupHistoryAdapter) AppendGroup(groupID, senderPK, text string, ts time.Time, outgoing bool) error {
	err := a.store.AppendGroup(history.GroupMessage{
		GroupID:   groupID,
		SenderPK:  senderPK,
		Text:      text,
		Timestamp: ts,
		Outgoing:  outgoing,
	})
	if err != nil {
		// Log at debug — most "errors" are expected (rate limit, cap,
		// whitelist). Only WARN on backend storage errors that suggest
		// the disk is misbehaving.
		switch err {
		case history.ErrRateLimited, history.ErrTooLarge, history.ErrStorageFull,
			history.ErrNotWhitelisted, history.ErrEmptyPeer:
			a.log.WithError(err).WithField("group", groupID).Debug("grouping: history skip")
		default:
			a.log.WithError(err).WithField("group", groupID).Warn("grouping: history append failed")
		}
	}
	return err
}

// ListByGroup implements GroupHistoryFetcher (read path). Converts
// history.GroupMessage → visor.GroupMessage so RPC callers see the
// existing on-the-wire shape (matching GroupPoll's return type).
func (a *groupHistoryAdapter) ListByGroup(groupID string, limit int) ([]visorapi.GroupMessage, error) {
	hMsgs, err := a.store.ListByGroup(groupID, limit)
	if err != nil {
		return nil, err
	}
	return a.toVisorMessages(groupID, hMsgs, "history"), nil
}

// DeleteGroupMessage erases the stored copies of a message an admin removed.
func (a *groupHistoryAdapter) DeleteGroupMessage(groupID string, rm skychatgroup.RemovedMessage) (int, error) {
	return a.store.DeleteGroupMessage(groupID, rm.SenderPK.Hex(), time.Unix(0, rm.TSNano).UTC(), func(text string) bool {
		return skychatgroup.MessageSHA256(text) == rm.SHA256
	})
}

// Groups implements GroupHistoryFetcher.
func (a *groupHistoryAdapter) Groups() ([]string, error) {
	return a.store.Groups()
}

// DeleteGroup implements GroupHistoryFetcher.
func (a *groupHistoryAdapter) DeleteGroup(groupID string) (int, error) {
	return a.store.DeleteGroup(groupID)
}

// ListGroupBefore implements GroupHistoryFetcher (backward page cursor).
// Same invalid-PK-skip defense as ListByGroup.
func (a *groupHistoryAdapter) ListGroupBefore(groupID string, before time.Time, limit int) ([]visorapi.GroupMessage, error) {
	hMsgs, err := a.store.ListGroupBefore(groupID, before, limit)
	if err != nil {
		return nil, err
	}
	return a.toVisorMessages(groupID, hMsgs, "history-before"), nil
}

// toVisorMessages converts store rows to the RPC shape, skipping any row
// whose sender PK will not parse.
//
// Shared by the three read paths so they cannot drift on that skip: a
// record written by a path that failed to validate should not be able to
// fail one query and pass another. `what` names the caller in the debug
// line so a bad row is traceable to the query that hit it.
func (a *groupHistoryAdapter) toVisorMessages(groupID string, hMsgs []history.GroupMessage, what string) []visorapi.GroupMessage {
	out := make([]visorapi.GroupMessage, 0, len(hMsgs))
	for _, m := range hMsgs {
		var senderPK cipher.PubKey
		if err := senderPK.Set(m.SenderPK); err != nil {
			a.log.WithError(err).WithField("group", groupID).
				Debugf("grouping: %s skip bad pk", what)
			continue
		}
		// Hidden on read too, for a row stored before the remove record
		// arrived or one the delete missed.
		if a.removed != nil && a.removed(groupID, senderPK, m.Timestamp, m.Text) {
			continue
		}
		out = append(out, visorapi.GroupMessage{
			GroupID:  m.GroupID,
			SenderPK: senderPK,
			Text:     m.Text,
			TS:       m.Timestamp,
		})
	}
	return out
}

// ListGroupSince implements groupHistorySink (read path beyond the
// inbox ring). Walks the bolt store from the first message with TS
// strictly after `since`, returning visor-shaped GroupMessage values
// in chronological order. The bolt key is the message timestamp so
// the underlying call is a cursor Seek + forward walk — bounded by
// "messages since the cursor" rather than "all messages in the
// group" even on long-running groups.
//
// Invalid-PK records on disk are skipped with a debug log (same
// defense-in-depth as ListByGroup); the rest of the result stream
// is preserved.
func (a *groupHistoryAdapter) ListGroupSince(groupID string, since time.Time) ([]visorapi.GroupMessage, error) {
	hMsgs, err := a.store.ListGroupSince(groupID, since)
	if err != nil {
		return nil, err
	}
	return a.toVisorMessages(groupID, hMsgs, "history-since"), nil
}

// groupHistoryPurgeEnded drops the stored history of every group already
// deleted or left, which builds before this one kept forever.
func groupHistoryPurgeEnded(records []skychatgroup.Record, hist GroupHistoryFetcher, log *logging.Logger) {
	stored, err := hist.Groups()
	if err != nil {
		log.WithError(err).Warn("grouping: listing stored group history failed")
		return
	}
	ended := make(map[string]bool, len(records))
	for _, r := range records {
		ended[r.ID] = groupHistoryEnded(r.Status)
	}
	for _, id := range stored {
		if !ended[id] {
			continue
		}
		n, err := hist.DeleteGroup(id)
		if err != nil {
			log.WithError(err).WithField("group", id).Warn("grouping: dropping history of an ended group failed")
			continue
		}
		log.WithField("group", id).WithField("messages", n).Info("grouping: dropped history of an ended group")
	}
}
