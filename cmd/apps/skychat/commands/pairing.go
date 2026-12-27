// Package commands cmd/apps/skychat/commands/pairing.go c4-app-chat
//
// Pair-feed integration: HTTP endpoints, structured-message handshake
// over the legacy direct path, and the inbound-poll bridge into the
// existing SSE pipeline.
//
// All pairing functionality is gated behind --pair-enable so the CI
// e2e tests that exercise the legacy plain-text DMs are unaffected.
// When the flag is on, skychat opens an RPC connection to the local
// visor (localhost:3435 by default) and exposes the visor's pair
// methods over its HTTP API.
//
// Handshake flow (Alice initiates with Bob):
//
//  1. Alice's UI: POST /pair {peer_pk: bob}
//  2. Alice's skychat: visor.PairAdd(bob) (status pending);
//     send {type:"pair-invite"} to Bob via legacy direct dial.
//  3. Bob's skychat handleConn: stores invite in pending set,
//     pushes a channel="pair-invite" SSE event so the UI shows
//     accept/decline buttons. NO automatic PairAdd on Bob's side.
//  4. Bob accepts via UI → POST /pair/invites/<alice>/accept:
//     visor.PairAdd(alice) + visor.PairMarkActive(alice); send
//     {type:"pair-ack"} to alice. (Decline path sends
//     {type:"pair-decline"} and drops the pending entry.)
//  5. Alice's skychat handleConn: pair-ack → visor.PairMarkActive(bob);
//     pair-decline → visor.PairRemove(bob). Both sides now in sync.
//
// Legacy plain-text DMs continue to work alongside the structured
// envelope: handleConn first tries to JSON-decode each frame; on
// parse error or unrecognized type it falls back to the plain-text
// path.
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

// Structured-message envelope. Plain-text DMs continue to be sent
// raw (no JSON envelope) so the existing CI tests are unchanged;
// only pair-control messages use this format.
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

// pendingPut records a fresh invite. Idempotent — re-invites from the
// same peer just bump the timestamp. Reports whether this was the first
// invite from that peer, so a caller can tell an announcement from a
// repeat: a peer that retries its invite (a reconnect, a resend) is not
// news to a user already looking at it in the sidebar.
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

// notifyInviteSSE broadcasts a structured envelope to every connected
// SSE client so the browser hears about new invites in real time.
// The hub drops to per-client buffers internally if any consumer is
// slow.
//
// Live-only: this is an alert about a state change, and the state itself
// is served by /pair/invites, which the page fetches on every connect. A
// replayed alert therefore adds nothing but a second toast for an invite
// the user has already been shown — see sseHub.broadcastLive.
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

// connectPairRPC dials the local visor's RPC and stores the client
// in pairRPC. Best-effort — a failure logs and continues without
// the pair RPC; the watchdog (startPairRPCWatchdog) will retry the
// dial periodically. All actual mutation of pairRPC goes through
// connectPairRPCLocked so the package-level pointer is guarded by
// pairRPCMu.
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

