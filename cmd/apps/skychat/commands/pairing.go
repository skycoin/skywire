// Package commands cmd/apps/skychat/commands/pairing.go c4-app-chat
//
// Pair feeds over HTTP, the pair-invite/ack/decline handshake over the direct path, and the
// inbox bridge to SSE. Gated by --pair-enable. Invites are never accepted automatically.
package commands

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/skychat/history"
	"github.com/skycoin/skywire/pkg/skychat/message"
	"github.com/skycoin/skywire/pkg/skychat/pairing"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// Pairing flags.
var (
	pairEnable       bool
	pairRPCAddr      string
	pairPollInterval time.Duration
)

// pairRPC is the connection to the local visor's RPC. nil when
// --pair-enable is false or the dial failed.
var pairRPC visorapi.API

// pairPollerCancel stops the SSE-bridge goroutine on shutdown.
var pairPollerCancel context.CancelFunc

// pairPollerStopped is closed when the SSE-bridge goroutine has returned.
var pairPollerStopped chan struct{}

// pairMsg is the pair-control envelope. Plain DMs stay raw with no JSON envelope.
type pairMsg struct {
	Type   string `json:"type"`
	FromPK string `json:"from_pk,omitempty"`
	// ID names the frame: the peer acks it, and handles each ID once, so a
	// frame that is also parked takes effect once.
	ID string `json:"id,omitempty"`
}

// pairAckWait is how long a sender waits for the peer to ack a pair frame
// before parking it on the peer's dmsg-async inbox.
var pairAckWait = 10 * time.Second

var (
	pairSeenMu sync.Mutex
	pairSeen   = map[string]time.Time{}
)

// pairSeenBefore records peer's frame id and reports whether it came before.
func pairSeenBefore(peer cipher.PubKey, id string) bool {
	pairSeenMu.Lock()
	defer pairSeenMu.Unlock()
	now := time.Now()
	for k, at := range pairSeen {
		if now.Sub(at) > 24*time.Hour {
			delete(pairSeen, k)
		}
	}
	k := peer.Hex() + "/" + id
	_, seen := pairSeen[k]
	pairSeen[k] = now
	return seen
}

const (
	pairTypeInvite  = "pair-invite"
	pairTypeAck     = "pair-ack"
	pairTypeDecline = "pair-decline"
)

// pendingInvite is one inbound pair-invite that the user hasn't yet
// acted on, kept in a file because the peer was already told it arrived.
type pendingInvite struct {
	PeerPK     cipher.PubKey `json:"peer_pk"`
	ReceivedAt time.Time     `json:"received_at"`
}

var (
	pendingInvitesMu sync.Mutex
	pendingInvites   = map[cipher.PubKey]pendingInvite{}
	// pendingInvitesPath is empty until pendingInvitesOpen, which saves nothing.
	pendingInvitesPath string
)

// pendingInvitesOpen reads the invites kept at path and saves changes there.
func pendingInvitesOpen(path string) {
	pendingInvitesMu.Lock()
	defer pendingInvitesMu.Unlock()
	pendingInvitesPath = path
	blob, err := os.ReadFile(path) //nolint:gosec // path is our own state file
	if err != nil {
		return
	}
	var kept []pendingInvite
	if err := json.Unmarshal(blob, &kept); err != nil {
		appLog("Pairing: %s unreadable, starting without pending invites: %v", path, err)
		return
	}
	for _, inv := range kept {
		pendingInvites[inv.PeerPK] = inv
	}
}

func pendingInvitesSaveLocked() {
	if pendingInvitesPath == "" {
		return
	}
	blob, err := json.Marshal(slices.Collect(maps.Values(pendingInvites)))
	tmp := pendingInvitesPath + ".tmp"
	if err == nil {
		err = os.WriteFile(tmp, blob, 0o600)
	}
	if err == nil {
		err = os.Rename(tmp, pendingInvitesPath)
	}
	if err != nil {
		appLog("Pairing: save pending invites: %v", err)
	}
}

// pendingPut records an invite, and a repeat only bumps the timestamp. It reports whether this
// is the peer's first, so retries are not announced again.
func pendingPut(peerPK cipher.PubKey) bool {
	pendingInvitesMu.Lock()
	defer pendingInvitesMu.Unlock()
	_, existed := pendingInvites[peerPK]
	pendingInvites[peerPK] = pendingInvite{PeerPK: peerPK, ReceivedAt: time.Now().UTC()}
	pendingInvitesSaveLocked()
	return !existed
}

// pendingDelete drops a pending invite (called on accept/decline).
func pendingDelete(peerPK cipher.PubKey) {
	pendingInvitesMu.Lock()
	delete(pendingInvites, peerPK)
	pendingInvitesSaveLocked()
	pendingInvitesMu.Unlock()
}

// pendingHas reports whether peerPK has an outstanding invite.
func pendingHas(peerPK cipher.PubKey) bool {
	pendingInvitesMu.Lock()
	_, ok := pendingInvites[peerPK]
	pendingInvitesMu.Unlock()
	return ok
}

// pendingList returns a snapshot copy of the pending set.
func pendingList() []pendingInvite {
	pendingInvitesMu.Lock()
	defer pendingInvitesMu.Unlock()
	out := make([]pendingInvite, 0, len(pendingInvites))
	for _, inv := range pendingInvites {
		out = append(out, inv)
	}
	return out
}

// notifyInviteSSE alerts connected SSE clients of an invite change. It is live only, since
// /pair/invites holds the state and replay would toast it again.
func notifyInviteSSE(peerPK cipher.PubKey, kind string) {
	envelope := map[string]string{
		"channel": "pair-invite",
		"event":   kind, // "received" | "accepted" | "declined"
		"peer":    peerPK.Hex(),
		"ts":      time.Now().UTC().Format(time.RFC3339Nano),
	}
	body, err := json.Marshal(envelope)
	if err != nil {
		return
	}
	hub.broadcastLive(string(body))
	// Also surface on the structured /events stream's "pair" channel,
	// keeping the legacy /sse control-envelope above untouched.
	hub.recordEvent(chatEvent{
		ID:        newEventID(),
		Channel:   channelPair,
		Transport: "pair",
		Dir:       "in",
		From:      peerPK.Hex(),
		Text:      kind, // received | accepted | declined
	})
}

// connectPairRPC dials the visor RPC on a best-effort basis, and the watchdog retries. All
// writes to pairRPC go through connectPairRPCLocked, guarded by pairRPCMu.
func connectPairRPC() {
	if !pairEnable {
		return
	}
	if connectPairRPCLocked("startup") == nil {
		appLog("Pairing: initial visor RPC dial failed — watchdog will retry")
	}
}

// startPairPoller moves inbound pair messages from the visor's inbox to the
// history and the event streams, every pairPollInterval.
func startPairPoller(parent context.Context) {
	if !pairEnable {
		return
	}
	ctx, cancel := context.WithCancel(parent) //nolint:gosec
	pairPollerCancel = cancel
	stopped := make(chan struct{})
	pairPollerStopped = stopped

	go func() {
		defer close(stopped)
		var in pairInboxReader
		ticker := time.NewTicker(pairPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			in.read()
		}
	}()
}

// pairNoticeMaxAge is how old a message may be and still raise a system
// notification, since a feed delivers its old messages again after a restart.
const pairNoticeMaxAge = time.Hour

// pairInboxReader reads the whole inbox each time and remembers what it handled. A time cursor
// would skip messages, as their times come from different peers' clocks.
type pairInboxReader struct {
	handled map[string]bool
}