// pairInboxReader reads the visor's inbox. It reads the whole inbox each time
// and remembers what it handled. A time cursor would skip messages, because
// their times come from the clocks of different peers.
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
		// A typed record is control traffic, not a chat line, and must
		// never reach the browser as a message — an unrecognized one
		// would render as an empty bubble.
		if m.Type != "" {
			// A retraction: the peer deleted a message they sent us,
			// so drop our stored copy and tell the browser to remove
			// the bubble. Same dm-status event the framed-conn
			// OnDelete emits, so the UI has one code path for both.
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

// revokedPairSet returns the hex PKs of pairs whose record is revoked.
// Refreshed on every poll tick (not cached at startup) so a peer that is
// re-paired mid-session starts flowing again on the next tick rather than
// after a restart. An empty set on error: a failed listing must not turn
// into dropped messages.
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

// registerPairHTTPHandlers wires the /pair endpoints onto mux.
// No-op when --pair-enable is false.
//
// Pattern precedence: net/http picks the longest matching prefix, so
// /pair/invites and /pair/invites/ shadow /pair/ for the invite
// subtree. This lets the invite handlers be cleanly separate from
// the per-pair item handler without parsing the path twice.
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

// pairInboxHandler serves GET /pair/inbox — snapshot of inbound pair
// messages newer than ?since=<RFC3339>, capped at ?limit=N (default
// 100, max 1000). Non-destructive; the visor's pairInbox keeps the
// ring intact across reads, so this endpoint and the SSE-bridge
// poller co-exist without consuming each other's view.
//
// Pairs with the CLI's `cli skychat pair poll` command (#2699), which
// hits this exact URL shape and decodes the response as a JSON array
// of visor.PairMessage. Without this handler the path falls into the
// /pair/<pk> catchall and is rejected as an invalid peer-pk.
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
		// Take the newest `limit` entries when the ring window is
		// larger than the caller wants. snapshotAfter returns oldest-
		// first; the CLI prints oldest-first too, so truncating the
		// HEAD (newest) would surprise it — drop the OLDEST extras.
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
			// Create the local pair (status starts at pending; the
			// initiator's PairMarkActive on receiving our ack will
			// flip them, but on this side we'd want active too).
			if err := pairRPCCall("PairAdd", func(c visorapi.API) error { return c.PairAdd(peer) }); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			// Mark our own side active immediately — the user
			// just consented, so there's no further confirmation
			// needed.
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
		// Path forms accepted:
		//   /pair/<pk>            DELETE  → remove
		//   /pair/<pk>/message    POST    → send via CXO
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
			// The reply carries the message id — the same shape /message
			// returns for a receipts send, and for the same reason: without
			// it the browser has no name for this bubble and can't offer
			// "delete for everyone" on it.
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

		// DELETE /pair/<pk>/message?id=<id> — delete-for-everyone on the CXO
		// path. Publishes a retraction onto the pair feed (durable, so an
		// offline peer applies it on its next sync) and tombstones our own
		// bubble via the same dm-status event the framed-conn path uses.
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

// handlePairControlFrame attempts to interpret a frame as a pair
// control message. Returns true when the frame was a recognized
// control type and was handled (so handleConn shouldn't surface it
// as a chat message); false when the frame is plain text or
// malformed JSON, in which case handleConn falls through to the
// legacy text path.
func handlePairControlFrame(ctx context.Context, peerPK cipher.PubKey, raw []byte) bool {
	if !pairEnable || !pairRPCAlive() {
		return false
	}
	// Quick reject: pair envelopes are objects, so a non-`{` first
	// byte can't be one. Avoids invoking the JSON parser on every
	// plain-text DM.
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
		// The from_pk in the envelope is informational — we use the
		// legacy connection's RemoteAddr.PubKey as the authoritative
		// identity. The pair is NOT created here: the invite is
		// stored as pending and surfaced to the UI, which calls
		// /pair/invites/<pk>/accept when the user consents.
		appLog("Pairing: pair-invite from %s (pending user consent)", peerPK.Hex())
		// Announce the first one only. The invite is stored either way —
		// the retry is what keeps the record alive across a dropped
		// connection — but a peer that re-sends does not earn a second
		// toast for an invite already sitting in the user's sidebar.
		if pendingPut(peerPK) {
			notifyInviteSSE(peerPK, "received")
		}
		return true

	case pairTypeAck:
		// Initiator side: the peer accepted our invite. Promote the
		// pending pair record to active so the UI shows it as
		// confirmed.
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

// sendPairControl sends a structured pair-control message to peerPK
// via the legacy direct path. Reuses the existing conns map and
// dial logic from messageHandler — we don't call messageHandler
// directly because that's HTTP-shaped.
func sendPairControl(ctx context.Context, peerPK cipher.PubKey, msgType string) error {
	id := make([]byte, 8)
	_, _ = rand.Read(id) //nolint:errcheck // crypto/rand does not fail
	body, err := json.Marshal(pairMsg{Type: msgType, ID: hex.EncodeToString(id)})
	if err != nil {
		return err
	}
	// Pair-control frames ride the shared DM controller's conns (dial/reuse +
	// raw write, trying skynet then dmsg). The inbound side is consumed by the
	// controller's PreHandleFrame hook → handlePairControlFrame. A peer no
	// network reaches gets the frame from its dmsg-async inbox instead.
	parked, err := chatCtrl.SendRawAcked(ctx, peerPK, body, hex.EncodeToString(id), pairAckWait)
	if parked && chatLog != nil {
		chatLog.Infof("pair %s for %s parked on its inbox until it comes back", msgType, peerPK.Hex())
	}
	return err
}

// parsePK parses a hex-encoded public key and returns a cipher.PubKey.
//
// The empty string is rejected explicitly: cipher.PubKey.UnmarshalText treats
// "" as a no-op and returns a nil error, so without this guard an absent
// peer_pk in a request body would parse as the all-zero key and be handed to
// PairAdd/PairSend/SendRaw as if it were a real peer. The path-based callers
// pre-check for an empty segment; the body-based ones (POST /pair, /delete,
// /read-receipt, /request-file, /voice/call) rely on this.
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

// bytesTrimSpace drops leading whitespace bytes from b — a tiny
// helper kept here to avoid importing strings or bytes for the
// JSON-vs-text fast-reject in handlePairControlFrame.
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