// read handles the messages that arrived since the last call. Messages of a
// revoked pair belong to a conversation the user deleted and are left out.
func (in *pairInboxReader) read() {
	var msgs []visorapi.PairMessage
	err := pairRPCCall("PairPoll", func(c visorapi.API) error {
		out, e := c.PairPoll(time.Time{})
		msgs = out
		return e
	})
	if err != nil {
		if !errors.Is(err, errPairRPCUnavailable) {
			appLog("Pairing: PairPoll error: %v", err)
		}
		return
	}
	handled := make(map[string]bool, len(msgs))
	fresh := msgs[:0:0]
	for _, m := range msgs {
		k := m.PeerPK.Hex() + "/" + m.Type + "/" + m.ID + "/" + m.TS.String()
		if !in.handled[k] && !handled[k] {
			fresh = append(fresh, m)
		}
		handled[k] = true
	}
	in.handled = handled
	if len(fresh) == 0 {
		return
	}
	revoked := revokedPairSet()
	for _, m := range fresh {
		if revoked[m.PeerPK.Hex()] {
			continue
		}
		// A typed record is control traffic and would show as an empty bubble.
		if m.Type != "" {
			// The peer deleted a message, so drop our copy and send the same dm-status event as OnDelete.
			if m.Type == pairing.MessageTypeDelete {
				forgetPersisted(m.PeerPK.Hex(), m.ID)
				broadcastDMStatus(m.ID, dmStatusDeleted, m.PeerPK.Hex())
			} else {
				appLog("Pairing: skipping unknown record type %q from %s", m.Type, m.PeerPK.Hex())
			}
			continue
		}
		if !pairMessageKeep(m) {
			continue
		}
		envelope := map[string]string{
			"sender":  m.PeerPK.Hex(),
			"message": m.Text,
			"peer":    m.PeerPK.Hex(),
			"ts":      m.TS.Format(time.RFC3339Nano),
			"channel": "pair",
			// The feed-derived message id, so the browser can name
			// this bubble for a later delete (and dedup on reload).
			"id": m.ID,
		}
		body, err := json.Marshal(envelope)
		if err != nil {
			appLog("Pairing: marshal SSE message: %v", err)
			continue
		}
		hub.broadcast(string(body))
		hub.recordEvent(chatEvent{
			ID:        newEventID(),
			Channel:   channelPair,
			Transport: "pair",
			Dir:       "in",
			From:      m.PeerPK.Hex(),
			Text:      m.Text,
		})
		if time.Since(m.TS) < pairNoticeMaxAge {
			peer := m.PeerPK.Hex()
			notifyOSInboundThread(peer, peer, displayName(peer), notifPreview(m.Text))
		}
	}
}

// pairMessageKeep stores an inbound message in the history and reports whether
// it is new. Without a history every message counts as new.
func pairMessageKeep(m visorapi.PairMessage) bool {
	if historyStore == nil || m.ID == "" {
		return true
	}
	peer := m.PeerPK.Hex()
	before, err := historyStore.MarkSeen(peer, m.ID)
	if err != nil {
		appLog("Pairing: note message %s of %s: %v", m.ID, peer, err)
	}
	if before {
		return false
	}
	ts := m.TS
	if now := time.Now().UTC(); ts.After(now) {
		ts = now
	}
	pairMessageStore(history.Message{Peer: peer, From: peer, Text: m.Text, Timestamp: ts, ID: m.ID, Pair: true})
	return true
}

// pairMessageStore writes a pair message to the history. Import has no rate
// limit, which would lose messages when a peer's feed arrives all at once.
func pairMessageStore(m history.Message) {
	if historyStore == nil {
		return
	}
	res, err := historyStore.Import([]history.Message{m}, nil)
	if err != nil || res.Rejected > 0 {
		appLog("Pairing: message %s of %s not stored in the history: %v", m.ID, m.Peer, err)
	}
}

// pairMessageSent reports whether message id to peer went over the pair feed.
func pairMessageSent(peer cipher.PubKey, id string) bool {
	if historyStore == nil {
		return false
	}
	msgs, err := historyStore.ListByPeer(peer.Hex(), 0)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(msgs, func(m history.Message) bool { return m.Pair && m.Outgoing && m.ID == id })
}

// pairMessageDelete retracts message id through the pair feed, which reaches
// the peer even when it is offline now, and drops our copy.
func pairMessageDelete(peer cipher.PubKey, id string) error {
	if err := pairRPCCall("PairDelete", func(c visorapi.API) error { return c.PairDelete(peer, id) }); err != nil {
		return err
	}
	forgetPersisted(peer.Hex(), id)
	broadcastDMStatus(id, dmStatusDeleted, peer.Hex())
	return nil
}

// revokedPairSet returns the hex PKs of revoked pairs, read each poll so re-pairing takes
// effect at once. It is empty on error so no messages are dropped.
func revokedPairSet() map[string]bool {
	out := map[string]bool{}
	var pairs []visorapi.PairInfo
	if err := pairRPCCall("PairList", func(c visorapi.API) error {
		list, e := c.PairList()
		pairs = list
		return e
	}); err != nil {
		return out
	}
	for _, p := range pairs {
		if p.Status == pairing.StatusRevoked {
			out[p.PeerPK.Hex()] = true
		}
	}
	return out
}

// stopPairPoller cancels the inbound-poll goroutine. Idempotent.
func stopPairPoller() {
	if pairPollerCancel != nil {
		pairPollerCancel()
		pairPollerCancel = nil
		// A tick in flight reads pairing state, so wait for it to finish.
		<-pairPollerStopped
	}
}

// registerPairHTTPHandlers wires the /pair endpoints, or nothing without --pair-enable.
// net/http's longest match lets /pair/invites shadow /pair/.
func registerPairHTTPHandlers(ctx context.Context, mux *http.ServeMux) {
	if !pairEnable {
		return
	}
	mux.HandleFunc("/pair", requireAuthFunc(waitsOnPeer(pairRootHandler(ctx))))
	mux.HandleFunc("/pair/invites", requireAuthFunc(pairInvitesListHandler()))
	mux.HandleFunc("/pair/invites/", requireAuthFunc(waitsOnPeer(pairInvitesItemHandler(ctx))))
	mux.HandleFunc("/pair/inbox", requireAuthFunc(pairInboxHandler()))
	mux.HandleFunc("/pair/", requireAuthFunc(waitsOnPeer(pairItemHandler(ctx))))
}

// pairInboxHandler serves GET /pair/inbox?since=&limit= (default 100, max 1000) without
// consuming the ring. `cli skychat pair poll` calls it (#2699).
func pairInboxHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !pairRPCAlive() {
			http.Error(w, "pairing disabled (visor RPC unavailable)", http.StatusServiceUnavailable)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		q := r.URL.Query()
		limit := 100
		if s := q.Get("limit"); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 || n > 1000 {
				http.Error(w, "limit must be 1-1000", http.StatusBadRequest)
				return
			}
			limit = n
		}
		var since time.Time
		if s := q.Get("since"); s != "" {
			t, err := time.Parse(time.RFC3339Nano, s)
			if err != nil {
				// Fall back to plain RFC3339 for callers without sub-second precision.
				t, err = time.Parse(time.RFC3339, s)
				if err != nil {
					http.Error(w, "since must be RFC3339", http.StatusBadRequest)
					return
				}
			}
			since = t
		}
		var msgs []visorapi.PairMessage
		if err := pairRPCCall("PairPoll", func(c visorapi.API) error {
			out, e := c.PairPoll(since)
			msgs = out
			return e
		}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// Over the limit, drop the oldest, since both the snapshot and the CLI are oldest first.
		if len(msgs) > limit {
			msgs = msgs[len(msgs)-limit:]
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(msgs) //nolint:errcheck
	}
}

// pairInvitesListHandler serves GET /pair/invites — current pending
// invites.
func pairInvitesListHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !pairRPCAlive() {
			http.Error(w, "pairing disabled (visor RPC unavailable)", http.StatusServiceUnavailable)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(pendingList()) //nolint:errcheck
	}
}

// pairInvitesItemHandler serves POST /pair/invites/<pk>/accept and
// POST /pair/invites/<pk>/decline.
func pairInvitesItemHandler(ctx context.Context) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !pairRPCAlive() {
			http.Error(w, "pairing disabled (visor RPC unavailable)", http.StatusServiceUnavailable)
			return
		}
		// Path: /pair/invites/<pk>/<action>
		rest := strings.TrimPrefix(r.URL.Path, "/pair/invites/")
		segments := strings.SplitN(rest, "/", 2)
		if len(segments) != 2 || segments[0] == "" || segments[1] == "" {
			http.Error(w, "expected /pair/invites/<pk>/{accept,decline}", http.StatusBadRequest)
			return
		}
		peer, err := parsePK(segments[0])
		if err != nil {
			http.Error(w, "invalid peer-pk: "+err.Error(), http.StatusBadRequest)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !pendingHas(peer) {
			http.Error(w, "no pending invite from this peer", http.StatusNotFound)
			return
		}

		switch segments[1] {
		case "accept":
			// Create the local pair record, which starts as pending.
			if err := pairRPCCall("PairAdd", func(c visorapi.API) error { return c.PairAdd(peer) }); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			// The user just consented, so mark our side active at once.
			if err := pairRPCCall("PairMarkActive", func(c visorapi.API) error { return c.PairMarkActive(peer) }); err != nil {
				appLog("Pairing: PairMarkActive after accept failed: %v", err)
			}
			pendingDelete(peer)
			acceptPairPeer(peer)
			pairControlSend(ctx, peer, pairTypeAck)
			w.WriteHeader(http.StatusNoContent)

		case "decline":
			pendingDelete(peer)
			pairControlSend(ctx, peer, pairTypeDecline)
			w.WriteHeader(http.StatusNoContent)

		default:
			http.Error(w, "expected /pair/invites/<pk>/{accept,decline}", http.StatusBadRequest)
		}
	}
}

// acceptPairPeer records a pairing as consent to message. The page adds the
// peer to its address book; a name here would let them past approval for good.
func acceptPairPeer(peer cipher.PubKey) {
	if privacyStore == nil {
		return
	}
	if err := privacyStore.Accept(peer.Hex()); err != nil {
		appLog("Pairing: accept %s: %v", peer.Hex(), err)
	}
}

// pairRootHandler serves POST /pair (add) and GET /pair (list).
func pairRootHandler(ctx context.Context) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !pairRPCAlive() {
			http.Error(w, "pairing disabled (visor RPC unavailable)", http.StatusServiceUnavailable)
			return
		}
		switch r.Method {
		case http.MethodGet:
			var pairs []visorapi.PairInfo
			err := pairRPCCall("PairList", func(c visorapi.API) error {
				out, e := c.PairList()
				pairs = out
				return e
			})
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(pairs) //nolint:errcheck

		case http.MethodPost:
			var body struct {
				PeerPK string `json:"peer_pk"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
				return
			}
			peer, err := parsePK(body.PeerPK)
			if err != nil {
				http.Error(w, "invalid peer_pk: "+err.Error(), http.StatusBadRequest)
				return
			}
			if err := pairRPCCall("PairAdd", func(c visorapi.API) error { return c.PairAdd(peer) }); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			acceptPairPeer(peer)
			pairControlSend(ctx, peer, pairTypeInvite)
			w.WriteHeader(http.StatusNoContent)

		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

// pairItemHandler serves DELETE /pair/{pk} and POST /pair/{pk}/message.
func pairItemHandler(ctx context.Context) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !pairRPCAlive() {
			http.Error(w, "pairing disabled (visor RPC unavailable)", http.StatusServiceUnavailable)
			return
		}
		// Accepts DELETE /pair/<pk> and POST /pair/<pk>/message.
		rest := strings.TrimPrefix(r.URL.Path, "/pair/")
		segments := strings.SplitN(rest, "/", 2)
		if len(segments) == 0 || segments[0] == "" {
			http.Error(w, "missing peer-pk in path", http.StatusBadRequest)
			return
		}
		peer, err := parsePK(segments[0])
		if err != nil {
			http.Error(w, "invalid peer-pk: "+err.Error(), http.StatusBadRequest)
			return
		}

		switch {
		case len(segments) == 1 && r.Method == http.MethodDelete:
			if err := pairRPCCall("PairRemove", func(c visorapi.API) error { return c.PairRemove(peer) }); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)

		case len(segments) == 2 && segments[1] == "message" && r.Method == http.MethodPost:
			var body struct {
				Text string `json:"text"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
				return
			}
			// Return the message id, or the browser cannot offer "delete for everyone".
			var msgID string
			if err := pairRPCCall("PairSend", func(c visorapi.API) error {
				id, e := c.PairSend(peer, body.Text)
				msgID = id
				return e
			}); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			pairMessageStore(history.Message{Peer: peer.Hex(), Outgoing: true, Text: body.Text, Timestamp: time.Now().UTC(), ID: msgID, Pair: true})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck
				"ok": true,
				"id": msgID,
			})

		// Delete for everyone publishes a durable retraction, which an offline peer applies on sync.
		case len(segments) == 2 && segments[1] == "message" && r.Method == http.MethodDelete:
			id := strings.TrimSpace(r.URL.Query().Get("id"))
			if id == "" {
				http.Error(w, "missing id", http.StatusBadRequest)
				return
			}
			if err := pairMessageDelete(peer, id); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)

		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
		_ = ctx
	}
}

// handlePairControlFrame handles a recognized pair-control frame and returns true. Plain text
// or bad JSON returns false for the text path.
func handlePairControlFrame(ctx context.Context, peerPK cipher.PubKey, raw []byte) bool {
	if !pairEnable || !pairRPCAlive() {
		return false
	}
	// Envelopes are objects, so skip the JSON parser unless the first byte is `{`.
	trimmed := bytesTrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var env pairMsg
	if err := json.Unmarshal(trimmed, &env); err != nil || env.Type == "" {
		return false
	}
	switch env.Type {
	case pairTypeInvite, pairTypeAck, pairTypeDecline:
		if env.ID != "" {
			ackPairFrame(peerPK, env.ID)
			if pairSeenBefore(peerPK, env.ID) {
				return true
			}
		}
	}
	switch env.Type {
	case pairTypeInvite:
		// The connection's PubKey is the identity, not from_pk. The invite stays pending, with no
		// pair, until the user accepts.
		appLog("Pairing: pair-invite from %s (pending user consent)", peerPK.Hex())
		// Announce only the first invite. Repeats are stored but raise no second toast.
		if pendingPut(peerPK) {
			notifyInviteSSE(peerPK, "received")
		}
		return true

	case pairTypeAck:
		// The peer accepted our invite, so make the pending record active.
		appLog("Pairing: pair-ack from %s — peer accepted", peerPK.Hex())
		if err := pairRPCCall("PairMarkActive", func(c visorapi.API) error { return c.PairMarkActive(peerPK) }); err != nil {
			appLog("Pairing: PairMarkActive after ack failed: %v", err)
		}
		notifyInviteSSE(peerPK, "accepted")
		return true

	case pairTypeDecline:
		// Initiator side: the peer declined our invite. Drop the
		// pending pair record so it doesn't sit in pending forever.
		appLog("Pairing: pair-decline from %s — peer declined", peerPK.Hex())
		if err := pairRPCCall("PairRemove", func(c visorapi.API) error { return c.PairRemove(peerPK) }); err != nil {
			appLog("Pairing: PairRemove after decline failed: %v", err)
		}
		notifyInviteSSE(peerPK, "declined")
		return true
	}
	_ = ctx
	return false
}

// pairControlSends counts the frames pairControlSend has in progress.
var pairControlSends sync.WaitGroup

// pairControlSend is sendPairControl for a request that must not wait for the
// peer. A frame the peer does not take waits in its inbox.
func pairControlSend(ctx context.Context, peer cipher.PubKey, msgType string) {
	pairControlSends.Go(func() {
		if err := sendPairControl(ctx, peer, msgType); err != nil {
			appLog("Pairing: %s to %s failed: %v", msgType, peer.Hex(), err)
		}
	})
}

// sendPairControl sends a pair-control message to peerPK over the legacy direct path.
func sendPairControl(ctx context.Context, peerPK cipher.PubKey, msgType string) error {
	id := make([]byte, 8)
	_, _ = rand.Read(id) //nolint:errcheck // crypto/rand does not fail
	body, err := json.Marshal(pairMsg{Type: msgType, ID: hex.EncodeToString(id)})
	if err != nil {
		return err
	}
	// Uses the DM controller's conns, skynet then dmsg. A peer no network reaches gets the frame
	// from its dmsg-async inbox.
	parked, err := chatCtrl.SendRawAcked(ctx, peerPK, body, hex.EncodeToString(id), pairAckWait)
	if parked && chatLog != nil {
		chatLog.Infof("pair %s for %s parked on its inbox until it comes back", msgType, peerPK.Hex())
	}
	return err
}

// parsePK parses a hex public key and rejects "", which UnmarshalText accepts as the zero
// key. Body-based callers rely on this.
func parsePK(s string) (cipher.PubKey, error) {
	if strings.TrimSpace(s) == "" {
		return cipher.PubKey{}, errors.New("empty public key")
	}
	var pk cipher.PubKey
	if err := pk.UnmarshalText([]byte(s)); err != nil {
		return cipher.PubKey{}, err
	}
	return pk, nil
}

// bytesTrimSpace drops leading whitespace, for the fast reject in handlePairControlFrame.
func bytesTrimSpace(b []byte) []byte {
	for i := range b {
		switch b[i] {
		case ' ', '\t', '\n', '\r':
			continue
		}
		return b[i:]
	}
	return nil
}

// ackPairFrame tells peer its pair frame id arrived, so it does not park it.
func ackPairFrame(peer cipher.PubKey, id string) {
	if chatCtrl == nil {
		return
	}
	b, err := (message.Envelope{Type: message.TypeAck, ID: id}).Marshal()
	if err != nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := chatCtrl.SendRaw(ctx, peer, b); err != nil {
			appLog("Pairing: ack to %s failed: %v", peer.Hex(), err)
		}
	}()
}
